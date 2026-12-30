// Package botnotify 提供与具体聊天渠道解耦的通知抽象。
//
// 后端调度器（更新检测、自动清理、自动更新）只产出结构化事件并广播，
// 各 Bot（Telegram / QQ）注册为 Notifier 后按各自渠道特性渲染并发送，
// 从而避免检测与推送逻辑在每个 Bot 里重复实现。
package botnotify

import (
	"context"
	"sync"
	"time"
)

// UpdatableItem 描述一个可更新的容器。
type UpdatableItem struct {
	Name  string
	Image string
	State string
}

// UpdatesEvent 表示某个实例上检测到的可更新容器集合。
// 事件只在“相比上次通知出现新增可更新项”时广播，避免重复刷屏。
type UpdatesEvent struct {
	Instance string
	Items    []UpdatableItem
	At       time.Time
}

// AutomationKind 标识自动化任务类型。
type AutomationKind string

const (
	KindCleanImages      AutomationKind = "clean_images"
	KindUpdateContainers AutomationKind = "update_containers"
	KindSelfUpdate       AutomationKind = "self_update"
)

// AutomationItem 表示一个镜像或容器的处理结果。
type AutomationItem struct {
	Name  string
	Image string
	Size  int64
	Err   string
}

// AutomationEvent 表示一次自动化任务的执行结果。
type AutomationEvent struct {
	Kind        AutomationKind
	OK          int
	Failed      int
	Items       []AutomationItem
	SkippedSelf bool
	Err         string
	At          time.Time
}

// Notifier 由各 Bot 实现并注册。所有方法都应当自带超时；
// 广播方在独立 goroutine 中派发，因此调用方不会被发送耗时阻塞，
// 一个渠道的慢/错也不会影响其它渠道（不保证渠道间的发送顺序）。
type Notifier interface {
	NotifyUpdates(ctx context.Context, evt UpdatesEvent)
	NotifyAutomation(ctx context.Context, evt AutomationEvent)
}

var (
	mu        sync.RWMutex
	notifiers = make(map[string]Notifier)
)

// Register 注册（或替换）一个命名的通知渠道。
func Register(name string, n Notifier) {
	if name == "" || n == nil {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	notifiers[name] = n
}

// Unregister 注销一个通知渠道（Bot 停止时调用）。
func Unregister(name string) {
	mu.Lock()
	defer mu.Unlock()
	delete(notifiers, name)
}

// enqueue 在独立 goroutine 中执行一次通知发送，
// 使广播调用方（更新检测 / 自动更新 / 清理任务）不被网络耗时阻塞。
func enqueue(job func()) {
	go func() {
		defer func() { _ = recover() }()
		job()
	}()
}

// detached 返回一个与调用方取消解耦、但自带超时的 ctx，
// 避免调用方 ctx 在扫描结束后被取消导致通知发不出去。
func detached(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), broadcastTimeout)
}

const broadcastTimeout = 3 * time.Minute

func snapshot() []Notifier {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Notifier, 0, len(notifiers))
	for _, n := range notifiers {
		out = append(out, n)
	}
	return out
}

// HasNotifier 报告是否至少注册了一个渠道，供调度器决定是否需要构造通知内容。
func HasNotifier() bool {
	mu.RLock()
	defer mu.RUnlock()
	return len(notifiers) > 0
}

// BroadcastUpdates 向所有渠道广播“检测到可更新容器”事件。
func BroadcastUpdates(ctx context.Context, evt UpdatesEvent) {
	if len(evt.Items) == 0 {
		return
	}
	if evt.At.IsZero() {
		evt.At = time.Now()
	}
	for _, n := range snapshot() {
		n := n
		enqueue(func() {
			sendCtx, cancel := detached(ctx)
			defer cancel()
			n.NotifyUpdates(sendCtx, evt)
		})
	}
}

// BroadcastAutomation 向所有渠道广播一次自动化任务结果。
func BroadcastAutomation(ctx context.Context, evt AutomationEvent) {
	if evt.At.IsZero() {
		evt.At = time.Now()
	}
	for _, n := range snapshot() {
		n := n
		enqueue(func() {
			sendCtx, cancel := detached(ctx)
			defer cancel()
			n.NotifyAutomation(sendCtx, evt)
		})
	}
}
