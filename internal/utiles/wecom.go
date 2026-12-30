package utiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// 企业微信自建应用消息发送（参照 MoviePilot v3：CorpID + Secret + AgentID）。
//
// 相对早期实现补齐的点：
//   - access_token 按 expires_in 缓存并在过期前提前刷新（原来固定缓存 1 小时）
//   - gettoken 失败做短负缓存，避免高频通知反复打接口触发 45009 限流
//   - token 失效（40014 / 42001 / 41001）自动刷新后重发一次
//   - 平台级瞬时错误（-1 / 45009 / 45011）指数退避重试
//   - 正文按 UTF-8 字节 2048 切分，超长消息不再整条失败
//   - HTTP 客户端按代理配置缓存，复用连接池

const (
	// wecomMaxRetries 可重试错误的最大重试次数（不含首次发送）。
	wecomMaxRetries = 2
	// wecomRetryBaseDelay 首次重试的等待时长，之后按 2 倍递增。
	wecomRetryBaseDelay = 500 * time.Millisecond
	// wecomTokenRefreshSkew 提前刷新 access_token 的时间窗口，避免临期失效。
	wecomTokenRefreshSkew = 2 * time.Minute
	// wecomTokenNegativeTTL gettoken 失败后的负缓存时长。
	wecomTokenNegativeTTL = 30 * time.Second
	// wecomTextMaxBytes 企业微信 text 消息正文上限（UTF-8 字节）。
	wecomTextMaxBytes = 2048
	// wecomDefaultExpiresIn 接口未返回 expires_in 时的兜底有效期。
	wecomDefaultExpiresIn = 7200
	// wecomMaxResponseBytes 读取响应体的上限，防止异常响应占满内存。
	wecomMaxResponseBytes = 1 << 20
)

// wecomAPIBase 企业微信 API 基址（测试可替换）。
var wecomAPIBase = "https://qyapi.weixin.qq.com"

// wecomAPIError 企业微信接口错误，携带 errcode 供语义化判断。
type wecomAPIError struct {
	status  int
	errcode int
	body    string
}

func (e *wecomAPIError) Error() string {
	if e.errcode != 0 {
		return fmt.Sprintf("企业微信 API 错误: errcode=%d errmsg=%s", e.errcode, e.body)
	}
	return fmt.Sprintf("企业微信 API 请求失败: status=%d body=%s", e.status, e.body)
}

// wecomTokenState 缓存一条 access_token 及其失败状态。
type wecomTokenState struct {
	token     string
	expiry    time.Time
	failUntil time.Time
	failErr   error
}

var (
	wecomTokenMu    sync.Mutex
	wecomTokenCache = map[string]wecomTokenState{}

	wecomClientMu     sync.Mutex
	wecomClientCached *http.Client
	wecomClientKey    string
)

// wecomTokenKey 缓存键：换凭证或换代理后不会继续用旧 token。
func wecomTokenKey(c NotifyConf) string {
	return strings.TrimSpace(c.CorpID) + "\x00" +
		strings.TrimSpace(c.Secret) + "\x00" +
		strings.TrimSpace(c.WecomProxy)
}

// clearWecomToken 清空全部 token 缓存（测试路径用表单当前值，需强制重新取 token）。
func clearWecomToken() {
	wecomTokenMu.Lock()
	wecomTokenCache = map[string]wecomTokenState{}
	wecomTokenMu.Unlock()
}

// clearWecomTokenKey 只清掉指定配置的 token 缓存。
func clearWecomTokenKey(key string) {
	wecomTokenMu.Lock()
	delete(wecomTokenCache, key)
	wecomTokenMu.Unlock()
}

