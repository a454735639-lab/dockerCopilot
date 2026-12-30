package wecom

import "testing"

// TestSharedSenderReusesForSameConfig 验证同一套配置复用同一个 Sender，
// 从而复用其内部的 access_token 缓存（避免每次通知都重新 gettoken）。
func TestSharedSenderReusesForSameConfig(t *testing.T) {
	cfg := Config{
		Enabled:   true,
		CorpID:    "corp-a",
		AgentID:   "1000002",
		AppSecret: "test-secret-a",
	}
	first := sharedSender(cfg)
	second := sharedSender(cfg)
	if first != second {
		t.Fatalf("同一配置应复用同一个 Sender，got %p != %p", first, second)
	}
	if first.tokens != second.tokens {
		t.Fatalf("复用 Sender 应同时复用其 token 管理器")
	}
}

// TestSharedSenderRebuildsOnConfigChange 验证配置变化时会重建 Sender。
func TestSharedSenderRebuildsOnConfigChange(t *testing.T) {
	cfg := Config{Enabled: true, CorpID: "corp-a", AgentID: "1000002", AppSecret: "test-secret-a"}
	first := sharedSender(cfg)

	changed := cfg
	changed.AppSecret = "test-secret-b"
	second := sharedSender(changed)
	if first == second {
		t.Fatalf("密钥变化后应重建 Sender")
	}

	// 再换回原配置应重建（缓存键不同），但同一配置仍可复用。
	third := sharedSender(cfg)
	if third == first {
		t.Fatalf("配置再次变化后应重建 Sender")
	}
}

// TestSharedSenderIgnoresNonKeyFields 验证不影响发送行为的字段变化不重建 Sender。
func TestSharedSenderIgnoresNonKeyFields(t *testing.T) {
	cfg := Config{Enabled: true, CorpID: "corp-a", AgentID: "1000002", AppSecret: "test-secret-a"}
	first := sharedSender(cfg)

	// StartupNotify / ReleaseSummary 不影响 token 与发送行为，应复用。
	other := cfg
	other.StartupNotify = true
	other.ReleaseSummary = false
	second := sharedSender(other)
	if first != second {
		t.Fatalf("非关键字段变化不应重建 Sender")
	}
}
