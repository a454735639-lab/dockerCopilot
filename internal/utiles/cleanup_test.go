package utiles

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
)

// ============================================================================
// cleanup 单元测试
// ============================================================================

// TestBuildInUseMap 验证镜像 ID 集合构建
func TestBuildInUseMap(t *testing.T) {
	// 空列表
	m := buildInUseMap(nil)
	if len(m) != 0 {
		t.Fatalf("empty containers, got %d entries", len(m))
	}

	// 有引用
	containers := []types.Container{
		{ImageID: "sha256:aaa"},
		{ImageID: "sha256:bbb"},
	}
	m2 := buildInUseMap(containers)
	if len(m2) != 2 || !m2["sha256:aaa"] || !m2["sha256:bbb"] {
		t.Errorf("buildInUseMap got %v, want 2 entries with aaa+bbb", m2)
	}
}

// TestContainsDockercopilot 验证自身镜像保护
func TestContainsDockercopilot(t *testing.T) {
	cases := []struct {
		repo string
		want bool
	}{
		{"onlylty/dockercopilot", true},
		{"DockerCopilot:latest", true},
		{"nginx", false},
		{"whyour/qinglong", false},
		{"DOCKERCOPilot:latest", true}, // 大小写不敏感
	}
	for _, c := range cases {
		got := containsDockercopilot(c.repo)
		if got != c.want {
			t.Errorf("containsDockercopilot(%q) = %v, want %v", c.repo, got, c.want)
		}
	}
}

// TestBackupFileListDetailed 验证备份文件枚举
func TestBackupFileListDetailed(t *testing.T) {
	// 临时目录作为 BACKUP_DIR
	tmp := t.TempDir()
	t.Setenv("BACKUP_DIR", tmp)

	// 创建 3 个文件 + 1 个目录形态备份
	os.WriteFile(filepath.Join(tmp, "backup-2026-01-01_000000.000.json"), []byte("{}"), 0644)
	os.WriteFile(filepath.Join(tmp, "backup-2026-01-02_000000.000.json"), []byte("{}"), 0644)
	os.WriteFile(filepath.Join(tmp, "compose-backup.yaml"), []byte("services: {}"), 0644)
	// 目录形态备份
	dirBackup := filepath.Join(tmp, "qinglong-2026-12-08_091500")
	os.MkdirAll(dirBackup, 0755)
	os.WriteFile(filepath.Join(dirBackup, "manifest.json"), []byte("{}"), 0644)

	entries, err := backupFileListDetailed()
	if err != nil {
		t.Fatalf("backupFileListDetailed error: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("expected 4 entries, got %d: %+v", len(entries), entries)
	}

	// 验证目录形态备份被收录
	var found bool
	for _, e := range entries {
		if e.Name == "qinglong-2026-12-08_091500" {
			found = true
		}
	}
	if !found {
		t.Error("directory-form backup not found in entries")
	}
}

// TestSortDescByMtime 验证倒序排序
func TestSortDescByMtime(t *testing.T) {
	entries := []backupFileEntry{
		{Name: "old", Mtime: time.Now().Add(-48 * time.Hour)},
		{Name: "new", Mtime: time.Now()},
		{Name: "mid", Mtime: time.Now().Add(-24 * time.Hour)},
	}
	sortDescByMtime(entries)
	if entries[0].Name != "new" || entries[1].Name != "mid" || entries[2].Name != "old" {
		t.Errorf("wrong sort order: %v", entries)
	}
}

// TestDaysBetween 验证距今天数计算
func TestDaysBetween(t *testing.T) {
	// 30 天前
	sec := time.Now().Add(-30 * 24 * time.Hour).Unix()
	days := daysBetween(sec)
	if days < 29 || days > 31 {
		t.Errorf("daysBetween(30 days ago) = %d, want ~30", days)
	}

	// 未来时间 → 0
	future := time.Now().Add(10 * time.Hour).Unix()
	if got := daysBetween(future); got != 0 {
		t.Errorf("daysBetween(future) = %d, want 0", got)
	}

	// 无效值 → 0
	if got := daysBetween(0); got != 0 {
		t.Errorf("daysBetween(0) = %d, want 0", got)
	}
}

// TestCleanupScanOptionsNormalize 验证选项归一化
func TestCleanupScanOptionsNormalize(t *testing.T) {
	// 全空 → 填全
	opts := &CleanupScanOptions{}
	opts.Normalize()
	if len(opts.Categories) != 5 {
		t.Errorf("expected 5 categories, got %d", len(opts.Categories))
	}
	if opts.Keep != 2 {
		t.Errorf("expected keep=2 default, got %d", opts.Keep)
	}
	if opts.BackupKeep != 5 {
		t.Errorf("expected backupKeep=5 default, got %d", opts.BackupKeep)
	}

	// 部分指定 → 保留指定值
	opts2 := &CleanupScanOptions{
		Categories: []CleanupCategory{CatDanglingImage},
		Keep:       3,
	}
	opts2.Normalize()
	if len(opts2.Categories) != 1 {
		t.Errorf("expected 1 category, got %d", len(opts2.Categories))
	}
	if opts2.Keep != 3 {
		t.Errorf("expected keep=3, got %d", opts2.Keep)
	}
	if opts2.BackupKeep != 5 {
		t.Errorf("expected backupKeep=5 default, got %d", opts2.BackupKeep)
	}
}

// TestHasCategory 验证类别过滤
func TestHasCategory(t *testing.T) {
	opts := &CleanupScanOptions{
		Categories: []CleanupCategory{CatDanglingImage, CatBuildCache},
	}
	if !opts.hasCategory(CatDanglingImage) {
		t.Error("expected hasCategory(CatDanglingImage) = true")
	}
	if opts.hasCategory(CatOrphanVolume) {
		t.Error("expected hasCategory(CatOrphanVolume) = false")
	}
}

// TestCleanupRiskLevels 验证风险常量
func TestCleanupRiskLevels(t *testing.T) {
	if RiskSafe != "safe" {
		t.Errorf("RiskSafe = %q, want \"safe\"", RiskSafe)
	}
	if RiskReview != "review" {
		t.Errorf("RiskReview = %q, want \"review\"", RiskReview)
	}
}

// TestCleanupCategoryConstants 验证类别常量
func TestCleanupCategoryConstants(t *testing.T) {
	cases := []struct {
		cat  CleanupCategory
		want string
	}{
		{CatDanglingImage, "danglingImage"},
		{CatUnusedImage, "unusedImage"},
		{CatOrphanVolume, "orphanVolume"},
		{CatBuildCache, "buildCache"},
		{CatStaleBackup, "staleBackup"},
	}
	for _, c := range cases {
		if string(c.cat) != c.want {
			t.Errorf("category = %q, want %q", c.cat, c.want)
		}
	}
}

// TestValidateBackupFilename 验证备份文件名白名单校验
func TestValidateBackupFilename(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"backup-2026-01-01_000000.000.json", true},
		{"compose-backup.yaml", true},
		{"qinglong-2026-12-08_091500", true},
		{"", false},
		{"..", false},
		{"/etc/passwd", false},
		{"sub/../file", false},
		{"normal.txt", true},
		{"a/b", false},
	}
	for _, c := range cases {
		err := validateBackupFilename(c.name)
		got := err == nil
		if got != c.want {
			t.Errorf("validateBackupFilename(%q) = %v, want %v (err=%v)", c.name, got, c.want, err)
		}
	}
}

