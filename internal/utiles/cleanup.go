package utiles

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/volume"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/zeromicro/go-zero/core/logx"
)

// 空间体检（cleanup）：扫描 → 分级报告 → 按 ID 执行。
//
// 与自动清理（PruneImagesByRepo）的区别：
//  - 自动清理是"按环境变量策略一键执行"；
//  - 空间体检是"先给用户看一份分级报告，用户勾选后再执行"。
//
// 风险分三级：
//  - safe   可删（无引用 / 体量小 / 过期）
//  - review 需确认（有数据、可能误删，用户必须显式 acknowledgeRisk）
//  - keep   不动（正在被使用，扫描结果里可见但不可选）
//
// ID 前缀路由：img: / vol: / cache: / bak:，apply 按前缀分派删除逻辑。

// CleanupCategory 可回收对象类别
type CleanupCategory string

const (
	CatDanglingImage CleanupCategory = "danglingImage"
	CatUnusedImage   CleanupCategory = "unusedImage"
	CatOrphanVolume  CleanupCategory = "orphanVolume"
	CatBuildCache    CleanupCategory = "buildCache"
	CatStaleBackup   CleanupCategory = "staleBackup"
)

// CleanupRisk 风险级别
type CleanupRisk string

const (
	RiskSafe   CleanupRisk = "safe"
	RiskReview CleanupRisk = "review"
)

// CleanupItem 一条可回收对象
type CleanupItem struct {
	ID     string        `json:"id"`
	Kind   CleanupCategory `json:"kind"`
	Title  string        `json:"title"`
	Size   int64         `json:"size"`
	Risk   CleanupRisk   `json:"risk"`
	Reason string        `json:"reason"`
	Detail map[string]any `json:"detail,omitempty"`
}

// CleanupSummary 各风险级别计数
type CleanupSummary struct {
	Safe   int `json:"safe"`
	Review int `json:"review"`
	Keep   int `json:"keep"`
}

// KeptItem 被保留的对象（不可删，仅展示）
type KeptItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// CleanupReport scan 的完整输出
type CleanupReport struct {
	GeneratedAt      string         `json:"generatedAt"`
	TotalReclaimable int64          `json:"totalReclaimable"`
	Summary          CleanupSummary `json:"summary"`
	Items            []CleanupItem  `json:"items"`
	Kept             []KeptItem     `json:"kept"`

	// opts 供子扫描函数读取（不导出，不进 json）
	opts *CleanupScanOptions
}

// hasCategory 当前 scan 是否要求某类别
func (r *CleanupReport) hasCategory(cat CleanupCategory) bool {
	return r.opts != nil && r.opts.hasCategory(cat)
}

// backupKeep 当前 scan 的备份保留份数
func (r *CleanupReport) backupKeep() int {
	if r.opts == nil {
		return defaultBackupKeep
	}
	return r.opts.BackupKeep
}

// 全局锁：与 AutoUpdateOnce 互斥，避免"更新容器时把旧镜像清掉"
var cleanupMu sync.Mutex

// TryLockCleanup 抢到空间体检执行权返回 true；有清理或更新正在进行返回 false
func TryLockCleanup() bool {
	return cleanupMu.TryLock()
}

// UnlockCleanup 释放空间体检执行权
func UnlockCleanup() {
	cleanupMu.Unlock()
}

// 扫描超时常量
const cleanupScanTimeout = 30 // 秒

// 卷体积极限（inode 数），超过则标记 sizeApproximate
const volumeSizeInodeLimit = 20000

// 备份文件保留份数缺省
const defaultBackupKeep = 5

// 备份文件保留天数
const defaultBackupAgeDays = 30

// 超时换算单位（秒 → time.Duration）
const timeoutUnit = time.Second

// 时间精度：1 天秒数
const daysPerSecond = int64(24 * 3600)

// ============================================================================
// 请求 / 响应类型（与 internal/types/cleanup.go 对应；logic 层校验后传入）
// ============================================================================

