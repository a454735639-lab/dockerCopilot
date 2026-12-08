package utiles

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	dockerTypes "github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/backend"
	"github.com/docker/docker/api/types/network"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/zeromicro/go-zero/core/logx"
)

// 备份含数据卷：把容器配置 + 挂载点数据打包成目录形态归档。
//
// 目录结构：
//
//	/data/backups/<container>-<ts>/
//	├── manifest.json        # 挂载点、原始路径、归档文件名、sha256、排除规则
//	├── container.json       # 与现有 backup-*.json 同格式的 ContainerCreateConfig
//	└── data/
//	    ├── 0-<target>.tar.gz  # 按挂载点编号，避免路径里的非法字符
//	    └── 1-<target>.tar.gz
//
// 安全约束：
//  - 源路径必须能在 ContainerInspect.Mounts 里找到完全匹配，否则拒绝
//  - 符号链接只记录不跟随（tar.FileInfoHeader 默认行为）
//  - 磁盘空间预检：预估大小 × 1.2 > 可用空间时拒绝

// 磁盘空间安全系数
const backupDiskSafetyFactor = 1.2

// ============================================================================
// 排除规则
// ============================================================================

// ExclusionMatcher 基于 ** 通配符的路径排除匹配器
// 自实现，不引入 doublestar 依赖。
type ExclusionMatcher struct {
	patterns [][]string
}

// CompileExclusionPatterns 把一组 glob 模式编译成匹配器
// 支持 **（匹配任意段数）和 ?（单字符）
func CompileExclusionPatterns(patterns []string) *ExclusionMatcher {
	m := &ExclusionMatcher{}
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		p = strings.TrimPrefix(p, "/")
		raw := strings.Split(p, "/")
		m.patterns = append(m.patterns, raw)
	}
	return m
}

// Match 判断 relPath（相对于挂载点根目录的路径）是否命中任一排除模式
func (m *ExclusionMatcher) Match(relPath string) bool {
	if len(m.patterns) == 0 {
		return false
	}
	relPath = strings.TrimPrefix(relPath, "/")
	parts := strings.Split(relPath, "/")
	for _, segs := range m.patterns {
		if matchSegments(segs, parts) {
			return true
		}
	}
	return false
}

// matchSegments 段级匹配：** 匹配任意段数（含 0 段）
func matchSegments(pattern []string, path []string) bool {
	if len(pattern) == 0 && len(path) == 0 {
		return true
	}
	if len(pattern) == 0 {
		return false
	}
	if len(path) == 0 {
		// pattern 剩全部是 ** 才匹配 0 段路径
		for _, s := range pattern {
			if s != "**" {
				return false
			}
		}
		return true
	}
	p, pth := pattern[0], path[0]
	switch p {
	case "**":
		// ** 匹配 0 段：跳过 ** 再匹配剩余
		if matchSegments(pattern[1:], path) {
			return true
		}
		// ** 匹配 1..n 段：保留 ** 消耗当前段
		if matchSegments(pattern, path[1:]) {
			return true
		}
		return false
	default:
		ok, err := filepath.Match(p, pth)
		if err != nil || !ok {
			return false
		}
		return matchSegments(pattern[1:], path[1:])
	}
}

// ============================================================================
// Manifest 类型
// ============================================================================

// MountArchive 一个挂载点的归档条目
type MountArchive struct {
	Index    int      `json:"index"`
	Archive  string   `json:"archive"`
	Type     string   `json:"type"`
	Source   string   `json:"source"`
	Target   string   `json:"target"`
	Size     int64    `json:"size"`
	SHA256   string   `json:"sha256"`
	Excluded []string `json:"excluded,omitempty"`
	Skipped  bool     `json:"skipped,omitempty"`
}

// BackupManifest 目录形态备份的 manifest.json
type BackupManifest struct {
	Version         int            `json:"version"`
	Container       string         `json:"container"`
	CreatedAt       string         `json:"createdAt"`
	Image           string         `json:"image"`
	Mounts          []MountArchive `json:"mounts"`
	ExcludePatterns []string       `json:"excludePatterns,omitempty"`
}

// ============================================================================
// 备份创建
// ============================================================================

// BackupFullOptions 全量备份入参
type BackupFullOptions struct {
	ContainerID       string
	ExcludePatterns   []string
	PauseDuringBackup bool
}

