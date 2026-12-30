package wecom

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/distribution/reference"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/zeromicro/go-zero/core/logx"
)

const (
	// releaseSummaryTTL 缓存有效期：避免每次检测都打外部接口。
	releaseSummaryTTL = time.Hour
	// releaseSummaryMaxKeep 缓存条目上限，防止长时间运行无限增长。
	releaseSummaryMaxKeep = 128
	// releaseSummaryMaxLen 摘要正文最大长度（按 rune 计）。
	releaseSummaryMaxLen = 220
	// releaseSummaryMaxItems 单次通知最多附带多少条摘要（控制请求量）。
	releaseSummaryMaxItems = 3
	// releaseSummaryTimeout 单次外部请求超时。
	releaseSummaryTimeout = 8 * time.Second
	// releaseSummaryTotalTimeout 单个镜像摘要抓取的总超时（GitHub + Docker Hub 多级请求叠加）。
	releaseSummaryTotalTimeout = 15 * time.Second
)

// ReleaseSummary 镜像更新摘要（尽力而为，可能为空）。
type ReleaseSummary struct {
	// Source 摘要来源：github / dockerhub。
	Source string
	// PublishedAt 远端版本发布时间（RFC3339 或原始字符串）。
	PublishedAt string
	// Notes 变更说明正文（已截断、已去除 Markdown 噪音）。
	Notes string
	// URL 详情页地址（便于人工查看完整变更）。
	URL string
}

// Empty 报告摘要是否为空。
func (s ReleaseSummary) Empty() bool {
	return s.Source == "" && s.Notes == "" && s.PublishedAt == "" && s.URL == ""
}

type summaryCacheEntry struct {
	summary ReleaseSummary
	expires time.Time
}

var (
	summaryCacheMu sync.Mutex
	summaryCache   = map[string]summaryCacheEntry{}
)

func cacheGetReleaseSummary(key string) (ReleaseSummary, bool) {
	summaryCacheMu.Lock()
	defer summaryCacheMu.Unlock()
	entry, ok := summaryCache[key]
	if !ok || time.Now().After(entry.expires) {
		return ReleaseSummary{}, false
	}
	return entry.summary, true
}

func cachePutReleaseSummary(key string, summary ReleaseSummary) {
	summaryCacheMu.Lock()
	defer summaryCacheMu.Unlock()
	if len(summaryCache) >= releaseSummaryMaxKeep {
		// 简单淘汰：清掉已过期项；若仍满则整体清空，避免无界增长。
		now := time.Now()
		for k, v := range summaryCache {
			if now.After(v.expires) {
				delete(summaryCache, k)
			}
		}
		if len(summaryCache) >= releaseSummaryMaxKeep {
			summaryCache = map[string]summaryCacheEntry{}
		}
	}
	summaryCache[key] = summaryCacheEntry{summary: summary, expires: time.Now().Add(releaseSummaryTTL)}
}

func releaseSummaryHTTPClient() *http.Client {
	return &http.Client{
		Timeout: releaseSummaryTimeout,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
		},
	}
}

// fetchReleaseSummaries 为若干镜像并发获取更新摘要。
// 任何失败都静默降级为空摘要，绝不影响通知发送。
func fetchReleaseSummaries(ctx context.Context, svcCtx *svc.ServiceContext, imageRefs []string) map[string]ReleaseSummary {
	result := make(map[string]ReleaseSummary, len(imageRefs))
	if len(imageRefs) == 0 {
		return result
	}
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	client := releaseSummaryHTTPClient()
	// 控制单次通知的外部请求量：最多为前若干个镜像抓取摘要。
	if len(imageRefs) > releaseSummaryMaxItems {
		imageRefs = imageRefs[:releaseSummaryMaxItems]
	}
	seen := make(map[string]struct{}, len(imageRefs))
	for _, ref := range imageRefs {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		if _, ok := seen[ref]; ok {
			continue
		}
		seen[ref] = struct{}{}
		if cached, ok := cacheGetReleaseSummary(ref); ok {
			result[ref] = cached
			continue
		}
		wg.Add(1)
		go func(ref string) {
			defer wg.Done()
			itemCtx, cancel := context.WithTimeout(ctx, releaseSummaryTotalTimeout)
			defer cancel()
			summary := fetchOneReleaseSummary(itemCtx, svcCtx, client, ref)
			cachePutReleaseSummary(ref, summary)
			mu.Lock()
			result[ref] = summary
			mu.Unlock()
		}(ref)
	}
	wg.Wait()
	return result
}

func fetchOneReleaseSummary(ctx context.Context, svcCtx *svc.ServiceContext, client *http.Client, imageRef string) ReleaseSummary {
	// 1) 优先用镜像标签里声明的源码仓库（GitHub），能拿到真正的变更说明。
	if source := imageSourceRepository(ctx, svcCtx, imageRef); source != "" {
		if summary, ok := fetchGitHubReleaseSummary(ctx, client, source); ok {
			return summary
		}
	}
	// 2) 兜底：Docker Hub 标签接口，给出发布时间与 digest。
	if summary, ok := fetchDockerHubTagSummary(ctx, client, imageRef); ok {
		return summary
	}
	return ReleaseSummary{}
}

