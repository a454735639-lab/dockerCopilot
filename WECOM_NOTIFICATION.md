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
| `releasesummary.go` | 镜像更新摘要：优先镜像 label 指向的 GitHub Release，兜底 Docker Hub 标签（发布时间/digest），带 TTL 缓存与失败静默降级 |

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
api_base:       ""               # 可选自定义 API 基址（留空 = 官方地址）
startup_notify: false            # 启动时是否发送启动通知
release_summary: true            # 更新通知是否附带镜像更新摘要
```

## 更新摘要（新增）
- 更新通知中为每个待通知容器追加一行 `摘要: <变更说明> · 发布于 <时间>`。
- 摘要来源优先级：镜像 `org.opencontainers.image.source` 等 label 指向的 GitHub Release（取 `releases/latest` 的 `body` 压成一行）→ 兜底 Docker Hub 标签接口（发布时间 + digest）。
- 默认开启，可通过 `release_summary` 关闭；失败静默降级为空摘要，不影响通知送达；带 1 小时 TTL、最多 128 条缓存，单次通知最多抓取 3 个镜像。

## 验证
- `go build ./...` → EXIT=0
- `go vet` 变更包 → EXIT=0
- `go test ./...`：logic/bot、svc 通过；2 个既有无关失败（module/checkupdate 网络超时、fsjson Windows 权限 0666 vs 0600 平台差异）
- 已生成 `dockerCopilot.exe`（可执行）

## 未做 / 需用户确认
- 前端配置页：已在 `src/features/bot/BotPage.jsx` 补企业微信卡片（含启动通知、更新摘要开关），`vite build --outDir front/pc` 已通过。

## 优化说明（本轮顺带）
- 企业微信通知采用与 QQBot 相同的注册模式（`botnotify.Notifier`），启动失败不阻断主进程。
- `app_secret` 在 GET 时掩码显示、保存时若为掩码占位则保留原值，避免明文回显。
- 热重载：保存配置后自动调用 `ReloadWeCom`，无需重启。