// getWecomToken 取一个可用的 access_token：命中缓存直接返回，
// 否则调用 gettoken 接口。网络请求在锁外进行。
func getWecomToken(c NotifyConf) (string, error) {
	key := wecomTokenKey(c)
	now := time.Now()

	wecomTokenMu.Lock()
	st, ok := wecomTokenCache[key]
	wecomTokenMu.Unlock()
	if ok {
		if st.failErr != nil && now.Before(st.failUntil) {
			return "", st.failErr
		}
		if st.token != "" && now.Add(wecomTokenRefreshSkew).Before(st.expiry) {
			return st.token, nil
		}
	}

	token, expiry, err := fetchWecomToken(c)
	if err != nil {
		wecomTokenMu.Lock()
		wecomTokenCache[key] = wecomTokenState{
			failUntil: time.Now().Add(wecomTokenNegativeTTL),
			failErr:   err,
		}
		wecomTokenMu.Unlock()
		return "", err
	}

	wecomTokenMu.Lock()
	wecomTokenCache[key] = wecomTokenState{token: token, expiry: expiry}
	wecomTokenMu.Unlock()
	return token, nil
}

// fetchWecomToken 调用企业微信 gettoken 接口换取 access_token。
func fetchWecomToken(c NotifyConf) (string, time.Time, error) {
	corpID := strings.TrimSpace(c.CorpID)
	secret := strings.TrimSpace(c.Secret)
	if corpID == "" || secret == "" {
		return "", time.Time{}, fmt.Errorf("企业微信 corpid 或 corpsecret 未配置")
	}

	query := url.Values{}
	query.Set("corpid", corpID)
	query.Set("corpsecret", secret)
	endpoint := wecomAPIBase + "/cgi-bin/gettoken?" + query.Encode()

	raw, err := wecomRequest(c, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", time.Time{}, err
	}

	var payload struct {
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", time.Time{}, fmt.Errorf("解析企业微信 access_token 响应失败: %w", err)
	}
	if payload.ErrCode != 0 {
		return "", time.Time{}, &wecomAPIError{errcode: payload.ErrCode, body: payload.ErrMsg}
	}
	token := strings.TrimSpace(payload.AccessToken)
	if token == "" {
		return "", time.Time{}, fmt.Errorf("企业微信 access_token 响应缺少 access_token")
	}
	expiresIn := payload.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = wecomDefaultExpiresIn
	}
	return token, time.Now().Add(time.Duration(expiresIn) * time.Second), nil
}

// wecomRequest 发一次企业微信请求并返回响应体（统一超时、限长与错误语义）。
func wecomRequest(c NotifyConf, method, endpoint string, body []byte) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := wecomHTTPClient(c).Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求企业微信接口失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, wecomMaxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("读取企业微信响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &wecomAPIError{status: resp.StatusCode, body: strings.TrimSpace(string(raw))}
	}
	return raw, nil
}

// sendWecomApp 发送企业微信应用消息（touser 默认 @all）。
func sendWecomApp(c NotifyConf, p NotifyPayload) error {
	if err := validateWecomApp(c); err != nil {
		return err
	}
	toUser := strings.TrimSpace(c.ToUser)
	if toUser == "" {
		toUser = "@all"
	}
	for _, chunk := range splitWecomText(notifyText(p), wecomTextMaxBytes) {
		if err := sendWecomChunkWithRetry(c, toUser, chunk); err != nil {
			return err
		}
	}
	return nil
}

// validateWecomApp 校验企业微信应用模式必填字段。
func validateWecomApp(c NotifyConf) error {
	if strings.TrimSpace(c.CorpID) == "" ||
		strings.TrimSpace(c.Secret) == "" ||
		strings.TrimSpace(c.AgentID) == "" {
		return fmt.Errorf("企业微信应用模式凭证不完整（Corp ID / Secret / Agent ID 必填）")
	}
	return nil
}

// sendWecomChunkWithRetry 发送单个分块，对平台级瞬时错误做指数退避重试。
func sendWecomChunkWithRetry(c NotifyConf, toUser, text string) error {
	delay := wecomRetryBaseDelay
	var lastErr error
	for attempt := 0; attempt <= wecomMaxRetries; attempt++ {
		err := sendWecomChunkOnce(c, toUser, text)
		if err == nil {
			return nil
		}
		lastErr = err
		if !isWecomRetryable(err) {
			return err
		}
		if attempt == wecomMaxRetries {
			break
		}
		time.Sleep(delay)
		delay *= 2
	}
	return lastErr
}