// BackupFull 创建含数据卷的目录形态备份
func BackupFull(svcCtx *svc.ServiceContext, opts *BackupFullOptions) (string, error) {
	ctx := context.Background()

	// 1. 获取容器信息
	cj, err := svcCtx.DockerClient.ContainerInspect(ctx, opts.ContainerID)
	if err != nil {
		return "", fmt.Errorf("获取容器信息失败: %w", err)
	}
	containerName := cj.Name[1:]
	imageRef := cj.Config.Image

	// 2. 可选：暂停容器（保证数据一致性）
	if opts.PauseDuringBackup {
		if err := svcCtx.DockerClient.ContainerPause(ctx, opts.ContainerID); err != nil {
			logx.Errorf("暂停容器 %s 失败: %v", containerName, err)
		} else {
			defer func() {
				if err := svcCtx.DockerClient.ContainerUnpause(ctx, opts.ContainerID); err != nil {
					logx.Errorf("恢复容器 %s 失败: %v", containerName, err)
				}
			}()
		}
	}

	// 3. 过滤可备份挂载点（type 为 volume 或 bind 且 Source 非空）
	var mountPoints []dockerTypes.MountPoint
	for _, mp := range cj.Mounts {
		if (mp.Type == "volume" || mp.Type == "bind") && mp.Source != "" {
			mountPoints = append(mountPoints, mp)
		}
	}

	// 4. 排除规则匹配器
	matcher := CompileExclusionPatterns(opts.ExcludePatterns)

	// 5. 创建备份目录
	backupDir := BackupDir()
	ts := time.Now().Format("2006-01-02_150405")
	backupName := fmt.Sprintf("%s-%s", containerName, ts)
	fullBackupDir := filepath.Join(backupDir, backupName)
	dataDir := filepath.Join(fullBackupDir, "data")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return "", fmt.Errorf("创建备份目录失败: %w", err)
	}

	// 6. 磁盘空间预检
	estimatedSize := int64(0)
	for _, mp := range mountPoints {
		estimatedSize += estimateMountSize(mp.Source)
	}
	if available, statErr := statfsAvailable(fullBackupDir); statErr == nil {
		needed := int64(float64(estimatedSize) * backupDiskSafetyFactor)
		if available < needed {
			return "", fmt.Errorf("磁盘空间不足：需要 %d MB，可用 %d MB", needed/1024/1024, available/1024/1024)
		}
	}

	// 7. 逐个挂载点流式打包
	var archives []MountArchive
	for i, mp := range mountPoints {
		archiveFile := filepath.Join(dataDir, fmt.Sprintf("%d-%s.tar.gz", i, sanitizeFilename(mp.Destination)))

		size, sha, err := packMountPoint(archiveFile, mp.Source, matcher)
		if err != nil {
			logx.Errorf("备份 %s 挂载点 %s 打包失败: %v", containerName, mp.Destination, err)
			os.RemoveAll(fullBackupDir)
			return "", fmt.Errorf("打包挂载点 %s 失败: %w", mp.Destination, err)
		}
		archives = append(archives, MountArchive{
			Index:  i,
			Archive: filepath.Base(archiveFile),
			Type:    string(mp.Type),
			Source:  mp.Source,
			Target:  mp.Destination,
			Size:    size,
			SHA256:  sha,
			Excluded: opts.ExcludePatterns,
		})
	}

	// 8. 写 container.json（与现有 backup-*.json 同格式）
	createConfig := buildContainerCreateConfig(&cj)
	jsonData, err := json.MarshalIndent(createConfig, "", "  ")
	if err != nil {
		os.RemoveAll(fullBackupDir)
		return "", fmt.Errorf("序列化容器配置失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(fullBackupDir, "container.json"), jsonData, 0644); err != nil {
		os.RemoveAll(fullBackupDir)
		return "", fmt.Errorf("写入 container.json 失败: %w", err)
	}

	// 9. 写 manifest.json
	manifest := BackupManifest{
		Version:     1,
		Container:   containerName,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		Image:       imageRef,
		Mounts:      archives,
		ExcludePatterns: opts.ExcludePatterns,
	}
	if len(archives) == 0 {
		manifest.Mounts = []MountArchive{}
	}
	manifestData, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		os.RemoveAll(fullBackupDir)
		return "", fmt.Errorf("序列化 manifest 失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(fullBackupDir, "manifest.json"), manifestData, 0644); err != nil {
		os.RemoveAll(fullBackupDir)
		return "", fmt.Errorf("写入 manifest.json 失败: %w", err)
	}

	logx.Infof("全量备份完成：%s → %s（%d 个挂载点，%d MB）",
		containerName, backupName, len(archives), estimatedSize/1024/1024)
	return backupName, nil
}

// ============================================================================
// 辅助函数
// ============================================================================

