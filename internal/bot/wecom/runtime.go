package wecom

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/onlyLTY/dockerCopilot/internal/domain/botreload"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/zeromicro/go-zero/core/logx"
)

// defaultManager 全局企业微信运行时管理器。
var defaultManager = &runtimeManager{}

type runtimeManager struct {
	mu          sync.Mutex
	initialized bool
	cancel      context.CancelFunc
}

// Start 启动企业微信通知运行时并注册 botreload 钩子。
func Start(ctx context.Context, svcCtx *svc.ServiceContext) error {
	botreload.RegisterWeComReloader(func(ctx context.Context) error {
		return defaultManager.Reload(ctx, svcCtx)
	})
	return defaultManager.Start(ctx, svcCtx)
}

// Reload 按最新配置重载企业微信通知运行时。
func Reload(ctx context.Context, svcCtx *svc.ServiceContext) error {
	return defaultManager.Reload(ctx, svcCtx)
}

func (m *runtimeManager) Start(ctx context.Context, svcCtx *svc.ServiceContext) error {
	m.mu.Lock()
	m.initialized = true
	m.mu.Unlock()
	return m.reload(ctx, svcCtx, true)
}

func (m *runtimeManager) Reload(ctx context.Context, svcCtx *svc.ServiceContext) error {
	return m.reload(ctx, svcCtx, false)
}

func (m *runtimeManager) reload(ctx context.Context, svcCtx *svc.ServiceContext, allowInitialize bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.initialized && !allowInitialize {
		return nil
	}
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
		unregisterNotifier()
		logx.Infof("企业微信通知运行时已停止，准备按最新配置重载")
	}

	cfg, err := svc.LoadRuntimeConfigForRead()
	if err != nil {
		return err
	}
	wcCfg := ConfigFromRuntime(cfg)
	if !wcCfg.Enabled {
		unregisterNotifier()
		logx.Infof("企业微信通知未启用，跳过启动")
		return nil
	}
	if wcCfg.CorpID == "" || wcCfg.AgentID == "" || wcCfg.AppSecret == "" {
		return fmt.Errorf("企业微信已启用但 corp_id、agent_id 或 app_secret 未配置")
	}
	runCtx, cancel := context.WithCancel(ctx)
	// 企业微信只作为出站通知渠道注册，不处理入站命令。
	registerNotifier(svcCtx)
	// 启动通知默认关闭，避免每次重启都推送打扰；需要时在配置里显式开启。
	if allowInitialize && wcCfg.StartupNotify {
		// 异步发送，避免网络耗时阻塞配置重载（重载持锁）。
		go func(cfg svc.BackupRuntimeConfig) {
			sendCtx, sendCancel := context.WithTimeout(runCtx, 30*time.Second)
			defer sendCancel()
			SendStartupNotification(sendCtx, cfg, "none", startupInstanceNames(cfg))
		}(cfg)
	}
	m.cancel = cancel
	logx.Infof("企业微信通知配置已加载: corp_id=%s agent_id=%s", maskCorpID(wcCfg.CorpID), wcCfg.AgentID)
	return nil
}

// maskCorpID 脱敏企业 ID，日志中不完整暴露。
func maskCorpID(corpID string) string {
	if len(corpID) <= 6 {
		return "******"
	}
	return corpID[:3] + "****" + corpID[len(corpID)-3:]
}

func startupInstanceNames(cfg svc.BackupRuntimeConfig) []string {
	names := make([]string, 0)
	for _, raw := range interfaceList(cfg.Dockercopilot["instances"]) {
		item, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		name := strings.TrimSpace(svc.AsString(item["name"], ""))
		if name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return []string{"local"}
	}
	return names
}

func interfaceList(value interface{}) []interface{} {
	switch v := value.(type) {
	case []interface{}:
		return v
	case []map[string]interface{}:
		items := make([]interface{}, 0, len(v))
		for _, item := range v {
			items = append(items, item)
		}
		return items
	default:
		return nil
	}
}
