package wecom

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestSenderRetriesOnRetryableError 验证遇到 45009（超频）等可重试错误时会退避重试。
func TestSenderRetriesOnRetryableError(t *testing.T) {
	var sendCalls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/cgi-bin/gettoken":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"errcode":0,"access_token":"tok-1","expires_in":7200}`))
		case r.URL.Path == "/cgi-bin/message/send":
			if atomic.AddInt32(&sendCalls, 1) == 1 {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"errcode":45009,"errmsg":"api freq out of limit"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := Config{Enabled: true, CorpID: "corp-a", AgentID: "1000002", AppSecret: "test-secret-a", APIBase: server.URL}
	sender := NewSender(cfg, nil, nil)
	if err := sender.Send(context.Background(), "@all", Message{Text: "hello"}); err != nil {
		t.Fatalf("应重试后成功，got %v", err)
	}
	if got := atomic.LoadInt32(&sendCalls); got != 2 {
		t.Fatalf("应发送 2 次（首次 45009 + 重试成功），got %d", got)
	}
}

// TestSenderDoesNotRetryNonRetryableError 验证不可重试错误不会重试。
func TestSenderDoesNotRetryNonRetryableError(t *testing.T) {
	var sendCalls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			_, _ = w.Write([]byte(`{"errcode":0,"access_token":"tok-1","expires_in":7200}`))
		case "/cgi-bin/message/send":
			atomic.AddInt32(&sendCalls, 1)
			_, _ = w.Write([]byte(`{"errcode":40003,"errmsg":"invalid userid"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := Config{Enabled: true, CorpID: "corp-a", AgentID: "1000002", AppSecret: "test-secret-a", APIBase: server.URL}
	sender := NewSender(cfg, nil, nil)
	if err := sender.Send(context.Background(), "@all", Message{Text: "hello"}); err == nil {
		t.Fatalf("40003 应立即返回错误")
	}
	if got := atomic.LoadInt32(&sendCalls); got != 1 {
		t.Fatalf("不可重试错误不应重试，got %d 次", got)
	}
}

// TestTokenManagerNegativeCache 验证 gettoken 失败后短时间内不再重复请求。
func TestTokenManagerNegativeCache(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = w.Write([]byte(`{"errcode":40013,"errmsg":"invalid corpid"}`))
	}))
	defer server.Close()

	cfg := Config{Enabled: true, CorpID: "corp-a", AgentID: "1000002", AppSecret: "test-secret-a", APIBase: server.URL}
	manager := NewTokenManager(cfg, nil)
	now := time.Now()
	manager.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		if _, err := manager.Token(context.Background()); err == nil {
			t.Fatalf("应返回 gettoken 失败错误")
		}
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("负缓存生效期间应只请求一次，got %d 次", got)
	}

	// 负缓存过期后应再次尝试。
	now = now.Add(negativeCacheTTL + time.Second)
	if _, err := manager.Token(context.Background()); err == nil {
		t.Fatalf("应返回 gettoken 失败错误")
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("负缓存过期后应重新请求，got %d 次", got)
	}
}