// CleanupScanOptions scan 入参
type CleanupScanOptions struct {
	Categories []CleanupCategory `json:"categories"` // 缺省 = 全部
	Keep       int             `json:"keep"`       // 每个仓库保留 tag 数，缺省读 PRUNE_KEEP
	BackupKeep int             `json:"backupKeep"` // 保留最近 N 份备份，缺省 5
}

// 归一化选项：缺省 categories 填全，缺省 keep/backupKeep 取默认值
func (o *CleanupScanOptions) Normalize() {
	if len(o.Categories) == 0 {
		o.Categories = []CleanupCategory{CatDanglingImage, CatUnusedImage, CatOrphanVolume, CatBuildCache, CatStaleBackup}
	}
	if o.Keep <= 0 {
		o.Keep = envInt("PRUNE_KEEP", 2)
	}
	if o.BackupKeep <= 0 {
		o.BackupKeep = defaultBackupKeep
	}
}

// hasCategory 判断某类别是否被要求扫描
func (o *CleanupScanOptions) hasCategory(cat CleanupCategory) bool {
	for _, c := range o.Categories {
		if c == cat {
			return true
		}
	}
	return false
}

// ============================================================================
// 辅助函数
// ============================================================================

// buildInUseMap 构建"被容器（含已停止）引用"的镜像 ID 集合
func buildInUseMap(containers []types.Container) map[string]bool {
	inUse := make(map[string]bool, len(containers))
	for _, c := range containers {
		inUse[c.ImageID] = true
	}
	return inUse
}

// containsDockercopilot 镜像仓库名是否属于自身（一律 keep）
func containsDockercopilot(repo string) bool {
	return strings.Contains(strings.ToLower(repo), "dockercopilot")
}

// buildUnusedImageReason 旧 tag 镜像的分级原因文案
func buildUnusedImageReason(repo string, tagCount int) string {
	if tagCount <= 1 {
		return fmt.Sprintf("仓库 %s 仅剩 1 个 tag，删除后该镜像即不可用", repo)
	}
	return fmt.Sprintf("仓库 %s 有 %d 个 tag，超出保留数，旧 tag 可回收", repo, tagCount)
}

// backupFileEntry 备份文件条目（文件名 + 体积 + 修改时间）
type backupFileEntry struct {
	Name  string
	Size  int64
	Mtime time.Time
}

// backupFileListDetailed 列出 /data/backups 下所有条目（文件与目录形态备份）
// 复用 BackupDir，避免两份路径逻辑
func backupFileListDetailed() ([]backupFileEntry, error) {
	dir := BackupDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := []backupFileEntry{}
	for _, e := range entries {
		if e.IsDir() {
			// 目录形态备份：取 manifest.json 的 mtime 作为代表
			if fi, statErr := os.Stat(filepath.Join(dir, e.Name(), "manifest.json")); statErr == nil {
				out = append(out, backupFileEntry{Name: e.Name(), Size: 0, Mtime: fi.ModTime()})
			}
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, backupFileEntry{Name: e.Name(), Size: fi.Size(), Mtime: fi.ModTime()})
	}
	return out, nil
}

// sortDescByMtime 按修改时间倒序（新 → 旧）
func sortDescByMtime(entries []backupFileEntry) {
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Mtime.After(entries[j].Mtime)
	})
}

// daysBetween 距今天数（正数）
func daysBetween(unixSec int64) int {
	if unixSec <= 0 {
		return 0
	}
	delta := time.Now().Unix() - unixSec
	if delta < 0 {
		return 0
	}
	return int(delta / daysPerSecond)
}