// imageSourceRepository 读取镜像的 org.opencontainers.image.source 等标签，
// 返回形如 "owner/repo" 的 GitHub 仓库标识；取不到时返回空串。
func imageSourceRepository(ctx context.Context, svcCtx *svc.ServiceContext, imageRef string) string {
	if svcCtx == nil || svcCtx.DockerClient == nil {
		return ""
	}
	inspect, _, err := svcCtx.DockerClient.ImageInspectWithRaw(ctx, imageRef)
	if err != nil {
		return ""
	}
	if inspect.Config == nil || len(inspect.Config.Labels) == 0 {
		return ""
	}
	labels := inspect.Config.Labels
	for _, key := range []string{
		"org.opencontainers.image.source",
		"org.label-schema.vcs-url",
		"org.opencontainers.image.url",
	} {
		if repo := githubRepoFromURL(labels[key]); repo != "" {
			return repo
		}
	}
	return ""
}

var githubRepoPattern = regexp.MustCompile(`github\.com[/:]([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)`)

// githubRepoFromURL 从 https://github.com/owner/repo 之类的地址中提取 owner/repo。
func githubRepoFromURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	match := githubRepoPattern.FindStringSubmatch(raw)
	if len(match) != 3 {
		return ""
	}
	owner, repo := match[1], strings.TrimSuffix(match[2], ".git")
	if owner == "" || repo == "" {
		return ""
	}
	return owner + "/" + repo
}

func fetchGitHubReleaseSummary(ctx context.Context, client *http.Client, ownerRepo string) (ReleaseSummary, bool) {
	endpoint := "https://api.github.com/repos/" + ownerRepo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ReleaseSummary{}, false
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "dockerCopilot-wecom")

	resp, err := client.Do(req)
	if err != nil {
		logx.Infof("获取 GitHub release 摘要失败 %s: %v", ownerRepo, err)
		return ReleaseSummary{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ReleaseSummary{}, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return ReleaseSummary{}, false
	}
	var payload struct {
		Name        string `json:"name"`
		TagName     string `json:"tag_name"`
		PublishedAt string `json:"published_at"`
		Body        string `json:"body"`
		HTMLURL     string `json:"html_url"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ReleaseSummary{}, false
	}
	summary := ReleaseSummary{
		Source:      "github",
		PublishedAt: payload.PublishedAt,
		Notes:       summarizeReleaseNotes(payload.Body),
		URL:         payload.HTMLURL,
	}
	if summary.Notes == "" {
		summary.Notes = strings.TrimSpace(payload.Name)
	}
	if summary.Notes == "" && summary.PublishedAt == "" && summary.URL == "" {
		return ReleaseSummary{}, false
	}
	return summary, true
}

func fetchDockerHubTagSummary(ctx context.Context, client *http.Client, imageRef string) (ReleaseSummary, bool) {
	repo, tag, ok := dockerHubRepoAndTag(imageRef)
	if !ok {
		return ReleaseSummary{}, false
	}
	endpoint := fmt.Sprintf("https://hub.docker.com/v2/repositories/%s/tags/%s", repo, url.PathEscape(tag))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ReleaseSummary{}, false
	}
	req.Header.Set("User-Agent", "dockerCopilot-wecom")
	resp, err := client.Do(req)
	if err != nil {
		logx.Infof("获取 Docker Hub 标签摘要失败 %s:%s: %v", repo, tag, err)
		return ReleaseSummary{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ReleaseSummary{}, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return ReleaseSummary{}, false
	}
	var payload struct {
		LastUpdated string `json:"last_updated"`
		Digest      string `json:"digest"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ReleaseSummary{}, false
	}
	if strings.TrimSpace(payload.LastUpdated) == "" && strings.TrimSpace(payload.Digest) == "" {
		return ReleaseSummary{}, false
	}
	summary := ReleaseSummary{
		Source:      "dockerhub",
		PublishedAt: strings.TrimSpace(payload.LastUpdated),
		URL:         "https://hub.docker.com/r/" + repo + "/tags?name=" + url.QueryEscape(tag),
	}
	if digest := strings.TrimSpace(payload.Digest); digest != "" {
		summary.Notes = "digest " + shortenDigest(digest)
	}
	return summary, true
}

// dockerHubRepoAndTag 从镜像引用中解析 Docker Hub 的 owner/repo 与 tag。
// 非 Docker Hub 镜像（带私有仓库域名）返回 false。
func dockerHubRepoAndTag(imageRef string) (string, string, bool) {
	named, err := reference.ParseNormalizedNamed(strings.TrimSpace(imageRef))
	if err != nil {
		return "", "", false
	}
	domain := reference.Domain(named)
	if domain != "docker.io" && domain != "index.docker.io" && domain != "registry-1.docker.io" {
		return "", "", false
	}
	tagged, isTagged := named.(reference.NamedTagged)
	tag := "latest"
	if isTagged {
		tag = tagged.Tag()
	}
	path := reference.Path(named)
	if path == "" {
		return "", "", false
	}
	return path, tag, true
}

// summarizeReleaseNotes 把 Markdown 变更说明压成一行可读摘要。
func summarizeReleaseNotes(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lines := make([]string, 0, 4)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimLeft(line, "#*-+• ")
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "<!--") {
			continue
		}
		lines = append(lines, line)
		if len(lines) == 3 {
			break
		}
	}
	notes := strings.Join(lines, "；")
	notes = strings.Join(strings.Fields(notes), " ")
	return shortenText(notes, releaseSummaryMaxLen)
}

func shortenDigest(digest string) string {
	digest = strings.TrimPrefix(strings.TrimSpace(digest), "sha256:")
	if len(digest) > 12 {
		return digest[:12]
	}
	return digest
}

// ReleaseSummaryLine 生成通知里的一行摘要描述。
func ReleaseSummaryLine(summary ReleaseSummary) string {
	parts := make([]string, 0, 2)
	if summary.Notes != "" {
		parts = append(parts, summary.Notes)
	}
	if summary.PublishedAt != "" {
		parts = append(parts, "发布于 "+shortenText(summary.PublishedAt, 19))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " · ")
}
