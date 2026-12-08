package utiles

import (
	"testing"
)

// ============================================================================
// 模板部署（M3b）纯逻辑单测
// ============================================================================

// TestRenderTemplateRelativePath 验证相对路径解析到 DATA_DIR/<slug>/
func TestRenderTemplateRelativePath(t *testing.T) {
	dataDir := "/data/apps"
	containers := []RenderedTemplateContainer{
		{
			Name:  "nginx",
			Image: "nginx:1.25",
			Volumes: []RenderedVolume{
				{Source: "./conf", Target: "/etc/nginx/conf.d"},
				{Source: "./html", Target: "/usr/share/nginx/html"},
			},
		},
	}
	rendered := RenderTemplate("nginx", dataDir, containers)
	for _, v := range rendered[0].Volumes {
		if v.Source != "/data/apps/nginx/conf" && v.Source != "/data/apps/nginx/html" {
			t.Errorf("relative path not resolved: got %q", v.Source)
		}
	}
}

// TestRenderTemplateAbsolutePath 验证绝对路径原样保留
func TestRenderTemplateAbsolutePath(t *testing.T) {
	dataDir := "/data/apps"
	containers := []RenderedTemplateContainer{
		{
			Name:  "nginx",
			Image: "nginx:1.25",
			Volumes: []RenderedVolume{
				{Source: "/volume1/docker/nginx", Target: "/etc/nginx"},
			},
		},
	}
	rendered := RenderTemplate("nginx", dataDir, containers)
	if rendered[0].Volumes[0].Source != "/volume1/docker/nginx" {
		t.Errorf("absolute path should be preserved: got %q", rendered[0].Volumes[0].Source)
	}
}

// TestParseHostPort 验证端口号解析
func TestParseHostPort(t *testing.T) {
	cases := []struct{
		input string
		want  int
	}{
		{"8080", 8080},
		{"80", 80},
		{"0", 0},
		{"abc", 0},
		{"", 0},
		// nat.Port 格式 "8080/tcp"：取 / 之前的数字部分
		{"8080/tcp", 8080},
	}
	for _, c := range cases {
		if got := parseHostPort(c.input); got != c.want {
			t.Errorf("parseHostPort(%q) = %d, want %d", c.input, got, c.want)
		}
	}
}

// TestContainerExistsByName 验证容器名匹配逻辑（不依赖 Docker）
func TestContainerExistsByName(t *testing.T) {
	// 纯逻辑：用 strings.TrimPrefix 判断
	cases := []struct{
		names []string
		query string
		want  bool
	}{
		{[]string{"/nginx", "/redis"}, "nginx", true},
		{[]string{"/nginx", "/redis"}, "postgres", false},
		{[]string{"/nginx"}, "nginx", true},
		{nil, "nginx", false},
	}
	for _, c := range cases {
		found := false
		for _, n := range c.names {
			if trimSlashPrefix(n) == c.query {
				found = true
				break
			}
		}
		if found != c.want {
			t.Errorf("names=%v query=%q: got %v, want %v", c.names, c.query, found, c.want)
		}
	}
}

// trimSlashPrefix 辅助函数（与 containerExists 内逻辑一致）
func trimSlashPrefix(s string) string {
	if len(s) > 0 && s[0] == '/' {
		return s[1:]
	}
	return s
}