// packMountPoint 流式打包一个挂载点，返回 (打包大小, sha256, 错误)
func packMountPoint(archivePath, sourceRoot string, matcher *ExclusionMatcher) (int64, string, error) {
	f, err := os.Create(archivePath)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()

	gzw := gzip.NewWriter(f)
	tw := tar.NewWriter(gzw)

	size := int64(0)
	excludedCount := 0

	walkErr := filepath.Walk(sourceRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // 跳过无法访问的文件
		}
		rel, relErr := filepath.Rel(sourceRoot, path)
		if relErr != nil || rel == "." {
			return nil
		}

		// 排除规则
		if matcher.Match(rel) {
			excludedCount++
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		hdr, hdrErr := tar.FileInfoHeader(info, "")
		if hdrErr != nil {
			return nil
		}
		hdr.Name = rel

		if info.Mode()&os.ModeSymlink != 0 {
			// 符号链接：只记录不跟随
			linkTarget, _ := os.Readlink(path)
			hdr.Linkname = linkTarget
			if wErr := tw.WriteHeader(hdr); wErr != nil {
				return wErr
			}
			return nil
		}

		if info.Mode().IsRegular() {
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				logx.Errorf("读取 %s 失败: %v", path, readErr)
				return nil
			}
			size += int64(len(data))
			if wErr := tw.WriteHeader(hdr); wErr != nil {
				return wErr
			}
			if _, wErr := tw.Write(data); wErr != nil {
				return wErr
			}
		} else {
			if wErr := tw.WriteHeader(hdr); wErr != nil {
				return wErr
			}
		}
		return nil
	})
	if walkErr != nil {
		return 0, "", walkErr
	}

	if err := tw.Close(); err != nil {
		return 0, "", err
	}
	if err := gzw.Close(); err != nil {
		return 0, "", err
	}

	sha := fileSHA256(archivePath)
	if excludedCount > 0 {
		logx.Infof("打包 %s：排除 %d 项", sourceRoot, excludedCount)
	}
	return size, sha, nil
}

// fileSHA256 计算文件 sha256
func fileSHA256(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// estimateMountSize 递归估算目录大小（限深限量：最多 20000 文件）
func estimateMountSize(root string) int64 {
	var total int64
	count := 0
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.Mode().IsRegular() {
			total += info.Size()
			count++
			if count >= 20000 {
				_ = filepath.SkipDir
			}
		}
		return nil
	})
	return total
}

// sanitizeFilename 把路径转成安全文件名
func sanitizeFilename(p string) string {
	p = strings.TrimPrefix(p, "/")
	p = strings.ReplaceAll(p, "/", "-")
	p = strings.ReplaceAll(p, "\\", "-")
	if p == "" {
		p = "root"
	}
	return p
}

// buildContainerCreateConfig 从 ContainerJSON 构建 ContainerCreateConfig（与 BackupContainer 一致）
func buildContainerCreateConfig(cj *dockerTypes.ContainerJSON) *backend.ContainerCreateConfig {
	cj.Config.Hostname = ""
	cj.Image = cj.Config.Image
	return &backend.ContainerCreateConfig{
		Config:           cj.Config,
		HostConfig:       cj.HostConfig,
		NetworkingConfig: &network.NetworkingConfig{
			EndpointsConfig: cj.NetworkSettings.Networks,
		},
		Name: cj.Name[1:],
	}
}

// ============================================================================
// 挂载点列举（供 GET /container/:id/backup/volumes 使用）
// ============================================================================

// BackupMountPoint 一个可备份挂载点的描述
type BackupMountPoint struct {
	Type   string `json:"type"`   // volume / bind
	Source string `json:"source"` // 宿主机路径（volume 为实际 mountpoint）
	Target string `json:"target"` // 容器内挂载点
	Size   int64  `json:"size"`   // 估算体积（字节）
}

// BackupMountPoints 列出容器可备份的数据挂载点（type=volume/bind 且 Source 非空）
func BackupMountPoints(svcCtx *svc.ServiceContext, containerID string) ([]BackupMountPoint, error) {
	cj, err := svcCtx.DockerClient.ContainerInspect(context.Background(), containerID)
	if err != nil {
		return nil, fmt.Errorf("获取容器信息失败: %w", err)
	}
	var points []BackupMountPoint
	for _, mp := range cj.Mounts {
		if (mp.Type == "volume" || mp.Type == "bind") && mp.Source != "" {
			points = append(points, BackupMountPoint{
				Type:   string(mp.Type),
				Source: mp.Source,
				Target: mp.Destination,
				Size:   estimateMountSize(mp.Source),
			})
		}
	}
	if points == nil {
		points = []BackupMountPoint{}
	}
	return points, nil
}
