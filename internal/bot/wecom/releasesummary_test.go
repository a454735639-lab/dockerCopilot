package wecom

import (
	"strings"
	"testing"
	"time"
)

func TestGitHubRepoFromURL(t *testing.T) {
	cases := map[string]string{
		"https://github.com/owner/repo":          "owner/repo",
		"https://github.com/owner/repo.git":      "owner/repo",
		"git@github.com:owner/repo.git":          "owner/repo",
		"https://github.com/owner/repo/releases": "owner/repo",
		"https://hub.docker.com/r/owner/repo":    "",
		"":                                       "",
	}
	for raw, want := range cases {
		if got := githubRepoFromURL(raw); got != want {
			t.Fatalf("githubRepoFromURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestSummarizeReleaseNotes(t *testing.T) {
	raw := "# v1.2.3\n\n- 修复登录问题\n* 新增深色模式\n<!-- 注释 -->\n更多内容"
	got := summarizeReleaseNotes(raw)
	if !strings.Contains(got, "修复登录问题") || !strings.Contains(got, "新增深色模式") {
		t.Fatalf("summarizeReleaseNotes() = %q", got)
	}
	if strings.Contains(got, "<!--") || strings.Contains(got, "# v1.2.3") {
		t.Fatalf("summarizeReleaseNotes() 未清理 Markdown 噪音: %q", got)
	}
	if strings.ContainsAny(got, "\n\r") {
		t.Fatalf("summarizeReleaseNotes() 应压成单行: %q", got)
	}
}

func TestReleaseSummaryLine(t *testing.T) {
	line := ReleaseSummaryLine(ReleaseSummary{
		Notes:       "修复登录问题",
		PublishedAt: "2024-05-01T12:00:00Z",
	})
	if !strings.Contains(line, "修复登录问题") || !strings.Contains(line, "发布于") {
		t.Fatalf("ReleaseSummaryLine() = %q", line)
	}
	if ReleaseSummaryLine(ReleaseSummary{}) != "" {
		t.Fatalf("空摘要应返回空串")
	}
}

func TestDockerHubRepoAndTag(t *testing.T) {
	repo, tag, ok := dockerHubRepoAndTag("nginx:1.25")
	if !ok || repo != "library/nginx" || tag != "1.25" {
		t.Fatalf("dockerHubRepoAndTag() = %q %q %v", repo, tag, ok)
	}
	if _, _, ok := dockerHubRepoAndTag("ghcr.io/owner/repo:latest"); ok {
		t.Fatalf("非 Docker Hub 镜像应返回 false")
	}
}

func TestReleaseSummaryHTTPClientTimeout(t *testing.T) {
	client := releaseSummaryHTTPClient()
	if client.Timeout != releaseSummaryTimeout {
		t.Fatalf("timeout = %v, want %v", client.Timeout, releaseSummaryTimeout)
	}
}

func TestReleaseSummaryCache(t *testing.T) {
	key := "cache-test-ref"
	summary := ReleaseSummary{Source: "github", Notes: "缓存命中"}
	cachePutReleaseSummary(key, summary)
	if got, ok := cacheGetReleaseSummary(key); !ok || got.Notes != "缓存命中" {
		t.Fatalf("cacheGetReleaseSummary() = %+v, %v", got, ok)
	}
	// 过期后不再命中
	cachePutReleaseSummary(key, summary)
	summaryCacheMu.Lock()
	entry := summaryCache[key]
	entry.expires = time.Now().Add(-time.Minute)
	summaryCache[key] = entry
	summaryCacheMu.Unlock()
	if _, ok := cacheGetReleaseSummary(key); ok {
		t.Fatalf("过期条目应不命中")
	}
}
