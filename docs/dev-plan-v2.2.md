# dockerCopilot v2.2 开发计划

> 三件事：**空间体检**、**备份含数据**、**模板中心 + 卷浏览**。
> 目标版本 v2.2.0，按 M1 → M2 → M3 三个里程碑推进，每个里程碑可独立发版。

---

## 0. 定位约束（先立规矩，防止跑偏）

这三件事的共同点是"让单机工具更安全"，不是"做成平台"。以下几条是硬约束，评审时以此为准：

| 约束 | 说明 |
| --- | --- |
| 不引入外部运行时依赖 | 不依赖 docker compose CLI、不依赖 LLM、不依赖外部数据库。仍是一个二进制 + `docker.sock`。 |
| 破坏性操作默认不执行 | 新增的删除/覆盖类接口，默认走"计划 → 确认 → 执行"，不允许一键到底。 |
| 路径只来自容器信息 | 备份、卷浏览的源路径一律从 `ContainerInspect.Mounts` 推导，不接受用户任意路径输入。 |
| 与现有接口向后兼容 | `system/prune`、`image/prune`、`container/backups/restore` 的行为和请求字段不破坏，只做加法。 |
| 手写类型不进 types.go | `internal/types/types.go` 由 goctl 生成，新增请求类型写入独立的 `internal/types/*.go`（参照 `imageops.go`）。 |

---

## 里程碑总览

| 里程碑 | 内容 | 规模 | 前置 |
| --- | --- | --- | --- |
| M1 | 空间体检（scan / plan / apply） | 中 | 无 |
| M2 | 备份含数据卷 + 排除规则 + 安全还原 | 大 | M1（复用归档与路径工具） |
| M3a | 卷内容浏览 / 单文件下载 | 小 | 无 |
| M3b | 应用模板中心（结构化模板 + 部署） | 中 | M2（复用 volume 处理） |

依赖关系：M1 与 M3a 可并行；M2 依赖 M1 抽出的体积统计与归档工具；M3b 依赖 M2 的挂载点解析。

---

## M1 — 空间体检（cleanup scan / plan / apply）

### 目标

把现有的"一次性 prune"改造成 **扫描 → 分级报告 → 按 ID 执行** 三段式。这是本次改造里投入产出比最高的一项：`system/prune` 现在全清、用户不敢点，等于这个能力不存在。

### 现状

- `internal/utiles/prune.go` 已有 `PruneReport{Keep, DryRun, Candidates, Removed, SkippedUsed, FreedBytes}` 和 `PruneImagesByRepo()`，逻辑完整但只服务于"更新成功后自动清理"。
- `internal/utiles/imageops.go` 的 `DiskUsageSummary()` / `PruneSystem()` 提供总量与全清。
- 缺的是：可回收对象的**完整枚举**（卷、构建缓存、旧备份文件都没扫）、**风险分级**、**按项执行**。

### 接口设计

#### `POST /api/system/cleanup/scan`

请求：

```json
{
  "categories": ["danglingImage", "unusedImage", "orphanVolume", "buildCache", "staleBackup"],
  "keep": 2,
  "backupKeep": 5
}
```

- `categories` 缺省表示全部
- `keep` 缺省读 `settings.PRUNE_KEEP`（默认 2）
- `backupKeep` 缺省 5

响应：

```json
{
  "code": 200,
  "msg": "success",
  "data": {
    "generatedAt": "2026-12-08T09:00:00+08:00",
    "totalReclaimable": 12884901888,
    "summary": { "safe": 7, "review": 2, "keep": 3 },
    "items": [
      {
        "id": "img:sha256:1a2b...",
        "kind": "danglingImage",
        "title": "<none>:<none>",
        "size": 1073741824,
        "risk": "safe",
        "reason": "无标签且未被任何容器引用",
        "detail": { "created": "2026-11-01T10:00:00Z" }
      },
      {
        "id": "vol:postgres_data",
        "kind": "orphanVolume",
        "title": "postgres_data",
        "size": 3435973836,
        "risk": "review",
        "reason": "未被任何容器挂载，但目录内有 3.2 GB 数据",
        "detail": { "mountpoint": "/var/lib/docker/volumes/postgres_data/_data" }
      }
    ],
    "kept": [
      { "id": "img:sha256:9f8e...", "title": "nginx:latest", "reason": "容器 web 正在使用" }
    ]
  }
}
```

