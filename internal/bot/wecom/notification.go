package wecom

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/onlyLTY/dockerCopilot/internal/domain/botnotify"
	"github.com/onlyLTY/dockerCopilot/internal/domain/inventory"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/zeromicro/go-zero/core/logx"
)

// NotifyUpdateItem 可更新容器的精简描述。
type NotifyUpdateItem struct {
	Name      string
	ImageRef  string
	CreateRef string
	// Summary 镜像更新摘要（可为空；仅在启用 release_summary 时填充）。
	Summary ReleaseSummary
}

// wecomTarget 企业微信通知接收者。
type wecomTarget struct {
	ToUser string
}

// SendStartupNotification 发送企业微信启动通知（进程首次启动时一次）。
func SendStartupNotification(ctx context.Context, cfg svc.BackupRuntimeConfig, proxySummary string, instances []string) {
	wcCfg := ConfigFromRuntime(cfg)
	targets := notificationTargets(cfg)
	if !wcCfg.Enabled || len(targets) == 0 {
		return
	}
	plain := renderStartupNotificationText(proxySummary, instances)
	sendNotificationToTargets(ctx, wcCfg, targets, Message{Text: plain})
}

func renderStartupNotificationText(proxySummary string, instances []string) string {
	var b strings.Builder
	b.WriteString("Docker Copilot 企业微信通知已启用\n\n")
	b.WriteString(fmt.Sprintf("实例数量: %d 个\n", len(instances)))
	if len(instances) > 0 {
		b.WriteString("\n可用实例:\n")
		for i, name := range instances {
			b.WriteString(fmt.Sprintf("%d. %s\n", i+1, name))
		}
	}
	if strings.TrimSpace(proxySummary) != "" {
		b.WriteString("\n代理: " + proxySummary + "\n")
	}
	return strings.TrimSpace(b.String())
}

// renderUpdateNotification 生成企业微信更新通知。
func renderUpdateNotification(instanceName string, items []NotifyUpdateItem) Message {
	instanceName = notificationInstanceName(instanceName)
	return Message{Text: renderUpdateNotificationText(instanceName, items)}
}

func renderUpdateNotificationText(instanceName string, items []NotifyUpdateItem) string {
	instanceName = notificationInstanceName(instanceName)
	var b strings.Builder
	limit := len(items)
	if limit > 8 {
		limit = 8
	}
	b.WriteString(fmt.Sprintf("检测到可更新容器：%d 个\n实例: %s\n\n", len(items), instanceName))
	for i := 0; i < limit; i++ {
		item := items[i]
		b.WriteString(fmt.Sprintf("%d. %s\n", i+1, item.Name))
		if ref := strings.TrimSpace(firstNonEmpty(item.ImageRef, item.CreateRef)); ref != "" {
			b.WriteString("   " + shortenText(ref, 52) + "\n")
		}
		if line := ReleaseSummaryLine(item.Summary); line != "" {
			b.WriteString("   摘要: " + line + "\n")
		}
	}
	if len(items) > limit {
		b.WriteString(fmt.Sprintf("\n还有 %d 个未显示。\n", len(items)-limit))
	}
	return strings.TrimSpace(b.String())
}

// renderAutomationNotification 生成企业微信自动化任务结果通知。
func renderAutomationNotification(evt botnotify.AutomationEvent) Message {
	title := "自动清理镜像"
	if evt.Kind == botnotify.KindUpdateContainers {
		title = "自动更新容器"
	}
	if evt.Kind == botnotify.KindSelfUpdate {
		title = "DockerCopilot 自更新"
	}
	var b strings.Builder
	b.WriteString(title + "\n\n")
	if evt.Err != "" {
		b.WriteString("任务失败: " + shortenText(evt.Err, 160))
	} else {
		b.WriteString(fmt.Sprintf("成功 %d，失败 %d", evt.OK, evt.Failed))
		details := automationDetailLines(evt)
		limit := len(details)
		if limit > 8 {
			limit = 8
		}
		for i := 0; i < limit; i++ {
			b.WriteString("\n" + shortenText(details[i], 60))
		}
		if len(details) > limit {
			b.WriteString(fmt.Sprintf("\n… 还有 %d 条", len(details)-limit))
		}
	}
	return Message{Text: strings.TrimSpace(b.String())}
}