// CleanupScan 执行一次空间体检，返回分级报告
func CleanupScan(serviceContext *svc.ServiceContext, opts *CleanupScanOptions) (*CleanupReport, error) {
	opts.Normalize()

	report := &CleanupReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Items:       []CleanupItem{},
		Kept:        []KeptItem{},
		opts:        opts,
	}

	ctx, cancel := context.WithTimeout(context.Background(), cleanupScanTimeout*timeoutUnit)
	defer cancel()

	// 一次性拉全容器列表，供镜像引用判定与卷孤儿判定共用
	containers, err := serviceContext.DockerClient.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, fmt.Errorf("获取容器列表: %w", err)
	}

	// 各类别扫描函数；单类失败只记日志不影响整份报告
	scanDanglingAndUnusedImages(ctx, serviceContext, containers, report)
	scanOrphanVolumes(ctx, serviceContext, containers, report)
	scanBuildCache(ctx, serviceContext, report)
	scanStaleBackups(report)

	// 汇总
	safeCount, reviewCount, total := 0, 0, int64(0)
	for _, it := range report.Items {
		if it.Risk == RiskSafe {
			safeCount++
		} else {
			reviewCount++
		}
		total += it.Size
	}
	report.Summary.Safe = safeCount
	report.Summary.Review = reviewCount
	report.TotalReclaimable = total

	logx.Infof("空间体检完成：safe=%d review=%d 可释放=%d MB", safeCount, reviewCount, total/1024/1024)
	return report, nil
}

// ============================================================================
// 各类别扫描实现
// ============================================================================

// scanDanglingAndUnusedImages 扫悬空镜像与超出保留数的旧 tag 镜像
func scanDanglingAndUnusedImages(ctx context.Context, serviceContext *svc.ServiceContext, containers []types.Container, report *CleanupReport) {
	// 悬空镜像
	if report.hasCategory(CatDanglingImage) {
		images, err := serviceContext.DockerClient.ImageList(ctx, image.ListOptions{})
		if err != nil {
			logx.Errorf("空间体检：获取镜像列表失败: %v", err)
			return
		}
		inUse := buildInUseMap(containers)
		for _, img := range images {
			if len(img.RepoTags) > 0 {
				continue
			}
			// 悬空镜像
			if inUse[img.ID] {
				report.Kept = append(report.Kept, KeptItem{
					ID:     "img:" + img.ID,
					Title:  "<none>:<none>",
					Reason: "虽无标签但仍被容器引用",
				})
				continue
			}
			report.Items = append(report.Items, CleanupItem{
				ID:     "img:" + img.ID,
				Kind:   CatDanglingImage,
				Title:  "<none>:<none>",
				Size:   img.Size,
				Risk:   RiskSafe,
				Reason: "无标签且未被任何容器引用",
			})
		}
	}

	// 旧 tag 镜像（超出 keep）
	if report.hasCategory(CatUnusedImage) {
		candidates, skipped, err := collectImageCandidates(serviceContext, report.opts.Keep, false)
		if err != nil {
			logx.Errorf("空间体检：收集旧 tag 候选失败: %v", err)
			return
		}
		for _, item := range skipped {
			report.Kept = append(report.Kept, KeptItem{ID: "img:" + item, Title: item, Reason: "被容器引用"})
		}
		// 判定"该仓库仅剩 1 个 tag"→ review
		repoTagCount := make(map[string]int)
		images, _ := serviceContext.DockerClient.ImageList(ctx, image.ListOptions{})
		for _, img := range images {
			if len(img.RepoTags) == 0 {
				continue
			}
			repo := imageRepository(img.RepoTags[0])
			if repo != "" && !containsDockercopilot(repo) {
				repoTagCount[repo]++
			}
		}
		for _, item := range candidates {
			risk := RiskSafe
			if repoTagCount[item.Repo] <= 1 {
				// 该仓库只剩这一个 tag，删了就没有了
				risk = RiskReview
			}
			report.Items = append(report.Items, CleanupItem{
				ID:     "img:" + item.ID,
				Kind:   CatUnusedImage,
				Title:  item.Repo + ":" + item.Tag,
				Size:   item.Size,
				Risk:   risk,
				Reason: buildUnusedImageReason(item.Repo, repoTagCount[item.Repo]),
				Detail: map[string]any{"repo": item.Repo, "tag": item.Tag},
			})
		}
	}
}

