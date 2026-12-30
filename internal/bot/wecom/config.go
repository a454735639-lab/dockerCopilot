package wecom

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onlyLTY/dockerCopilot/internal/svc"
)

const (
	// DefaultAPIBase 企业微信自建应用 API 地址（参照 MoviePilot v3 的 wechat 模块）。
	DefaultAPIBase = "https://qyapi.weixin.qq.com"
	// DefaultTimeout 单次 HTTP 请求超时。
	DefaultTimeout = 20 * time.Second
)

// Config 企业微信自建应用通知配置。
// 采用自建应用模式（corpid + agentid + secret），与 MoviePilot v3 一致，
// 通过 gettoken 换取 access_token，再调用 message/send 发送 text 消息。
type Config struct {
	Enabled   bool
	CorpID    string
	AgentID   string
	AppSecret string
	// 可选代理，形如 http://127.0.0.1:7890 或 socks5://...（为空则不使用代理）
	ProxyURL string
	// 可选自定义 API 地址，用于测试或代理网关
	APIBase string
	// 启动时是否发送一条启动通知。默认关闭，避免每次重启都打扰。
	StartupNotify bool
	// 是否附带镜像更新摘要（读取 release notes）。默认开启，失败时静默降级。
	ReleaseSummary bool
}

// ConfigFromRuntime 从运行时配置映射读取企业微信配置。
func ConfigFromRuntime(cfg svc.BackupRuntimeConfig) Config {
	wc := cfg.WeCom
	return Config{
		Enabled:        svc.AsBool(wc["enabled"]),
		CorpID:         strings.TrimSpace(svc.AsString(wc["corp_id"], "")),
		AgentID:        strings.TrimSpace(svc.AsString(wc["agent_id"], "")),
		AppSecret:      strings.TrimSpace(svc.AsString(wc["app_secret"], "")),
		ProxyURL:       strings.TrimSpace(svc.AsString(wc["proxy_url"], "")),
		APIBase:        strings.TrimSpace(svc.AsString(wc["api_base"], "")),
		StartupNotify:  svc.AsBool(wc["startup_notify"]),
		ReleaseSummary: boolWithDefault(wc["release_summary"], true),
	}
}

// boolWithDefault 读取布尔配置，键缺失时使用默认值。
func boolWithDefault(v interface{}, fallback bool) bool {
	if v == nil {
		return fallback
	}
	return svc.AsBool(v)
}

// Normalized 返回规范化配置：清理空白、补全默认值。
func (c Config) Normalized() Config {
	c.CorpID = strings.TrimSpace(c.CorpID)
	c.AgentID = strings.TrimSpace(c.AgentID)
	c.AppSecret = strings.TrimSpace(c.AppSecret)
	c.ProxyURL = strings.TrimSpace(c.ProxyURL)
	if strings.TrimSpace(c.APIBase) == "" {
		c.APIBase = DefaultAPIBase
	}
	c.APIBase = strings.TrimRight(c.APIBase, "/")
	return c
}

// Valid 报告配置是否具备发送所需的最少字段。
func (c Config) Valid() bool {
	return c.Enabled &&
		c.CorpID != "" &&
		c.AgentID != "" &&
		c.AppSecret != ""
}

// TokenRefreshSkew 返回令牌过期前的提前刷新窗口，避免临期点失效。
func (c Config) TokenRefreshSkew() time.Duration {
	return 2 * time.Minute
}

// defaultHTTPClient 返回配置了可选代理的 HTTP 客户端。
// 代理为空时保持默认 Transport（直连）。
func defaultHTTPClient(cfg Config) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if proxyURL := strings.TrimSpace(cfg.ProxyURL); proxyURL != "" {
		if parsed, err := url.Parse(proxyURL); err == nil && parsed.Scheme != "" && parsed.Host != "" {
			transport.Proxy = http.ProxyURL(parsed)
		}
	}
	return &http.Client{Timeout: DefaultTimeout, Transport: transport}
}
