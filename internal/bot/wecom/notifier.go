package wecom

import (
	"context"
	"strings"

	"github.com/onlyLTY/dockerCopilot/internal/domain/botnotify"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
)

// wecomNotifier 把 automation 的渠道无关事件渲染为企业微信渠道消息。
// 企业微信是纯出站通知渠道（无入站命令/按钮），因此只实现 NotifyUpdates
// 和 NotifyAutomation 两个出站通知方法。
type wecomNotifier struct {
	svcCtx *svc.ServiceContext
}

func registerNotifier(svcCtx *svc.ServiceContext) {
	botnotify.Register("wecom", &wecomNotifier{svcCtx: svcCtx})
}

func unregisterNotifier() {
	botnotify.Unregister("wecom")
}

func (n *wecomNotifier) enabled() (svc.BackupRuntimeConfig, Config, bool) {
	cfg, err := svc.LoadRuntimeConfigForRead()
	if err != nil {
		return svc.BackupRuntimeConfig{}, Config{}, false
	}
	wcCfg := ConfigFromRuntime(cfg)
	if !wcCfg.Enabled {
		return cfg, wcCfg, false
	}
	return cfg, wcCfg, true
}

func (n *wecomNotifier) NotifyUpdates(ctx context.Context, evt botnotify.UpdatesEvent) {
	cfg, wcCfg, ok := n.enabled()
	if !ok || len(evt.Items) == 0 {
		return
	}
	targets := notificationTargets(cfg)
	if len(targets) == 0 {
		return
	}
	items := make([]NotifyUpdateItem, 0, len(evt.Items))
	for _, item := range evt.Items {
		items = append(items, NotifyUpdateItem{
			Name:      item.Name,
			ImageRef:  oneLine(item.Image),
		})
	}
	sendNotificationToTargets(ctx, wcCfg, targets, renderUpdateNotification(evt.Instance, items))
}

func (n *wecomNotifier) NotifyAutomation(ctx context.Context, evt botnotify.AutomationEvent) {
	cfg, wcCfg, ok := n.enabled()
	if !ok {
		return
	}
	targets := notificationTargets(cfg)
	if len(targets) == 0 {
		return
	}
	sendNotificationToTargets(ctx, wcCfg, targets, renderAutomationNotification(evt))
}

func oneLine(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}