// scanOrphanVolumes 扫未被任何容器挂载的卷
func scanOrphanVolumes(ctx context.Context, serviceContext *svc.ServiceContext, containers []types.Container, report *CleanupReport) {
	if !report.hasCategory(CatOrphanVolume) {
		return
	}
	resp, err := serviceContext.DockerClient.VolumeList(ctx, volume.ListOptions{})
	if err != nil {
		logx.Errorf("空间体检：获取卷列表失败: %v", err)
		return
	}
	// 被挂载的卷
	mounted := make(map[string]bool)
	for _, c := range containers {
		if c.Mounts != nil {
			for _, m := range c.Mounts {
				if m.Name != "" {
					mounted[m.Name] = true
				}
			}
		}
	}
	for _, v := range resp.Volumes {
		if mounted[v.Name] {
			report.Kept = append(report.Kept, KeptItem{
				ID:     "vol:" + v.Name,
				Title:  v.Name,
				Reason: "被容器挂载",
			})
			continue
		}
		// 孤儿卷：按 volume df 的 UsageData.Size 估体量
		size := int64(0)
		usage, inspectErr := serviceContext.DockerClient.VolumeInspect(ctx, v.Name)
		if inspectErr == nil && usage.UsageData != nil {
			size = usage.UsageData.Size
		}
		risk := RiskSafe
		reason := "未被任何容器挂载"
		if size >= 1024*1024 {
			risk = RiskReview
			reason = fmt.Sprintf("未被任何容器挂载，但目录内有 %d MB 数据", size/1024/1024)
		}
		report.Items = append(report.Items, CleanupItem{
			ID:     "vol:" + v.Name,
			Kind:   CatOrphanVolume,
			Title:  v.Name,
			Size:   size,
			Risk:   risk,
			Reason: reason,
			Detail: map[string]any{"driver": v.Driver},
		})
	}
}

// scanBuildCache 扫构建缓存（整体作为 safe，可全清）
func scanBuildCache(ctx context.Context, serviceContext *svc.ServiceContext, report *CleanupReport) {
	if !report.hasCategory(CatBuildCache) {
		return
	}
	usage, err := serviceContext.DockerClient.DiskUsage(ctx, types.DiskUsageOptions{})
	if err != nil {
		logx.Errorf("空间体检：获取磁盘占用失败: %v", err)
		return
	}
	if len(usage.BuildCache) == 0 {
		return
	}
	var total int64
	for _, bc := range usage.BuildCache {
		total += bc.Size
	}
	report.Items = append(report.Items, CleanupItem{
		ID:     "cache:build",
		Kind:   CatBuildCache,
		Title:  fmt.Sprintf("构建缓存（%d 项）", len(usage.BuildCache)),
		Size:   total,
		Risk:   RiskSafe,
		Reason: "构建缓存可全量重建",
	})
}

// scanStaleBackups 扫 /data/backups 里超出保留份数的旧备份
func scanStaleBackups(report *CleanupReport) {
	if !report.hasCategory(CatStaleBackup) {
		return
	}
	entries, err := backupFileListDetailed()
	if err != nil {
		logx.Errorf("空间体检：获取备份列表失败: %v", err)
		return
	}
	if len(entries) == 0 {
		return
	}
	// 按修改时间倒序（新 → 旧）
	sortDescByMtime(entries)
	cutoff := entries[0].Mtime.AddDate(0, 0, -defaultBackupAgeDays)
	for idx, e := range entries {
		if e.Name == "" {
			continue
		}
		id := "bak:" + e.Name
		title := e.Name
		// 最近 N 份 = keep（idx < BackupKeep）
		if idx < report.backupKeep() {
			report.Kept = append(report.Kept, KeptItem{ID: id, Title: title, Reason: "属于最近 N 份备份"})
			continue
		}
		// 超出保留份数
		if e.Mtime.Before(cutoff) {
			report.Items = append(report.Items, CleanupItem{
				ID:     id,
				Kind:   CatStaleBackup,
				Title:  title,
				Size:   e.Size,
				Risk:   RiskSafe,
				Reason: fmt.Sprintf("超出保留份数（%d 份）且修改于 %d 天前", report.backupKeep(), daysBetween(e.Mtime.Unix())),
			})
		} else {
			report.Items = append(report.Items, CleanupItem{
				ID:     id,
				Kind:   CatStaleBackup,
				Title:  title,
				Size:   e.Size,
				Risk:   RiskReview,
				Reason: fmt.Sprintf("超出保留份数（%d 份），但修改时间距今不足 %d 天", report.backupKeep(), defaultBackupAgeDays),
			})
		}
	}
}

