package utiles

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/onlyLTY/dockerCopilot/internal/svc"
)

// ============================================================================
// 卷内容浏览（M3a）
//
// 设计约束：
//  - 只读，不提供写/删/上传
//  - 根路径一律来自 VolumeInspect.Mountpoint，不接受用户任意路径
//  - 双层路径校验（防 symlink 逃逸）：
//      1) filepath.Clean 后确认仍在卷根目录内
//      2) 再次 filepath.EvalSymlinks 解析软链后重复校验
//  - 单文件下载上限 100 MB，超过返回错误
// ============================================================================

// 单文件下载上限
const volumeFileMaxBytes = 100 << 20 // 100 MB

// 目录树单页上限
const volumeTreeMaxEntries = 500

// VolumeTreeEntry 目录树条目
type VolumeTreeEntry struct {
	Name    string `json:"name"`
	IsDir   bool   `json:"isDir"`
	IsLink  bool   `json:"isLink"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
}

// VolumeTree 目录树响应
type VolumeTree struct {
	Path      string             `json:"path"`
	Entries   []VolumeTreeEntry  `json:"entries"`
	Truncated bool               `json:"truncated"`
}

// resolveVolumeRoot 取卷根目录（VolumeInspect.Mountpoint）
func resolveVolumeRoot(svcCtx *svc.ServiceContext, volumeName string) (string, error) {
	vol, err := svcCtx.DockerClient.VolumeInspect(context.Background(), volumeName)
	if err != nil {
		return "", fmt.Errorf("卷不存在或不可访问: %w", err)
	}
	root := vol.Mountpoint
	if root == "" {
		return "", fmt.Errorf("卷 %s 无挂载点", volumeName)
	}
	// 确保是绝对路径
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("卷 %s 挂载点不是绝对路径", volumeName)
	}
	return filepath.Clean(root), nil
}

// safeJoin 双层路径校验，返回安全的目标路径。
// rel 是相对卷根目录的路径（可为空表示根）。
// 返回 (目标绝对路径, 错误)。逃逸或非法时返回错误。
func safeJoin(root, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	// 统一用 / 分隔，兼容前端
	rel = strings.ReplaceAll(rel, "\\", "/")
	// 去掉前导 /（相对路径）
	rel = strings.TrimPrefix(rel, "/")

	// 拒绝包含 ".." 段的输入
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return "", fmt.Errorf("非法路径：包含 ..")
		}
	}

	candidate := filepath.Join(root, rel)
	candidate = filepath.Clean(candidate)

	// 第一层：clean 后必须仍是 root 的子路径
	if candidate != root && !strings.HasPrefix(candidate, root+string(filepath.Separator)) {
		return "", fmt.Errorf("路径越界")
	}

	// 第二层：解析 symlink 后重复校验（防 symlink 逃逸）
	if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
		// EvalSymlinks 可能把 root 本身解析为符号链接目标，需同时接受两种前缀
		rootResolved, rootErr := filepath.EvalSymlinks(root)
		if rootErr == nil {
			if resolved != rootResolved && !strings.HasPrefix(resolved, rootResolved+string(filepath.Separator)) {
				return "", fmt.Errorf("路径越界（符号链接逃逸）")
			}
		}
		return resolved, nil
	}
	// EvalSymlinks 失败（路径不存在等）：若目标确实不存在则允许（下载/读文件会报错），
	// 但目录列举会因 readdir 失败而报错。这里按 clean 结果放行。
	return candidate, nil
}

// VolumeBrowseTree 列目录树
func VolumeBrowseTree(svcCtx *svc.ServiceContext, volumeName, relPath string) (*VolumeTree, error) {
	root, err := resolveVolumeRoot(svcCtx, volumeName)
	if err != nil {
		return nil, err
	}
	target, err := safeJoin(root, relPath)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("无法访问该路径: %v", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("该路径不是目录")
	}

	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, fmt.Errorf("读取目录失败: %v", err)
	}

	tree := &VolumeTree{
		Path:    normalizeRel(target, root),
		Entries: []VolumeTreeEntry{},
	}

	truncated := false
	for _, e := range entries {
		if truncated {
			break
		}
		var entry VolumeTreeEntry
		name := e.Name()
		full := filepath.Join(target, name)
		fi, statErr := os.Lstat(full)
		if statErr == nil {
			entry.Size = fi.Size()
			entry.ModTime = fi.ModTime().UTC().Format("2006-01-02T15:04:05Z07:00")
			if fi.Mode()&os.ModeSymlink != 0 {
				entry.IsLink = true
			}
		}
		entry.Name = name
		entry.IsDir = e.IsDir()
		tree.Entries = append(tree.Entries, entry)

		if len(tree.Entries) >= volumeTreeMaxEntries {
			truncated = true
		}
	}
	tree.Truncated = truncated
	return tree, nil
}

// VolumeBrowseFile 读单文件内容（限制大小）
func VolumeBrowseFile(svcCtx *svc.ServiceContext, volumeName, relPath string) (io.ReadCloser, int64, string, error) {
	root, err := resolveVolumeRoot(svcCtx, volumeName)
	if err != nil {
		return nil, 0, "", err
	}
	target, err := safeJoin(root, relPath)
	if err != nil {
		return nil, 0, "", err
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, 0, "", fmt.Errorf("文件不存在: %v", err)
	}
	if info.IsDir() {
		return nil, 0, "", fmt.Errorf("该路径是目录，请用 tree 接口浏览")
	}
	// 限制文件大小
	if info.Size() > volumeFileMaxBytes {
		return nil, 0, "", fmt.Errorf("文件超过 100 MB 上限，请改用备份功能取走")
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, 0, "", fmt.Errorf("无法打开文件: %v", err)
	}
	// 返回文件名、大小与内容；调用方负责关闭
	return f, info.Size(), filepath.Base(target), nil
}

// normalizeRel 把绝对路径转成相对卷根目录的显示路径
func normalizeRel(target, root string) string {
	if target == root {
		return "/"
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return target
	}
	return "/" + filepath.ToSlash(rel)
}
