package wecom

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zeromicro/go-zero/core/logx"
)

const (
	// maxRetries 可重试错误的最大重试次数（不含首次发送）。
	maxRetries = 2
	// retryBaseDelay 首次重试的等待时长，之后按 2 倍递增。
	retryBaseDelay = 500 * time.Millisecond
)

// Message 一条企业微信通知消息。企业微信自建应用支持 text / news 两种类型，
// 本实现以 text 为主（最稳定），并同步产出纯文本内容。
type Message struct {
	// Text 消息正文（企业微信 text 消息，≤2048 字节 UTF-8）。
	Text string
}

// Sender 企业微信自建应用消息发送器。
// 负责获取 access_token（缓存 + 过期刷新）并调用 message/send 发送。
type Sender struct {
	cfg    Config
	client *http.Client
	tokens tokenProvider
}

// NewSender 创建一个企业微信发送器。
func NewSender(cfg Config, client *http.Client, tokens tokenProvider) *Sender {
	normalized := cfg.Normalized()
	if client == nil {
		client = defaultHTTPClient(normalized)
	}
	if tokens == nil {
		tokens = NewTokenManager(normalized, client)
	}
	return &Sender{cfg: normalized, client: client, tokens: tokens}
}

// Send 向指定接收者（touser）发送一条纯文本通知。
// touser 支持 "@all"（全部成员）或具体的 userid（多个用 "|" 分隔）。
func (s *Sender) Send(ctx context.Context, toUser string, msg Message) error {
	toUser = strings.TrimSpace(toUser)
	if toUser == "" {
		return fmt.Errorf("企业微信 touser 不能为空")
	}
	return s.send(ctx, toUser, msg)
}

func (s *Sender) send(ctx context.Context, toUser string, msg Message) error {
	if err := s.sendOnceWithToken(ctx, toUser, msg, false); err == nil {
		return nil
	} else if !isTokenExpiredErr(err) {
		return err
	}

	// access_token 过期（40014 / 42001 / 41001），强制刷新后重试一次。
	if err := s.sendOnceWithToken(ctx, toUser, msg, true); err == nil {
		return nil
	} else if !isTokenExpiredErr(err) {
		return err
	} else {
		return err
	}
}

func (s *Sender) sendOnceWithToken(ctx context.Context, toUser string, msg Message, refresh bool) error {
	token, err := s.accessToken(ctx, refresh)
	if err != nil {
		return err
	}
	// 企业微信 text 消息正文必须 ≤2048 字节（UTF-8），超长需分块发送。
	// 参照 MoviePilot v3 的 __split_content。
	for _, chunk := range splitContent(msg.Text, 2048) {
		if err := s.sendTextChunkWithRetry(ctx, token, toUser, chunk); err != nil {
			return err
		}
	}
	return nil
}

// sendTextChunkWithRetry 发送单个分块，并对平台级可重试错误做指数退避重试。
// 企业微信 -1（系统繁忙）、45009（接口调用超频）、45011（接口并发调用超频）
// 属于瞬时错误，退避后重试可恢复；其余错误立即返回，避免掩盖真实问题。
func (s *Sender) sendTextChunkWithRetry(ctx context.Context, token, toUser, text string) error {
	delay := retryBaseDelay
	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		err := s.sendTextChunk(ctx, token, toUser, text)
		if err == nil {
			return nil
		}
		lastErr = err
		if !isRetryableErr(err) {
			return err
		}
		if attempt == maxRetries {
			break
		}
		if err := sleepWithContext(ctx, delay); err != nil {
			return lastErr
		}
		delay *= 2
	}
	return lastErr
}

// sleepWithContext 等待指定时长，若 ctx 被取消则提前返回。
func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *Sender) sendTextChunk(ctx context.Context, token, toUser, text string) error {
	payload := map[string]interface{}{
		"touser":  toUser,
		"msgtype": "text",
		"agentid": s.cfg.AgentID,
		"text":    map[string]interface{}{"content": text},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint := s.cfg.APIBase + "/cgi-bin/message/send?access_token=" + url.QueryEscape(token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("发送企业微信消息失败: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &wecomAPIError{status: resp.StatusCode, body: strings.TrimSpace(string(respBody))}
	}
	var payloadResp struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(respBody, &payloadResp); err != nil {
		return fmt.Errorf("解析企业微信 message/send 响应失败: %w", err)
	}
	if payloadResp.ErrCode != 0 {
		return &wecomAPIError{errcode: payloadResp.ErrCode, body: payloadResp.ErrMsg}
	}
	return nil
}

func (s *Sender) accessToken(ctx context.Context, refresh bool) (string, error) {
	if refresh {
		return s.tokens.ForceRefresh(ctx)
	}
	return s.tokens.Token(ctx)
}

// wecomAPIError 企业微信 API 错误，携带 errcode 供语义化判断。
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

// isTokenExpiredErr 判断是否为 access_token 失效错误。
// 企业微信常见：40014（token 无效）、42001（token 过期）、41001（缺少 token）。
// 这些错误可通过重新获取 access_token 后重试恢复。
func isTokenExpiredErr(err error) bool {
	apiErr, ok := err.(*wecomAPIError)
	if !ok {
		return false
	}
	switch apiErr.errcode {
	case 40014, 42001, 41001:
		return true
	}
	return false
}

// isRetryableErr 判断是否为平台级瞬时错误，可退避重试。
// -1：系统繁忙；45009：接口调用超频；45011：接口并发调用超频。
func isRetryableErr(err error) bool {
	apiErr, ok := err.(*wecomAPIError)
	if !ok {
		return false
	}
	switch apiErr.errcode {
	case -1, 45009, 45011:
		return true
	}
	return false
}

// splitContent 按 UTF-8 字节上限切分文本，避免企业微信 2048 字节限制。
// 参照 MoviePilot v3 __split_content：按字节截断，不破坏 UTF-8 字符。
func splitContent(content string, maxBytes int) []string {
	if maxBytes <= 0 || len([]byte(content)) <= maxBytes {
		return []string{content}
	}
	var chunks []string
	runes := []rune(content)
	var builder strings.Builder
	for _, r := range runes {
		if builder.Len()+len(string(r)) > maxBytes {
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

// logWecomError 记录企业微信发送错误（供通知渲染层使用）。
func logWecomError(format string, args ...interface{}) {
	logx.Errorf(format, args...)
}