func automationDetailLines(evt botnotify.AutomationEvent) []string {
	details := make([]string, 0, len(evt.Items)+1)
	for _, item := range evt.Items {
		switch {
		case evt.Kind == botnotify.KindSelfUpdate:
			details = append(details, "已更新到镜像 "+item.Image)
		case item.Err != "":
			details = append(details, fmt.Sprintf("❌ %s: %s", item.Name, item.Err))
		case evt.Kind == botnotify.KindUpdateContainers:
			details = append(details, fmt.Sprintf("✅ %s → %s", item.Name, item.Image))
		default:
			details = append(details, fmt.Sprintf("✅ %s (%s)", item.Name, inventory.SizeFormat(item.Size)))
		}
	}
	if evt.SkippedSelf {
		details = append(details, "ℹ️ DockerCopilot 自身有更新，需手动更新程序")
	}
	return details
}

func notificationInstanceName(instanceName string) string {
	return firstNonEmpty(strings.TrimSpace(instanceName), "local")
}

func sendNotificationToTargets(ctx context.Context, cfg Config, targets []wecomTarget, msg Message) {
	sender := sharedSender(cfg)
	for _, target := range targets {
		if err := sender.Send(ctx, target.ToUser, msg); err != nil {
			logx.Errorf("发送企业微信通知失败: %v", err)
		}
	}
}

// 共享发送器缓存：同一套企业微信配置复用同一个 Sender，
// 从而复用其内部的 access_token 缓存，避免每次通知都重新调用 gettoken
// （企业微信 gettoken 有频率限制，超限会返回 45009）。
var (
	sharedSenderMu     sync.Mutex
	sharedSenderCached *Sender
	sharedSenderKey    string
)

// senderCacheKey 返回影响 Sender 行为的配置指纹；任一项变化都会重建发送器。
func senderCacheKey(cfg Config) string {
	c := cfg.Normalized()
	return strings.Join([]string{c.CorpID, c.AgentID, c.AppSecret, c.APIBase, c.ProxyURL}, "\x00")
}

func sharedSender(cfg Config) *Sender {
	key := senderCacheKey(cfg)
	sharedSenderMu.Lock()
	defer sharedSenderMu.Unlock()
	if sharedSenderCached != nil && sharedSenderKey == key {
		return sharedSenderCached
	}
	sharedSenderCached = NewSender(cfg, nil, nil)
	sharedSenderKey = key
	return sharedSenderCached
}

// notificationTargets 从运行时配置读取企业微信通知接收者。
// 优先使用 notify_targets（显式接收者），否则回退到 to_user。
func notificationTargets(cfg svc.BackupRuntimeConfig) []wecomTarget {
	wc := cfg.WeCom
	seen := map[string]struct{}{}
	targets := make([]wecomTarget, 0)
	add := func(toUser string) {
		toUser = strings.TrimSpace(toUser)
		if toUser == "" {
			return
		}
		if _, ok := seen[toUser]; ok {
			return
		}
		seen[toUser] = struct{}{}
		targets = append(targets, wecomTarget{ToUser: toUser})
	}
	for _, raw := range svc.StringList(wc["notify_targets"]) {
		add(raw)
	}
	if len(targets) > 0 {
		return targets
	}
	for _, raw := range svc.StringList(wc["to_user"]) {
		add(raw)
	}
	return targets
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func shortenText(value string, max int) string {
	runes := []rune(strings.TrimSpace(value))
	if max <= 0 || len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max-1]) + "…"
}