// TestRemoveBackupEntry 验证备份条目删除
func TestRemoveBackupEntry(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("BACKUP_DIR", tmp)

	// 文件删除
	f := filepath.Join(tmp, "old-backup.json")
	os.WriteFile(f, []byte("{}"), 0644)
	if err := removeBackupEntry("old-backup.json"); err != nil {
		t.Fatalf("removeBackupEntry file: %v", err)
	}
	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Error("file should be removed")
	}

	// 目录删除
	d := filepath.Join(tmp, "dir-backup")
	os.MkdirAll(d, 0755)
	os.WriteFile(filepath.Join(d, "manifest.json"), []byte("{}"), 0644)
	if err := removeBackupEntry("dir-backup"); err != nil {
		t.Fatalf("removeBackupEntry dir: %v", err)
	}
	if _, err := os.Stat(d); !os.IsNotExist(err) {
		t.Error("dir should be removed")
	}

	// 非法文件名 → 拒绝
	if err := removeBackupEntry("../evil"); err == nil {
		t.Error("should reject path traversal")
	}
}

// TestGroupByPrefix 验证 ID 前缀路由
func TestGroupByPrefix(t *testing.T) {
	ids := []string{
		"img:sha256:aaa",
		"img:nginx:latest",
		"vol:postgres_data",
		"cache:build",
		"bak:backup-2026-01-01.json",
		"unknown:xyz",
	}
	imgIDs, volIDs, cacheID, bakIDs := groupByPrefix(ids)

	if len(imgIDs) != 2 || imgIDs[0] != "sha256:aaa" || imgIDs[1] != "nginx:latest" {
		t.Errorf("imgIDs = %v", imgIDs)
	}
	if len(volIDs) != 1 || volIDs[0] != "postgres_data" {
		t.Errorf("volIDs = %v", volIDs)
	}
	if cacheID != "cache:build" {
		t.Errorf("cacheID = %q", cacheID)
	}
	if len(bakIDs) != 1 || bakIDs[0] != "backup-2026-01-01.json" {
		t.Errorf("bakIDs = %v", bakIDs)
	}
}

// TestFindByPrefixShasum 验证 sha256: 前缀处理
func TestFindByPrefixShasum(t *testing.T) {
	ids := []string{"img:sha256:deadbeef"}
	imgIDs, _, _, _ := groupByPrefix(ids)
	if len(imgIDs) != 1 || imgIDs[0] != "sha256:deadbeef" {
		t.Errorf("sha256: prefix handling failed: %v", imgIDs)
	}
}