#### `POST /api/system/cleanup/apply`

请求：

```json
{
  "ids": ["img:sha256:1a2b...", "vol:postgres_data"],
  "acknowledgeRisk": false
}
```

- 含任何 `risk=review` 的项时，`acknowledgeRisk` 必须为 `true`，否则 400 并回传需要确认的条目列表。
- 服务端执行前**逐项重新校验引用关系**（见下方 TOCTOU）。

响应：

```json
{
  "code": 200,
  "data": {
    "removed": [{ "id": "img:sha256:1a2b...", "title": "<none>:<none>", "size": 1073741824 }],
    "failed": [{ "id": "vol:postgres_data", "error": "volume is in use" }],
    "skipped": [{ "id": "img:sha256:xxxx", "reason": "扫描后被新容器引用" }],
    "freedBytes": 1073741824
  }
}
```

### 风险分级规则

| 类别 | safe（可删） | review（需确认） | keep（不动） |
| --- | --- | --- | --- |
| 悬空镜像 | 无 tag 且无任何容器引用 | — | 有引用 |
| 旧 tag 镜像 | 超出 `keep=N` 且无引用 | 该仓库仅剩 1 个 tag 时 | 运行中容器使用 |
| 卷 | 孤儿且体积 < 1MB | 孤儿且体积 ≥ 1MB（附实际大小） | 被任意容器（含已停止）挂载 |
| 构建缓存 | 全部 | — | — |
| 旧备份文件 | 超出 `backupKeep` 份且修改时间 > 30 天 | 超出份数但 < 30 天 | 最近 `backupKeep` 份 |

### 文件改动清单

| 文件 | 动作 | 说明 |
| --- | --- | --- |
| `internal/utiles/cleanup.go` | 新建 | `CleanupScan()` / `CleanupApply()`；`CleanupItem`、`CleanupReport` 结构体 |
| `internal/utiles/prune.go` | 修改 | 把 `PruneImagesByRepo` 内部的候选收集抽成 `collectImageCandidates()`，供 scan 与自动清理共用，避免两份逻辑漂移 |
| `internal/utiles/imageops.go` | 只读复用 | `DiskUsageSummary` 的总量数据用于校验 `totalReclaimable` |
| `internal/utiles/backupslist.go` | 修改 | 新增 `BackupListDetailed` 返回 `os.FileInfo`，旧 `BackupList` 签名保留 |
| `internal/types/cleanup.go` | 新建 | `CleanupScanReq` / `CleanupApplyReq`（手写，勿放 types.go） |
| `internal/logic/system/cleanuplogic.go` | 新建 | 参数校验、默认值填充、错误转 `types.Resp` |
| `internal/handler/system/cleanuphandler.go` | 新建 | 沿用 `systemhandler.go` 里 `PruneHandler` 的 `json.Unmarshal` + `LimitReader(1<<14)` 写法 |
| `internal/handler/routes.go` | 修改 | 注册两条路由（该文件标注 DO NOT EDIT，需同步改 `dockercopilot.api` 并手工维护） |
| `dockercopilot.api` | 修改 | 补两条路由定义，保持与 routes.go 同步 |
| `internal/handler/routes_test.go` | 修改 | 新增端到端用例 |

### 实现要点

