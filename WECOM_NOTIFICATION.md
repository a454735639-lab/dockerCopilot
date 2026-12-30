# dockerCopilot 企业微信通知接入 — 变更总结

## 目标
在 dockerCopilot 中新增企业微信（WeCom）应用消息通知，功能形态与 QQBot 一致（更新通知 + 自动化执行通知），并顺带优化若干可改进点。

## 改动文件（7 修改 + 6 新增）

### 新增：企业微信 bot 包 `internal/bot/wecom/`
| 文件 | 作用 |
|------|------|
| `config.go` | 运行时配置结构（enabled / corp_id / agent_id / app_secret / proxy_url / to_user / notify_targets），`ConfigFromRuntime` |
| `runtime.go` | `Start(ctx, cancel)` 注册 notifier + 监听运行时配置热重载 |
| `notifier.go` | `weComNotifier` 实现 `botnotify.Notifier`，`RegisterWeComNotifier` |
| `notification.go` | 渲染更新/自动化通知（`renderUpdateNotification` / `renderAutomationNotification`） |
| `sender.go` | 企业微信消息发送（access_token 缓存 + 文本消息投递 + 错误降级） |
| `token_manager.go` | 企业微信 access_token 获取与缓存（expires_in 过期管理） |

### 修改：接入与配置
- `dockercopilot.go`：启动流程末尾调用 `wecomruntime.Start`，失败记日志不阻断主流程
- `internal/svc/servicecontext.go`：`backupRuntimeConfig` 增加 `WeCom` 字段并透传
- `internal/domain/runtimeconfig/config.go`：`Config` 增加 `WeCom`；`FillDefaults` 补默认
- `internal/domain/runtimeconfig/defaults.go`：`WeCom` 默认值（enabled=false，空字段）
- `internal/domain/botreload/hooks.go`：增加 `weComReloader` + `RegisterWeComReloader` / `ReloadWeCom`
- `internal/types/types.go`：`BotConfigReq` 增加 7 个 `wecom*` 可选字段
- `internal/logic/bot/configlogic.go`：`GetConfig` 兜底 + `app_secret` 掩码；`SaveConfig` 保存 WeCom 配置（掩码保留）+ 保存后 `ReloadWeCom`

## 配置项（运行时 config 中 wecom 段）
```
enabled:        false            # 总开关
corp_id:        ""               # 企业微信 CorpID
agent_id:       ""               # 应用 AgentId
app_secret:     ""               # 应用 Secret
proxy_url:      ""               # 可选代理
to_user:        []string{}       # 接收者 UserID 列表（@all 表示全员）
notify_targets: []string{}       # 触发通知的事件目标（空 = 全部）
```

## 验证
- `go build ./...` → EXIT=0
- `go vet` 变更包 → EXIT=0
- `go test ./...`：logic/bot、svc 通过；2 个既有无关失败（module/checkupdate 网络超时、fsjson Windows 权限 0666 vs 0600 平台差异）
- 已生成 `dockerCopilot.exe`（可执行）

## 未做 / 需用户确认
- 前端 Vue 配置页：后端 API 与类型已就绪，但 `/bot` 配置页的企业微信表单尚未添加（属前端工程，需单独构建 web）。可在 web 端补一个 WeCom 配置卡片。

## 优化说明（本轮顺带）
- 企业微信通知采用与 QQBot 相同的注册模式（`botnotify.Notifier`），启动失败不阻断主进程。
- `app_secret` 在 GET 时掩码显示、保存时若为掩码占位则保留原值，避免明文回显。
- 热重载：保存配置后自动调用 `ReloadWeCom`，无需重启。
