package utiles

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// ============================================================================
// 排除规则匹配器
// ============================================================================

// TestExclusionMatcher 验证 ** 通配符路径匹配
func TestExclusionMatcher(t *testing.T) {
	cases := []struct {
		patterns []string
		path     string
		want     bool
	}{
		// ** 匹配任意段数（含 0 段）
		{[]string{"**/cache"}, "a/b/cache", true},
		{[]string{"**/cache"}, "cache", true},
		{[]string{"**/cache/**"}, "cache/x/y", true},
		// ** 匹配 0 段
		{[]string{"cache/**"}, "cache", true},
		// 单段通配符不跨段
		{[]string{"*.log"}, "a.log", true},
		{[]string{"*.log"}, "sub/a.log", false},
		{[]string{"**/*.log"}, "sub/a.log", true},
		// 前导 / 被剔除
		{[]string{"/cache"}, "cache", true},
		// 空模式与空规则
		{nil, "anything", false},
		{[]string{""}, "anything", false},
		// 精确段匹配
		{[]string{"cache"}, "catch", false},
		// ? 单字符
		{[]string{"a?c"}, "abc", true},
		{[]string{"a?c"}, "ac", false},
	}
	for _, c := range cases {
		m := CompileExclusionPatterns(c.patterns)
		if got := m.Match(c.path); got != c.want {
			t.Errorf("Match(%q) patterns=%v: got %v want %v", c.path, c.patterns, got, c.want)
		}
	}
}

// TestExclusionMatcherNoPatterns 验证空匹配器不命中
func TestExclusionMatcherNoPatterns(t *testing.T) {
	m := CompileExclusionPatterns(nil)
	if m.Match("foo/bar") {
		t.Error("empty matcher should never match")
	}
}

// ============================================================================
// 敏感路径判断
// ============================================================================

// TestIsSensitivePath 验证敏感系统目录识别
func TestIsSensitivePath(t *testing.T) {
	sensitive := []string{"/etc", "/etc/passwd", "/usr", "/usr/bin", "/bin", "/boot", "/sys", "/proc", "/dev"}
	for _, p := range sensitive {
		if !isSensitivePath(p) {
			t.Errorf("isSensitivePath(%q) = false, want true", p)
		}
	}
	// 相似前缀但非敏感目录不应误判
	notSensitive := []string{"/etcetera", "/volume1/docker/data", "/data/backups", "/home/user"}
	for _, p := range notSensitive {
		if isSensitivePath(p) {
			t.Errorf("isSensitivePath(%q) = true, want false", p)
		}
	}
}

// ============================================================================
// 备份目录名校验
// ============================================================================

// TestResolveBackupDir 验证目录名白名单与路径穿越防护
func TestResolveBackupDir(t *testing.T) {
	// 建一个临时 BACKUP_DIR，内含一个合法备份目录
	tmp := t.TempDir()
	t.Setenv("BACKUP_DIR", tmp)
	if err := os.MkdirAll(filepath.Join(tmp, "myapp-2026-12-08_091500"), 0755); err != nil {
		t.Fatal(err)
	}

	valid := "myapp-2026-12-08_091500"
	got, err := ResolveBackupDir(valid)
	if err != nil {
		t.Fatalf("ResolveBackupDir(%q) error: %v", valid, err)
	}
	if got != filepath.Join(tmp, valid) {
		t.Errorf("ResolveBackupDir(%q) = %q, want %q", valid, got, filepath.Join(tmp, valid))
	}

	// 非法：路径穿越、含斜杠、空、不存在、绝对路径注入
	invalid := []string{
		"",
		"../escape",
		"a/b",
		`a\b`,
		"nonexistent-dir",
		".",
		"..",
	}
	for _, name := range invalid {
		if _, err := ResolveBackupDir(name); err == nil {
			t.Errorf("ResolveBackupDir(%q) should fail, got nil error", name)
		}
	}
}

// ============================================================================
// 打包 / 解包 roundtrip 与 sha256 校验
// ============================================================================

// buildSampleTree 造一个含常规文件、子目录、符号链接的样本树
func buildSampleTree(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "sub", "deep"), 0755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"top.txt":        "top level content",
		"sub/a.txt":      "aaa",
		"sub/deep/b.txt": "bbb deeper",
	}
	for rel, content := range files {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// 符号链接（指向树内文件，不逃逸）
	// Windows 创建符号链接需要管理员/开发者模式特权，仅在非 Windows 上验证。
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join("sub", "a.txt"), filepath.Join(root, "link.txt")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
	}
}

