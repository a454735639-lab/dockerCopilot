package wecom

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// negativeCacheTTL gettoken 失败后的负缓存时长。
	// 远小于正常 token 有效期（7200s），既避免限流风暴又能较快恢复。
	negativeCacheTTL = 30 * time.Second
)

// tokenProvider 抽象令牌获取，便于测试注入。
type tokenProvider interface {
	Token(ctx context.Context) (string, error)
	ForceRefresh(ctx context.Context) (string, error)
}

// TokenManager 缓存企业微信 access_token 并在过期前自动刷新。
// 企业微信 access_token 有效期默认 7200 秒，需在过期前主动刷新，
// 否则会收到 errcode 40014 / 42001（token 失效）。
type TokenManager struct {
	cfg    Config
	client *http.Client
	now    func() time.Time

	mu          sync.Mutex
	cachedToken string
	expire      time.Time
	// failUntil / failErr 负缓存：gettoken 失败后在短时间内直接返回同一错误，
	// 避免高频通知时反复打 gettoken 触发平台限流（45009）。
	failUntil time.Time
	failErr   error
}

// NewTokenManager 创建一个令牌管理器。
func NewTokenManager(cfg Config, client *http.Client) *TokenManager {
	if client == nil {
		client = defaultHTTPClient(cfg)
	}
	return &TokenManager{
		cfg:    cfg.Normalized(),
		client: client,
		now:    time.Now,
	}
}

// Token 返回缓存的令牌，未过期时直接复用。
func (m *TokenManager) Token(ctx context.Context) (string, error) {
	return m.token(ctx, false)
}

// ForceRefresh 强制刷新令牌（在收到令牌过期错误后调用）。
func (m *TokenManager) ForceRefresh(ctx context.Context) (string, error) {
	return m.token(ctx, true)
}

func (m *TokenManager) token(ctx context.Context, force bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.failErr != nil && m.now().Before(m.failUntil) {
		return "", m.failErr
	}
	if !force && m.cachedToken != "" && m.now().Add(m.cfg.TokenRefreshSkew()).Before(m.expire) {
		return m.cachedToken, nil
	}
	token, expire, err := m.fetch(ctx)
	if err != nil {
		// 仅缓存非取消类错误：调用方 ctx 取消/超时不应阻塞后续正常请求。
		if ctx.Err() == nil {
			m.failErr = err
			m.failUntil = m.now().Add(negativeCacheTTL)
		}
		return "", err
	}
	m.cachedToken = token
	m.expire = expire
	m.failErr = nil
	m.failUntil = time.Time{}
	return token, nil
}

// fetch 调用企业微信 gettoken 接口换取 access_token。
// 参照 MoviePilot v3：GET /cgi-bin/gettoken?corpid=&corpsecret=。
func (m *TokenManager) fetch(ctx context.Context) (string, time.Time, error) {
	if m.cfg.CorpID == "" || m.cfg.AppSecret == "" {
		return "", time.Time{}, fmt.Errorf("企业微信 corpid 或 corpsecret 未配置")
	}
	// corpsecret 使用应用 secret（自建应用模式）。
	query := url.Values{}
	query.Set("corpid", m.cfg.CorpID)
	query.Set("corpsecret", m.cfg.AppSecret)
	endpoint := m.cfg.APIBase + "/cgi-bin/gettoken?" + query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", time.Time{}, err
	}

	resp, err := m.client.Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("获取企业微信 access_token 失败: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", time.Time{}, fmt.Errorf("获取企业微信 access_token 失败: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var payload struct {
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(respBody, &payload); err != nil {
		return "", time.Time{}, fmt.Errorf("解析企业微信 access_token 响应失败: %w", err)
	}
	if payload.ErrCode != 0 {
		return "", time.Time{}, fmt.Errorf("获取企业微信 access_token 失败: errcode=%d errmsg=%s", payload.ErrCode, payload.ErrMsg)
	}
	token := strings.TrimSpace(payload.AccessToken)
	if token == "" {
		return "", time.Time{}, fmt.Errorf("企业微信 access_token 响应缺少 access_token")
	}
	expiresIn := payload.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 7200
	}
	return token, m.now().Add(time.Duration(expiresIn) * time.Second), nil
}
