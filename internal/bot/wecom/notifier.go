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
			Name:     item.Name,
			ImageRef: oneLine(item.Image),
		})
	}
	// 附加镜像更新摘要：仅在启用时执行，且最多为前若干个镜像抓取，
	// 失败静默降级为空摘要，不影响通知送达。
	if wcCfg.ReleaseSummary {
		attachReleaseSummaries(ctx, n.svcCtx, items, wcCfg)
	}
	sendNotificationToTargets(ctx, wcCfg, targets, renderUpdateNotification(evt.Instance, items))
}

// attachReleaseSummaries 为待通知镜像补充更新摘要。
// 摘要来自镜像标签指向的 GitHub Release，其次 Docker Hub 标签接口。
func attachReleaseSummaries(ctx context.Context, svcCtx *svc.ServiceContext, items []NotifyUpdateItem, cfg Config) {
	if !cfg.ReleaseSummary || len(items) == 0 {
		return
	}
	refs := make([]string, 0, len(items))
	for i := range items {
		ref := strings.TrimSpace(items[i].ImageRef)
		if ref == "" {
			ref = strings.TrimSpace(items[i].CreateRef)
		}
		items[i].ImageRef = ref
		refs = append(refs, ref)
	}
	summaries := fetchReleaseSummaries(ctx, svcCtx, refs)
	for i := range items {
		if summary, ok := summaries[strings.TrimSpace(items[i].ImageRef)]; ok {
			items[i].Summary = summary
		}
	}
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
