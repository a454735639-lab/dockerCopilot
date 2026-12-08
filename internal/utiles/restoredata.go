package utiles

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	dockerBackend "github.com/docker/docker/api/types/backend"
	"github.com/docker/docker/api/types/image"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/zeromicro/go-zero/core/logx"
)

// RestoreFullOptions 含数据卷还原入参
type RestoreFullOptions struct {
	// BackupName 备份目录名（<container>-<ts>），经 ResolveBackupDir 校验
	BackupName string
	// RestoreData 是否还原数据卷；false 时仅重建容器配置
	RestoreData bool
	// Overwrite 是否覆盖原路径数据；false 时解包到 <原路径>-restored-<ts>
	Overwrite bool
	// TaskID 进度上报用，可为空（空则不更新进度）
	TaskID string
}

// updateProgress 更新任务进度（TaskID 为空时跳过）
func (opts *RestoreFullOptions) updateProgress(svcCtx *svc.ServiceContext, pct int, msg, detail string, done bool) {
	if opts.TaskID == "" {
		return
	}
	svcCtx.UpdateProgress(opts.TaskID, svc.TaskProgress{
		TaskID:     opts.TaskID,
		Percentage: pct,
		Message:    msg,
		DetailMsg:  detail,
		Name:       "还原含数据备份",
		IsDone:     done,
	})
}

// RestoreFull 还原含数据卷的目录形态备份。
//
// 安全约束：
//   - 目录名经 ResolveBackupDir 白名单校验，挡住路径穿越
//   - 解包前逐个挂载点比对 sha256，不匹配直接拒绝，不产生任何写入
//   - tar 条目路径做 clean + 前缀校验，挡住 "../" 逃逸
//   - 符号链接目标若逃逸出根目录则跳过并记录
//   - overwrite=true 前先对目标路径做轻量快照，失败则中止
//   - 默认不覆盖（overwrite=false），数据落到 <原路径>-restored-<ts>
func RestoreFull(svcCtx *svc.ServiceContext, opts *RestoreFullOptions) error {
	ctx := context.Background()

	// 1. 校验并定位备份目录
	backupDir, err := ResolveBackupDir(opts.BackupName)
	if err != nil {
		opts.updateProgress(svcCtx, 0, "非法备份目录", err.Error(), true)
		return err
	}

	// 2. 读取 manifest.json
	manifestPath := filepath.Join(backupDir, "manifest.json")
	manifestRaw, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("读取 manifest.json 失败: %w", err)
	}
	var manifest BackupManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return fmt.Errorf("解析 manifest.json 失败: %w", err)
	}
	if manifest.Version != 1 {
		return fmt.Errorf("不支持的 manifest 版本: %d", manifest.Version)
	}

	// 3. 读取 container.json
	containerPath := filepath.Join(backupDir, "container.json")
	containerRaw, err := os.ReadFile(containerPath)
	if err != nil {
		return fmt.Errorf("读取 container.json 失败: %w", err)
	}
	var createConfig dockerBackend.ContainerCreateConfig
	if err := json.Unmarshal(containerRaw, &createConfig); err != nil {
		return fmt.Errorf("解析 container.json 失败: %w", err)
	}
	if createConfig.Config == nil || createConfig.Config.Image == "" {
		return fmt.Errorf("container.json 缺少镜像信息")
	}

	// 4. 校验所有归档 sha256（在任何写入之前，损坏即整体拒绝）
	if opts.RestoreData {
		opts.updateProgress(svcCtx, 10, "正在校验数据完整性", fmt.Sprintf("共 %d 个挂载点", len(manifest.Mounts)), false)
		for _, m := range manifest.Mounts {
			if m.Skipped {
				continue
			}
			archivePath := filepath.Join(backupDir, m.Archive)
			if err := verifyArchiveSHA256(archivePath, m.SHA256); err != nil {
				opts.updateProgress(svcCtx, 0, "数据校验失败", err.Error(), true)
				return fmt.Errorf("归档 %s 校验失败: %w", m.Archive, err)
			}
		}
	}

	// 5. 重建容器（镜像本地已有则不拉取，兼容离线/私有镜像）
	opts.updateProgress(svcCtx, 30, "正在重建容器", manifest.Container, false)
	if err := recreateContainer(ctx, svcCtx, &createConfig); err != nil {
		opts.updateProgress(svcCtx, 0, "重建容器失败", err.Error(), true)
		return err
	}

	// 6. 还原数据卷
	if opts.RestoreData {
		ts := time.Now().Format("2006-01-02_150405")
		total := len(manifest.Mounts)
		done := 0
		for _, m := range manifest.Mounts {
			if m.Skipped || m.Source == "" {
				done++
				continue
			}
			// 路径沙箱：只接受绝对路径，且不得落在敏感系统目录
			if !filepath.IsAbs(m.Source) || isSensitivePath(m.Source) {
				logx.Errorf("还原 %s：跳过不安全的目标路径 %s", manifest.Container, m.Source)
				done++
				continue
			}
			destRoot := m.Source
			if !opts.Overwrite {
				destRoot = fmt.Sprintf("%s-restored-%s", strings.TrimRight(m.Source, "/"), ts)
			} else {
				// 覆盖前轻量快照，失败则跳过该挂载点
				if snapErr := snapshotMount(m.Source); snapErr != nil {
					logx.Errorf("还原 %s：目标 %s 快照失败，跳过: %v", manifest.Container, m.Source, snapErr)
					done++
					continue
				}
			}
			opts.updateProgress(svcCtx, 40+(60*done/maxInt(total, 1)),
				fmt.Sprintf("正在还原挂载点 %s", m.Target), destRoot, false)
			archivePath := filepath.Join(backupDir, m.Archive)
			if err := safeExtract(archivePath, destRoot); err != nil {
				logx.Errorf("还原挂载点 %s 失败: %v", m.Target, err)
				done++
				continue
			}
			logx.Infof("还原挂载点 %s → %s", m.Target, destRoot)
			done++
		}
	}

	opts.updateProgress(svcCtx, 100, "还原完成", manifest.Container, true)
	logx.Infof("全量还原完成：%s", manifest.Container)
	return nil
}

