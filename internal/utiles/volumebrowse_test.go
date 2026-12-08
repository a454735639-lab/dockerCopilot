package utiles

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ============================================================================
// 卷浏览 M3a —— safeJoin 双层路径校验（核心安全点）
// ============================================================================

// TestSafeJoinWithinRoot 验证合法相对路径保持在卷根内
func TestSafeJoinWithinRoot(t *testing.T) {
	root := t.TempDir()
	// 造几层目录
	for _, d := range []string{"/sub", "/sub/deep"} {
		if err := os.MkdirAll(filepath.Join(root, d[1:]), 0755); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		rel  string
		want string
	}{
		{"", root},
		{"/", root},
		{"sub", filepath.Join(root, "sub")},
		{"/sub", filepath.Join(root, "sub")},
		{"sub/deep", filepath.Join(root, "sub", "deep")},
		{"./sub", filepath.Join(root, "sub")},
	}
	for _, c := range cases {
		got, err := safeJoin(root, c.rel)
		if err != nil {
			t.Errorf("safeJoin(root, %q) error: %v", c.rel, err)
			continue
		}
		want := c.want
		if runtime.GOOS == "windows" {
			// Windows 上 EvalSymlinks/TempDir 可能带盘符/大小写差异，只做前缀校验
			if !strings.EqualFold(got, want) {
				if !filepathPrefix(got, root) {
					t.Errorf("safeJoin(root,%q) = %q escaped root", c.rel, got)
				}
			}
		} else if got != want {
			t.Errorf("safeJoin(root, %q) = %q, want %q", c.rel, got, want)
		}
	}
}

// TestSafeJoinRejectsDotDot 验证 ".." 段被拒绝
func TestSafeJoinRejectsDotDot(t *testing.T) {
	root := t.TempDir()
	evil := []string{
		"../escape",
		"sub/../../etc",
		"a/../../b",
		"..",
		"/../..",
	}
	for _, e := range evil {
		if _, err := safeJoin(root, e); err == nil {
			t.Errorf("safeJoin(root, %q) should reject ..", e)
		}
	}
}

// TestSafeJoinRejectsAbsolute 验证拒绝绝对路径注入
func TestSafeJoinRejectsAbsolute(t *testing.T) {
	root := t.TempDir()
	// 以 / 开头但实际是敏感绝对路径
	abs := []string{"/etc", "/etc/passwd", "/C:WindowsSystem32"}
	for _, a := range abs {
		// 这些前导 / 会被 TrimPrefix 成相对路径，但 "etc" 本身不逃逸（在 root/etc）
		// 真正逃逸要靠 ".."，已由上一测覆盖；这里验证前导 / 不触发 panic 且保持在 root 内
		got, err := safeJoin(root, a)
		if err != nil {
			// 允许：路径不存在等
			continue
		}
		// 必须仍在 root 内
		if got != root && !filepathPrefix(got, root) {
			t.Errorf("safeJoin(root, %q) escaped root: %q", a, got)
		}
	}
}

// TestSafeJoinSymlinkEscape 验证 symlink 逃逸被双层校验拦住
func TestSafeJoinSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 创建 symlink 需特权")
	}
	root := t.TempDir()
	outside := t.TempDir()

	// 在 root 内造一个指向 root 外的符号链接
	evil := filepath.Join(root, "evil-link")
	target := outside // 指向卷外
	if err := os.Symlink(target, evil); err != nil {
		t.Fatal(err)
	}

	// 访问 /evil-link 应被第二层 EvalSymlinks 校验拒绝（解析后落在 outside）
	_, err := safeJoin(root, "evil-link")
	if err == nil {
		t.Error("symlink escape should be rejected")
	}
}

// TestSafeJoinSymlinkWithin 验证指向 root 内部的 symlink 放行
func TestSafeJoinSymlinkWithin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 创建 symlink 需特权")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "real"), 0755); err != nil {
		t.Fatal(err)
	}
	// 在 root 内造一个指向 root 内另一目录的软链
	link := filepath.Join(root, "alias")
	if err := os.Symlink(filepath.Join(root, "real"), link); err != nil {
		t.Fatal(err)
	}
	got, err := safeJoin(root, "alias")
	if err != nil {
		t.Errorf("within-root symlink should be allowed: %v", err)
	} else if !filepathPrefix(got, root) {
		t.Errorf("resolved symlink %q not inside root", got)
	}
}

// filepathPrefix 判断 p 是否以 prefix 为目录前缀（Windows/Unix 通用）
func filepathPrefix(p, prefix string) bool {
	if p == prefix {
		return true
	}
	if len(p) <= len(prefix) {
		return false
	}
	if p[len(prefix)] != filepath.Separator {
		return false
	}
	// Windows 路径大小写不敏感
	if runtime.GOOS == "windows" {
		return strings.EqualFold(p[:len(prefix)], prefix)
	}
	return p[:len(prefix)] == prefix
}