// TestPackExtractRoundtrip 验证打包后再解包能还原内容，且 sha256 稳定
func TestPackExtractRoundtrip(t *testing.T) {
	src := t.TempDir()
	buildSampleTree(t, src)

	archive := filepath.Join(t.TempDir(), "0-data.tar.gz")
	size, sha, err := packMountPoint(archive, src, CompileExclusionPatterns(nil))
	if err != nil {
		t.Fatalf("packMountPoint: %v", err)
	}
	if size == 0 {
		t.Error("packed size should be > 0")
	}
	// sha256 可复算一致
	if fileSHA256(archive) != sha {
		t.Error("fileSHA256 mismatch after packing")
	}
	// 排除项不影响 sha 稳定性：同内容再打一次应得到相同 sha
	archive2 := filepath.Join(t.TempDir(), "1-data.tar.gz")
	_, sha2, err := packMountPoint(archive2, src, CompileExclusionPatterns(nil))
	if err != nil {
		t.Fatalf("packMountPoint #2: %v", err)
	}
	if sha != sha2 {
		t.Errorf("sha not deterministic: %s vs %s", sha, sha2)
	}

	// 解包到新目录并校验内容
	dest := t.TempDir()
	if err := safeExtract(archive, dest); err != nil {
		t.Fatalf("safeExtract: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "sub", "deep", "b.txt"))
	if err != nil {
		t.Fatalf("read restored file: %v", err)
	}
	if string(got) != "bbb deeper" {
		t.Errorf("restored content = %q, want %q", got, "bbb deeper")
	}
	// 符号链接被还原（仅非 Windows 验证，Windows 无法创建 symlink）
	if runtime.GOOS != "windows" {
		if fi, err := os.Lstat(filepath.Join(dest, "link.txt")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("symlink not restored: err=%v", err)
		}
	}
}

// TestPackExclude 验证排除规则在打包时生效
func TestPackExclude(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "node_modules", "pkg"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "keep.txt"), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "node_modules", "pkg", "junk.js"), []byte("junk"), 0644); err != nil {
		t.Fatal(err)
	}

	archive := filepath.Join(t.TempDir(), "0.tar.gz")
	if _, _, err := packMountPoint(archive, src, CompileExclusionPatterns([]string{"**/node_modules/**"})); err != nil {
		t.Fatalf("packMountPoint: %v", err)
	}

	// 解包后不应存在 node_modules
	dest := t.TempDir()
	if err := safeExtract(archive, dest); err != nil {
		t.Fatalf("safeExtract: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "node_modules")); !os.IsNotExist(err) {
		t.Error("node_modules should be excluded from archive")
	}
	if _, err := os.Stat(filepath.Join(dest, "keep.txt")); err != nil {
		t.Errorf("keep.txt should be present: %v", err)
	}
}

// TestSafeExtractRejectsPathTraversal 验证解包拒绝 "../" 路径穿越条目
func TestSafeExtractRejectsPathTraversal(t *testing.T) {
	// 手工构造一个含 ../ 逃逸条目的 tar.gz
	archive := filepath.Join(t.TempDir(), "evil.tar.gz")
	if err := writeEvilTar(archive, "../../etc/passwd"); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := safeExtract(archive, dest); err == nil {
		t.Error("safeExtract should reject path traversal entry")
	}
}

// TestSafeExtractSkipsEscapingSymlink 验证解包跳过逃逸出根目录的符号链接
func TestSafeExtractSkipsEscapingSymlink(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "evil-link.tar.gz")
	// 构造一个指向 /etc/passwd 的符号链接条目
	if err := writeSymlinkTar(archive, "evil.txt", "/etc/passwd"); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	// 不应报错，但也不应创建逃逸链接
	if err := safeExtract(archive, dest); err != nil {
		t.Fatalf("safeExtract: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dest, "evil.txt")); err == nil {
		t.Error("escaping symlink should have been skipped")
	}
}

// TestVerifyArchiveSHA256 验证 sha256 校验逻辑
func TestVerifyArchiveSHA256(t *testing.T) {
	f := filepath.Join(t.TempDir(), "a.bin")
	content := []byte("hello world")
	if err := os.WriteFile(f, content, 0644); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(content))

	if err := verifyArchiveSHA256(f, sum); err != nil {
		t.Errorf("verifyArchiveSHA256 with correct sum: %v", err)
	}
	if err := verifyArchiveSHA256(f, "deadbeef"); err == nil {
		t.Error("verifyArchiveSHA256 with wrong sum should fail")
	}
	if err := verifyArchiveSHA256(f, ""); err == nil {
		t.Error("verifyArchiveSHA256 with empty sum should fail")
	}
}

// ============================================================================
// 测试辅助：手工构造恶意 tar.gz
// ============================================================================

// writeEvilTar 构造含单个路径穿越条目的 tar.gz
func writeEvilTar(path, evilName string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gzw := gzip.NewWriter(f)
	tw := tar.NewWriter(gzw)
	if err := tw.WriteHeader(&tar.Header{Name: evilName, Typeflag: tar.TypeReg, Size: 4, Mode: 0644}); err != nil {
		return err
	}
	if _, err := tw.Write([]byte("evil")); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gzw.Close()
}

// writeSymlinkTar 构造含单个符号链接条目的 tar.gz
func writeSymlinkTar(path, name, linkname string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gzw := gzip.NewWriter(f)
	tw := tar.NewWriter(gzw)
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: linkname}); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gzw.Close()
}
