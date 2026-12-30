package utiles

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// withWecomTestServer 启动一个假的企业微信接口，测试结束后恢复基址。
func withWecomTestServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	old := wecomAPIBase
	wecomAPIBase = srv.URL
	clearWecomToken()
	t.Cleanup(func() {
		wecomAPIBase = old
		clearWecomToken()
		srv.Close()
	})
}

func TestSplitWecomTextKeepsUTF8(t *testing.T) {
	text := strings.Repeat("中文", 400) // 2400 字节
	chunks := splitWecomText(text, wecomTextMaxBytes)
	if len(chunks) < 2 {
		t.Fatalf("超长文本应被切分，实际 %d 块", len(chunks))
	}
	var joined strings.Builder
	for _, c := range chunks {
		if len(c) > wecomTextMaxBytes {
			t.Fatalf("分块超过上限: %d 字节", len(c))
		}
		joined.WriteString(c)
	}
	if joined.String() != text {
		t.Fatal("切分后拼接应与原文一致")
	}
}

func TestGetWecomTokenCaches(t *testing.T) {
	var tokenCalls int32
	withWecomTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/gettoken") {
			atomic.AddInt32(&tokenCalls, 1)
			w.Write([]byte(`{"errcode":0,"access_token":"tok-1","expires_in":7200}`))
			return
		}
		w.Write([]byte(`{"errcode":0}`))
	})

	c := NotifyConf{CorpID: "cid", Secret: "sec", AgentID: "100"}
	for i := 0; i < 3; i++ {
		if _, err := getWecomToken(c); err != nil {
			t.Fatalf("第 %d 次取 token 失败: %v", i, err)
		}
	}
	if got := atomic.LoadInt32(&tokenCalls); got != 1 {
		t.Fatalf("access_token 应被缓存复用，实际调用 %d 次", got)
	}
}

func TestSendWecomAppRefreshesExpiredToken(t *testing.T) {
	var tokenCalls int32
	var sendCalls int32
	withWecomTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/gettoken"):
			n := atomic.AddInt32(&tokenCalls, 1)
			if n == 1 {
				w.Write([]byte(`{"errcode":0,"access_token":"tok-old","expires_in":7200}`))
			} else {
				w.Write([]byte(`{"errcode":0,"access_token":"tok-new","expires_in":7200}`))
			}
		case strings.HasSuffix(r.URL.Path, "/message/send"):
			atomic.AddInt32(&sendCalls, 1)
			if r.URL.Query().Get("access_token") == "tok-old" {
				w.Write([]byte(`{"errcode":42001,"errmsg":"access_token expired"}`))
				return
			}
			w.Write([]byte(`{"errcode":0}`))
		default:
			w.WriteHeader(404)
		}
	})

	c := NotifyConf{CorpID: "cid", Secret: "sec", AgentID: "100"}
	if err := sendWecomApp(c, NotifyPayload{Container: "app", Image: "img", Result: "success"}); err != nil {
		t.Fatalf("token 失效后应刷新重发成功: %v", err)
	}
	if got := atomic.LoadInt32(&tokenCalls); got < 2 {
		t.Fatalf("应重新获取 token，实际 gettoken 调用 %d 次", got)
	}
	if got := atomic.LoadInt32(&sendCalls); got != 2 {
		t.Fatalf("应重发一次，实际 message/send 调用 %d 次", got)
	}
}

func TestSendWecomAppRetriesTransientError(t *testing.T) {
	var sendCalls int32
	withWecomTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/gettoken") {
			w.Write([]byte(`{"errcode":0,"access_token":"tok","expires_in":7200}`))
			return
		}
		n := atomic.AddInt32(&sendCalls, 1)
		if n == 1 {
			w.Write([]byte(`{"errcode":45009,"errmsg":"api freq out of limit"}`))
			return
		}
		w.Write([]byte(`{"errcode":0}`))
	})

	c := NotifyConf{CorpID: "cid", Secret: "sec", AgentID: "100"}
	if err := sendWecomApp(c, NotifyPayload{Result: "success"}); err != nil {
		t.Fatalf("限流后应重试成功: %v", err)
	}
	if got := atomic.LoadInt32(&sendCalls); got != 2 {
		t.Fatalf("应重试一次，实际调用 %d 次", got)
	}
}

func TestSendWecomAppRequiresCredentials(t *testing.T) {
	if err := sendWecomApp(NotifyConf{}, NotifyPayload{}); err == nil {
		t.Fatal("缺少凭证时应报错")
	}
}