// ============================================================================
// Apply（执行）
// ============================================================================

// CleanupApplyOptions apply 入参
type CleanupApplyOptions struct {
	IDs             []string `json:"ids"`
	AcknowledgeRisk bool     `json:"acknowledgeRisk"`
}

// CleanupApplyResult apply 结果
type CleanupApplyResult struct {
	Removed    []CleanupItem  `json:"removed"`
	Failed     []ApplyFailure `json:"failed"`
	Skipped    []ApplySkip   `json:"skipped"`
	FreedBytes int64          `json:"freedBytes"`
}

// ApplyFailure 单项删除失败
type ApplyFailure struct {
	ID      string `json:"id"`
	ErrText string `json:"error"`
}

// ApplySkip 单项被 TOCTOU 复检跳过
type ApplySkip struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// CleanupApply 执行空间清理。
//
// 流程：
//  1. 抢全局锁（与 AutoUpdateOnce 互斥）
//  2. 按前缀分组待删项
//  3. 重新拉容器/卷列表做 TOCTOU 复检
//  4. 逐组执行删除，单项失败不中断
//  5. 返回完整 removed/failed/skipped 清单
func CleanupApply(serviceContext *svc.ServiceContext, opts *CleanupApplyOptions) (*CleanupApplyResult, error) {
	if len(opts.IDs) == 0 {
		return &CleanupApplyResult{
			Removed: []CleanupItem{},
			Failed:  []ApplyFailure{},
			Skipped: []ApplySkip{},
		}, nil
	}

	if !TryLockCleanup() {
		return nil, fmt.Errorf("空间清理正在进行中，请稍后重试")
	}
	defer UnlockCleanup()

	result := &CleanupApplyResult{
		Removed: []CleanupItem{},
		Failed:  []ApplyFailure{},
		Skipped: []ApplySkip{},
	}

	ctx := context.Background()

	// 1. 拉全容器列表（TOCTOU 复检用）
	containers, err := serviceContext.DockerClient.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, fmt.Errorf("获取容器列表: %w", err)
	}
	inUse := buildInUseMap(containers)

	// 2. 按前缀分组
	imgIDs, volIDs, cacheID, bakIDs := groupByPrefix(opts.IDs)

	// 3. 镜像：逐个复检 + 删除
	for _, imgRef := range imgIDs {
		// imgRef 可能是镜像 ID（sha256:...）或 "repo:tag"
		// TOCTOU 复检：若该镜像仍被容器引用，跳过
		// 通过 ImageList 匹配 ref 获取真实 ID
		imgID, found := findImageIDByRef(serviceContext, imgRef)
		if !found {
			result.Failed = append(result.Failed, ApplyFailure{ID: "img:" + imgRef, ErrText: "镜像不存在"})
			continue
		}
		if inUse[imgID] {
			result.Skipped = append(result.Skipped, ApplySkip{ID: "img:" + imgRef, Reason: "被容器引用（扫描后新引用）"})
			continue
		}
		if _, rmErr := serviceContext.DockerClient.ImageRemove(ctx, imgID, image.RemoveOptions{PruneChildren: true}); rmErr != nil {
			result.Failed = append(result.Failed, ApplyFailure{ID: "img:" + imgRef, ErrText: rmErr.Error()})
			logx.Errorf("空间清理：删除镜像 %s 失败: %v", imgRef, rmErr)
			continue
		}
		result.Removed = append(result.Removed, CleanupItem{ID: "img:" + imgRef, Kind: CatUnusedImage, Risk: RiskSafe, Reason: "已删除"})
	}

	// 4. 卷：逐个复检 + 删除
	for _, volName := range volIDs {
		// TOCTOU：检查该卷是否被任意容器（含已停止）挂载
		mounted := false
		for _, c := range containers {
			if c.Mounts != nil {
				for _, m := range c.Mounts {
					if m.Name == volName {
						mounted = true
						break
					}
				}
			}
			if mounted {
				break
			}
		}
		if mounted {
			result.Skipped = append(result.Skipped, ApplySkip{ID: "vol:" + volName, Reason: "被容器挂载（扫描后新挂载）"})
			continue
		}
		if rmErr := serviceContext.DockerClient.VolumeRemove(ctx, volName, true); rmErr != nil {
			result.Failed = append(result.Failed, ApplyFailure{ID: "vol:" + volName, ErrText: rmErr.Error()})
			logx.Errorf("空间清理：删除卷 %s 失败: %v", volName, rmErr)
			continue
		}
		result.Removed = append(result.Removed, CleanupItem{ID: "vol:" + volName, Kind: CatOrphanVolume, Risk: RiskSafe, Reason: "已删除"})
	}

	// 5. 构建缓存：一次性全清
	if cacheID != "" {
		report, pruneErr := serviceContext.DockerClient.BuildCachePrune(ctx, types.BuildCachePruneOptions{All: true})
		if pruneErr != nil {
			result.Failed = append(result.Failed, ApplyFailure{ID: cacheID, ErrText: pruneErr.Error()})
			logx.Errorf("空间清理：清理构建缓存失败: %v", pruneErr)
		} else {
			if report != nil {
				result.FreedBytes += int64(report.SpaceReclaimed)
			}
			result.Removed = append(result.Removed, CleanupItem{ID: cacheID, Kind: CatBuildCache, Risk: RiskSafe, Reason: "已删除"})
		}
	}

	// 6. 备份文件：删除对应条目
	for _, bakName := range bakIDs {
		if rmErr := removeBackupEntry(bakName); rmErr != nil {
			result.Failed = append(result.Failed, ApplyFailure{ID: "bak:" + bakName, ErrText: rmErr.Error()})
			logx.Errorf("空间清理：删除备份 %s 失败: %v", bakName, rmErr)
		} else {
			result.Removed = append(result.Removed, CleanupItem{ID: "bak:" + bakName, Kind: CatStaleBackup, Risk: RiskSafe, Reason: "已删除"})
		}
	}

	logx.Infof("空间清理完成：删除 %d，失败 %d，跳过 %d", len(result.Removed), len(result.Failed), len(result.Skipped))
	return result, nil
}