1. **ID 前缀路由**：`img:` / `vol:` / `cache:` / `bak:`。`apply` 按前缀分派到不同删除逻辑，不靠调用方传 kind，避免前后不一致。
2. **TOCTOU 防护（必须做）**：scan 与 apply 之间可能起新容器。`apply` 必须重新拉一次 `ContainerList(All:true)` 和 `VolumeList`，对每个待删项复检引用；复检失败归入 `skipped` 而不是报错。
3. **卷的孤儿判定**：`VolumeList` 结果减去所有容器 `Mounts[].Name` 集合。注意 compose 项目名会给卷加前缀（`project_volname`），比对用原始 Name，不要做前缀裁剪。
4. **卷体积**：`/var/lib/docker/volumes/<name>/_data` 递归求大小要限深限量（例如最多 20000 个 inode 后停下并标记 `sizeApproximate: true`），否则大卷会卡死接口。
5. **自身保护**：镜像名含 `dockercopilot` 一律 keep，沿用 `prune.go` 现有规则。
6. **串行执行 + 单项失败不中断**：参照 `restorecontainer.go` 的逐项记录风格，保证 apply 返回完整的成功/失败清单。
7. **超时**：scan 整体加 `context.WithTimeout(30*time.Second)`，超时的类别降级为"未完成"而非整个接口 500。
8. **并发保护**：与 `AutoUpdateOnce` 的全局 `TryLock` 同域加锁，避免"正在更新容器时被清理掉旧镜像"导致更新失败。

### 验收标准

- 造 3 个悬空镜像 + 1 个空孤儿卷 + 1 个有数据的孤儿卷，scan 报告 `safe=4, review=1`，数值与 `docker system df` 对得上。
- apply 只传 `safe` 项时不需 `acknowledgeRisk`；传 review 项且不带该字段返回 400。
- apply 过程中人为 `docker run` 引用某候选镜像，该项进入 `skipped`，其余正常执行。
- 现有 `system/prune`、自动清理行为完全不变（回归用例覆盖）。

---

## M2 — 备份含数据卷

### 目标

备份从"仅容器配置"升级为"配置 + 关键数据"，并提供排除规则，让备份可以安全地默认开启。

### 现状

- `backupcontainer.go`：导出 `[]ContainerCreateConfig` 为单个 `.json`（现有还原逻辑靠它）。
- `backup2compose.go` + `backup_compose/config2yaml.go`：导出 compose yaml。
- `backuppath.go`：已有文件名白名单 `^[A-Za-z0-9._-]+$`、`filepath.Base` 比对、扩展名白名单，直接复用为落盘校验。
- **缺口**：完全不碰 volume / bind mount 里的数据；没有排除规则；还原是"重建容器"，数据丢了就没了。

### 归档格式

每个备份产出一个目录（而非单文件）：

```
/data/backups/<container>-2026-12-08_091500/
├── manifest.json        # 挂载点、原始路径、归档文件名、sha256、排除规则、总大小
├── container.json       # 与现有 backup-*.json 同格式，还原逻辑零改动复用
├── compose.yaml         # 人读用，不参与还原
└── data/
    ├── 0-data.tar.gz    # 按 manifest 顺序编号，避免路径非法字符
    └── 1-config.tar.gz
```

`manifest.json` 关键字段：

```json
{
  "version": 1,
  "container": "qinglong",
  "createdAt": "2026-12-08T09:15:00+08:00",
  "image": "whyour/qinglong:2.17",
  "mounts": [
    {
      "archive": "data/0-data.tar.gz",
      "type": "bind",
      "source": "/volume1/docker/qinglong/data",
      "target": "/ql/data",
      "size": 52428800,
      "sha256": "...",
      "excluded": ["**/node_modules/**", "**/*.log"],
      "skipped": false
    }
  ],
  "excludePatterns": ["**/media/**", "**/downloads/**"]
}
```

保留旧的 `backup-*.json` 单文件格式读取能力，`.json` 与目录两种形态在列表接口里统一呈现。