// sendWecomChunkOnce 取 token 发送一个分块；token 失效时刷新后重发一次。
func sendWecomChunkOnce(c NotifyConf, toUser, text string) error {
	token, err := getWecomToken(c)
	if err != nil {
		return err
	}
	err = sendWecomTextChunk(c, token, toUser, text)
	if err == nil || !isWecomTokenExpired(err) {
		return err
	}
	// access_token 失效（40014 / 42001 / 41001）：清缓存重新取一次再发。
	clearWecomTokenKey(wecomTokenKey(c))
	token, terr := getWecomToken(c)
	if terr != nil {
		return err
	}
	return sendWecomTextChunk(c, token, toUser, text)
}

// sendWecomTextChunk 发送一条 text 消息分块。
func sendWecomTextChunk(c NotifyConf, token, toUser, text string) error {
	payload := map[string]interface{}{
		"touser":  toUser,
		"msgtype": "text",
		"agentid": strings.TrimSpace(c.AgentID),
		"text":    map[string]string{"content": text},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint := wecomAPIBase + "/cgi-bin/message/send?access_token=" + url.QueryEscape(token)
	raw, err := wecomRequest(c, http.MethodPost, endpoint, body)
	if err != nil {
		return err
	}
	var out struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("解析企业微信 message/send 响应失败: %w", err)
	}
	if out.ErrCode != 0 {
		return &wecomAPIError{errcode: out.ErrCode, body: out.ErrMsg}
	}
	return nil
}

// isWecomTokenExpired 判断是否为 access_token 失效错误。
func isWecomTokenExpired(err error) bool {
	var apiErr *wecomAPIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.errcode {
	case 40014, 42001, 41001:
		return true
	}
	return false
}

// isWecomRetryable 判断是否为平台级瞬时错误，可退避重试。
// -1 系统繁忙；45009 接口调用超频；45011 接口并发调用超频。
func isWecomRetryable(err error) bool {
	var apiErr *wecomAPIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.errcode {
	case -1, 45009, 45011:
		return true
	}
	return false
}

// splitWecomText 按 UTF-8 字节上限切分文本，避免超过企业微信 2048 字节限制。
func splitWecomText(content string, maxBytes int) []string {
	if maxBytes <= 0 || len(content) <= maxBytes {
		return []string{content}
	}
	var chunks []string
	var builder strings.Builder
	for _, r := range content {
		width := len(string(r))
		if builder.Len()+width > maxBytes {
			chunks = append(chunks, builder.String())
			builder.Reset()
		}
		builder.WriteRune(r)
	}
	if builder.Len() > 0 {
		chunks = append(chunks, builder.String())
	}
	return chunks
}

// wecomHTTPClient 企业微信专用 HTTP 客户端（按代理配置缓存，复用连接池）。
//
// NAS 上通常设了 HTTP_PROXY/HTTPS_PROXY（走国际代理），但 qyapi.weixin.qq.com 是国内 API，
// 走代理反而慢甚至不通。c.WecomProxy 可单独指定：
//
//	"none"   直连（不走系统代理）
//	""       跟随系统 HTTP_PROXY/HTTPS_PROXY
//	其他     走指定代理（如 socks5://... 或 http://...）
func wecomHTTPClient(c NotifyConf) *http.Client {
	key := strings.TrimSpace(c.WecomProxy)
	wecomClientMu.Lock()
	defer wecomClientMu.Unlock()
	if wecomClientCached != nil && wecomClientKey == key {
		return wecomClientCached
	}
	client := buildWecomHTTPClient(c)
	wecomClientCached = client
	wecomClientKey = key
	return client
}

func buildWecomHTTPClient(c NotifyConf) *http.Client {
	const timeout = 8 * time.Second
	switch proxyURL := strings.TrimSpace(c.WecomProxy); {
	case proxyURL == "":
		return &http.Client{Timeout: timeout}
	case proxyURL == "none":
		return &http.Client{
			Timeout:   timeout,
			Transport: &http.Transport{Proxy: nil},
		}
	default:
		parsed, err := url.Parse(proxyURL)
		if err != nil {
			return &http.Client{Timeout: timeout}
		}
		return &http.Client{
			Timeout:   timeout,
			Transport: &http.Transport{Proxy: http.ProxyURL(parsed)},
		}
	}
}