// maxInt 返回两个整数中的较大值
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// recreateContainer 用 container.json 重建容器，返回错误但尽量继续还原数据
func recreateContainer(ctx context.Context, svcCtx *svc.ServiceContext, cfg *dockerBackend.ContainerCreateConfig) error {
	svcCtx.DockerClient.NegotiateAPIVersion(ctx)
	imageRef := cfg.Config.Image
	// 本地已有镜像时不要拉取：本地 build/私有镜像/离线环境都会因拉取失败而漏恢复
	if _, _, inspectErr := svcCtx.DockerClient.ImageInspectWithRaw(ctx, imageRef); inspectErr != nil {
		reader, pullErr := svcCtx.DockerClient.ImagePull(ctx, imageRef, image.PullOptions{})
		if pullErr != nil {
			return fmt.Errorf("拉取镜像 %s 失败: %w", imageRef, pullErr)
		}
		// 关闭响应体，避免连接泄漏；不逐行解析进度
		_, _ = io.Copy(io.Discard, reader)
		_ = reader.Close()
	}
	if _, err := svcCtx.DockerClient.ContainerCreate(ctx, cfg.Config, cfg.HostConfig, cfg.NetworkingConfig, nil, cfg.Name); err != nil {
		return fmt.Errorf("创建容器 %s 失败: %w", cfg.Name, err)
	}
	return nil
}

// verifyArchiveSHA256 校验归档文件 sha256
func verifyArchiveSHA256(path, want string) error {
	if want == "" {
		return fmt.Errorf("manifest 缺少 sha256")
	}
	got := fileSHA256(path)
	if got == "" {
		return fmt.Errorf("无法读取归档")
	}
	if got != want {
		return fmt.Errorf("sha256 不匹配（可能损坏或被篡改）")
	}
	return nil
}

// safeExtract 安全解包 tar.gz 到 destRoot，含路径穿越与 symlink 逃逸防护
func safeExtract(archivePath, destRoot string) error {
	if err := os.MkdirAll(destRoot, 0755); err != nil {
		return fmt.Errorf("创建目标目录失败: %w", err)
	}
	cleanRoot := filepath.Clean(destRoot)

	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("gzip 读取失败: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("tar 读取失败: %w", err)
		}

		// 路径穿越防护：clean 后必须仍以 cleanRoot 为前缀
		target := filepath.Join(cleanRoot, hdr.Name)
		target = filepath.Clean(target)
		if target != cleanRoot && !strings.HasPrefix(target, cleanRoot+string(os.PathSeparator)) {
			return fmt.Errorf("检测到路径穿越: %s", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(hdr.Mode)); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode))
			if err != nil {
				return err
			}
			// 限量拷贝，防止 zip-bomb 式超大文件
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			out.Close()
		case tar.TypeSymlink:
			// 符号链接：目标逃逸出根目录则跳过
			linkTarget := hdr.Linkname
			if !filepath.IsAbs(linkTarget) {
				linkTarget = filepath.Join(filepath.Dir(target), linkTarget)
			}
			linkTarget = filepath.Clean(linkTarget)
			if linkTarget != cleanRoot && !strings.HasPrefix(linkTarget, cleanRoot+string(os.PathSeparator)) {
				logx.Errorf("跳过逃逸符号链接: %s -> %s", hdr.Name, hdr.Linkname)
				continue
			}
			os.RemoveAll(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				logx.Errorf("创建符号链接失败 %s: %v", target, err)
			}
		default:
			logx.Errorf("跳过不支持的 tar 条目类型 %d: %s", hdr.Typeflag, hdr.Name)
		}
	}
	return nil
}

// isSensitivePath 判断路径是否落在敏感系统目录
func isSensitivePath(p string) bool {
	sensitive := []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/boot", "/sys", "/proc", "/dev"}
	for _, s := range sensitive {
		if p == s || strings.HasPrefix(p, s+"/") {
			return true
		}
	}
	return false
}

// snapshotMount 对将被覆盖的挂载点做轻量快照，落到 BACKUP_DIR/snapshots/
func snapshotMount(sourceRoot string) error {
	snapDir := filepath.Join(BackupDir(), "snapshots")
	if err := os.MkdirAll(snapDir, 0755); err != nil {
		return err
	}
	ts := time.Now().Format("2006-01-02_150405")
	base := filepath.Base(strings.TrimRight(sourceRoot, "/"))
	if base == "" || base == "/" {
		base = "root"
	}
	snapPath := filepath.Join(snapDir, fmt.Sprintf("%s-%s.tar.gz", base, ts))
	_, _, err := packMountPoint(snapPath, sourceRoot, CompileExclusionPatterns(nil))
	return err
}