### 接口设计

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/container/:id/backup/volumes` | 列出该容器可备份的挂载点（路径、类型、体积、是否命中当前排除规则） |
| POST | `/api/container/backup/full` | 创建含数据的备份 |
| GET | `/api/container/listBackups` | 扩展返回结构：增加 `type: json\|dir`、`size`、`hasData` |
| POST | `/api/container/backups/restore` | 增加可选字段 `restoreData`、`overwrite` |

`POST /api/container/backup/full` 请求：

```json
{
  "id": "container-id",
  "exclude": ["**/media/**", "**/*.log"],
  "pauseDuringBackup": false
}
```

`POST /api/container/backups/restore` 请求（向后兼容，新字段全部可选）：

```json
{
  "filename": "qinglong-2026-12-08_091500",
  "restoreData": true,
  "overwrite": false
}
```

### 实现要点

1. **还原默认不覆盖**：`restoreData=true` 且 `overwrite=false` 时，数据解包到 `<原路径>-restored-<时间戳>`，并在响应里返回实际落地路径让用户自己替换。这是防"还原错版本把现有数据冲掉"的唯一可靠办法。
2. **还原前自动快照**：执行任何 `overwrite=true` 的还原前，先对目标路径做一次轻量备份（打包将被覆盖的文件），失败则中止。
3. **manifest 校验**：解包前逐个比对 sha256，不匹配直接拒绝，不进入解包流程。
4. **磁盘空间预检**：用 `unix.Statfs` 取可用空间，小于 `预估大小 × 1.2` 直接拒绝并提示所需空间。预估大小来自 scan 阶段算出的挂载点体积。
5. **排除规则实现**：`filepath.Match` 不支持 `**`，且不引入 `doublestar` 依赖。自实现约 60 行 matcher：模式按 `/` 切段，`**` 匹配任意段数，其余段用 `filepath.Match` 逐段比对。放 `internal/utiles/backup_compose/pattern.go` 并配单测。
6. **流式打包**：`tar.Writer` 包 `gzip.Writer` 直接写目标文件，不落中间大文件；边写边累计大小，超预估 150% 则中止并清理半成品。
7. **符号链接**：打包时遇到 symlink 只记录不跟随（`tar.FileInfoHeader` 默认行为），避免把宿主机整个目录卷进来。
8. **`pauseDuringBackup`**：实现为 `ContainerPause` / `ContainerUnpause`，默认 false。文档明确"仅建议数据库类容器开启"，UI 给出说明，不作默认。
9. **路径沙箱**：源路径必须能在 `ContainerInspect.Mounts` 里找到完全匹配项，否则拒绝——挡住所有"传个 `/etc` 进来"的尝试。
10. **挂载点体积复用**：M1 里算卷体积的函数抽成公共函数，M2 直接用。

### 验收标准

- 一个有 bind mount 的容器做全量备份，产出目录结构符合 manifest 定义，sha256 校验通过。
- 加 `**/media/**` 排除后，归档内不含该路径，manifest 的 `excluded` 记录正确。
- 还原到空环境：配置还原成功且数据落在 `<原路径>-restored-<ts>`，原路径未被改动。
- 手动损坏 manifest 里的 sha256，还原被拒绝且不产生任何写入。
- 旧格式 `backup-*.json` 仍能被 `listBackups` 列出并正常还原。

---

## M3a — 卷内容浏览 / 单文件下载

### 目标

让用户能在浏览器里看清卷里有什么，顺带解决"不知道该备份哪个目录"的问题。

### 接口设计

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/volume/:name/tree?path=/` | 目录列表：`name`/`size`/`mtime`/`isDir`/`isSymlink`，单页最多 500 条 |
| GET | `/api/volume/:name/file?path=/x/y.conf` | 单文件下载，`Content-Disposition: attachment`，上限 100 MB |

响应示例（tree）：

```json
{
  "code": 200,
  "data": {
    "path": "/",
    "entries": [
      { "name": "conf", "isDir": true, "size": 0, "mtime": "2026-12-01T10:00:00Z" },
      { "name": "app.log", "isDir": false, "size": 20481, "mtime": "2026-12-08T08:00:00Z" }
    ],
    "truncated": false
  }
}
```

### 实现要点

1. **根路径解析**：`name` 先经 `VolumeInspect` 拿到 `Mountpoint`，拼 `_data`。不接受任何形式的路径拼接。
2. **双层路径校验**：`filepath.Clean` 后确认 `strings.HasPrefix(abs, root+separator)`；再做一次 `filepath.EvalSymlinks` 后重复校验，挡住 symlink 逃逸。这是本模块唯一的安全关键点，必须有单测。
3. **只读**：不提供写、删、重命名、上传。连 PUT/DELETE 路由都不注册，减少攻击面。
4. **目录过大**：条目超过 500 直接截断并置 `truncated: true`，前端提示"仅显示前 500 项"。
5. **下载用 `http.ServeContent`** 支持 Range 与断点续传，避免 `io.Copy` 大文件卡住。
6. **体积**：单文件超 100 MB 返回 413 并提示用备份功能取走。

---

## M3b — 应用模板中心

### 目标

提供一批**人工筛过、可部署**的模板。这是差异化最明显的一项，但要避开 Tradis 那个坑：它敢说"真实测试过"是因为有人长期维护。我们只做精选 + 明确标注状态。

### 关键设计决策：不用 compose 文件，用结构化模板

容器内没有 `docker compose` CLI，走 CLI 就得引入外部依赖（违反约束 1）。而自己写 compose 解析器去覆盖所有语法是个无底洞。

**结论：模板存为结构化 JSON，部署走 Docker SDK 逐个 `ContainerCreate`。** compose yaml 只作为"渲染出来的预览"给用户看，不参与执行。

### 目录结构

```
templates/
├── index.json              # 模板清单（slug、名称、分类、图标、是否已验证）
├── qinglong/
│   ├── template.json       # 结构化容器定义
│   └── icon.svg
└── ...
```

**注意：`front/` 是 CI 覆盖的 dist 目录，且 `dockercopilot.go` 已 `//go:embed front/*`，模板不能放那里。** 模板目录放在仓库根，通过独立的 embed 文件引入。

### 模板 schema（`template.json`）

```json
{
  "slug": "qinglong",
  "name": "青龙面板",
  "category": "工具",
  "verified": true,
  "verifiedVersion": "2.17",
  "description": "定时任务管理面板",
  "containers": [
    {
      "name": "qinglong",
      "image": "whyour/qinglong:2.17",
      "restart": "always",
      "ports": [{ "container": 5700, "host": 5700, "required": true, "label": "Web 端口" }],
      "volumes": [{ "source": "./data", "target": "/ql/data", "label": "数据目录" }],
      "env": [
        { "key": "TZ", "value": "Asia/Shanghai", "editable": true },
        { "key": "QlBaseUrl", "value": "/", "editable": true }
      ]
    }
  ]
}
```

### 接口设计

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/templates` | 清单（含 `verified` 标记） |
| GET | `/api/templates/:slug` | 详情 + 需要用户填的表单字段 |
| POST | `/api/templates/:slug/plan` | 校验端口冲突、目录权限，返回"将要创建什么"的预览 + 渲染好的 compose 文本 |
| POST | `/api/templates/:slug/deploy` | 真正创建，必须带 plan 返回的 `planToken` |

`plan` → `deploy` 两段式，避免"填完表单直接点部署发现端口被占"的挫败感，也让端口检查有落点。

### 实现要点

1. **端口冲突只做检测和建议，不做全局端口池**：`plan` 阶段用一次 `ContainerList` + `HostConfig.PortBindings` 汇总已占用端口，冲突时返回 409 并附三个建议端口（当前区间内最近空闲）。**不实现 DockPorts 那种统一分配**——那需要维护分配状态，会跟用户手写的 compose 打架。
2. **`./data` 相对路径解析**：模板里的相对路径统一落到 `DATA_DIR`（默认 `/data/apps/<slug>`），并在 plan 响应里展示最终绝对路径让用户确认。
3. **`verified` 字段必须在 UI 上可见**，未验证模板显示明确提示。不承诺"全部实测通过"。
4. **幂等**：同名容器已存在时 deploy 返回 409，不静默改名。
5. **不支持 compose 的 build / depends_on 语义**：模板 schema 里不提供这两个字段，从源头拒绝。
6. **模板更新**：`index.json` 带 `updatedAt`，`GET /api/templates` 支持 `If-None-Match`。

---

## 前端并联轨道

前端在独立仓库（`DongShull/Docker-Copilot-React`），本仓库的 `front/` 只是 `//go:embed` 的占位（当前只有一个占位 `index.html`），CI 会把 dist 拷进去。三块前端工作与后端里程碑并行，接口定了就能开工：

| 里程碑 | 前端改动 | 依赖 |
| --- | --- | --- |
| M1 | 新增「空间体检」页：分类筛选、风险徽章、按项勾选、确认弹窗、执行结果回显 | scan/apply 接口冻结后 |
| M2 | 备份页：弹窗增加排除规则与挂载点勾选；列表区分 `json`/`dir`；还原弹窗加"是否还原数据"与覆盖警告 | 接口冻结后 |
| M3a | 卷列表 → 详情抽屉里的文件树（只读，带面包屑和下载按钮） | 无 |
| M3b | 模板市场页：卡片列表、部署表单（端口/路径/env）、plan 预览面板（含 compose 高亮） | 无（schema 冻结即可） |

建议顺序：M1 前端 → M3a 前端 → M2 前端 → M3b 前端（M2 表单最复杂，放后面）。

---

## 测试与发版

### 测试

- **单测**：排除规则 matcher、路径沙箱（含 symlink 逃逸用例）、风险分级函数。这些是纯逻辑，必须覆盖。
- **handler 测试**：参照 `routes_test.go` 里 `TestLogoutRevokesToken` 的起服务方式，新增三个端到端用例——cleanup apply 的 review 确认门槛、restore 的 sha256 拒绝、volume tree 的路径逃逸拒绝。
- **依赖 docker 的集成验证**：`ci.yml` 目前只有 vet/test，建议加一个 `docker:dind` 服务的 job 跑 M1/M2 的集成用例（悬空镜像、孤儿卷、bind mount 打包）。此项可后置，不阻塞发版。

### 发版

- 每个里程碑独立发 patch（v2.2.0 → v2.2.1 → v2.2.2），或合并为 v2.2.0 一次发。建议分开：M1 价值独立且风险最低，先放出去收反馈。
- 新增环境变量与设置项（`CLEANUP_BACKUP_KEEP` 等）要同步进 `internal/settings/settings.go` 与 README。
- README 需要重写功能列表——当前还停在最早那 9 条，实际已有 30+ 端点。**这件事的投入产出比比任何一个新功能都高**，建议随 M1 一起做。

---

## 明确不做（附理由）

| 不做 | 理由 |
| --- | --- |
| 内置 AI 对话 / 内置 MCP 执行写操作 | 与"单二进制、无外部依赖"冲突；等于把 `docker.sock` 写权限交给不可控输出。若要做，只做"把已有能力暴露成 MCP server"由用户自带客户端连接。 |
| 多机 Agent（wss 外连） | `internal/settings/settings.go` 是全局单例 `/data/settings.json`，鉴权也是单租户。多机要先重写数据模型，不是"加个 Agent"。 |
| DockPorts 式全局端口池 | 需要 host 网络下的端口分配状态机，且与用户手写 compose 必然冲突。只做冲突检测 + 建议。 |
| 从 GitHub 自动抓 compose 生成模板 | 质量不可控，会复现"承诺实测但实际没测"的维护债。只做人工精选。 |
| 卷的写入 / 上传 / 删除 | 只读的价值已经足够（看清内容、下载配置），写入会把攻击面放大一个量级。 |