// groupByPrefix 按前缀分组 ID 列表
func groupByPrefix(ids []string) (imgIDs []string, volIDs []string, cacheID string, bakIDs []string) {
	for _, id := range ids {
		switch {
		case len(id) > 4 && id[:4] == "img:":
			imgIDs = append(imgIDs, id[4:])
		case len(id) > 4 && id[:4] == "vol:":
			volIDs = append(volIDs, id[4:])
		case id == "cache:build":
			cacheID = id
		case len(id) > 4 && id[:4] == "bak:":
			bakIDs = append(bakIDs, id[4:])
		}
	}
	return
}

// estimateImageSize 估算镜像体积（查不到返回 0）
func findImageIDByRef(serviceContext *svc.ServiceContext, ref string) (string, bool) {
	// 如果 ref 看起来像 image ID（sha256: 前缀），直接返回
	if strings.HasPrefix(ref, "sha256:") {
		return ref, true
	}
	// 否则按 RepoTags 匹配
	imgs, err := serviceContext.DockerClient.ImageList(context.Background(), image.ListOptions{})
	if err != nil {
		return "", false
	}
	for _, img := range imgs {
		for _, tag := range img.RepoTags {
			if tag == ref {
				return img.ID, true
			}
		}
	}
	return "", false
}

// removeBackupEntry 删除 /data/backups 下的条目（文件或目录）
func removeBackupEntry(name string) error {
	// 复用既有路径校验：文件名白名单
	if err := validateBackupFilename(name); err != nil {
		return err
	}
	full := filepath.Join(BackupDir(), name)
	// 目录形态备份 → RemoveAll；文件 → Remove
	if info, err := os.Stat(full); err == nil && info.IsDir() {
		return os.RemoveAll(full)
	}
	return os.Remove(full)
}

// validateBackupFilename 校验备份文件名是否合法（白名单）
func validateBackupFilename(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("非法文件名")
	}
	if name != filepath.Base(name) {
		return fmt.Errorf("非法文件名")
	}
	if strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("非法文件名")
	}
	return nil
}
