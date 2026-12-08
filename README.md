# dockerCopilot
<a href="https://www.gnu.org/licenses/agpl-3.0.en.html">
    <img alt="License: AGPLv3" src="https://shields.io/badge/License-AGPL%20v3-blue.svg">
  </a>

# 介绍

一个主打便捷的 docker 容器管理工具，单二进制 + `docker.sock`，不依赖外部运行时（无 compose CLI、无外部数据库）。
所有破坏性操作默认走"扫描 → 分级 → 确认 → 执行"，不做一键到底。

## 功能总览

| 模块 | 能力 |
| --- | --- |
| 容器管理 | 启动 / 停止 / 重启 / 重命名 / 一键更新镜像 |
| 镜像管理 | 拉取 / 详情 / 列表 / 删除 / 清理（支持保留策略） |
| 备份还原 | 容器配置 json / compose yaml / **含数据卷目录形态**（sha256 校验 + 排除规则） |
| 空间体检 | 全量可回收对象分级（悬空镜像 / 旧 tag / 孤儿卷 / 构建缓存 / 旧备份）→ 按 ID 执行 |
| 卷浏览 | 只读目录树 + 单文件下载（双层路径校验防 symlink 逃逸） |
| 模板中心 | 结构化 JSON 模板 + 端口冲突检测 + plan→deploy 两段式部署 |
| 系统 | 磁盘占用 / 全量清理 / 设置管理 / 通知测试 / 程序自更新 / 进度查询 |

## 接口一览

> 除 `/api/auth` 与 `/api/auth/captcha` 外，所有接口均需 JWT（登录后获取）。

### 认证
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/api/auth` | 登录（需验证码） |
| GET | `/api/auth/captcha` | 获取图形验证码 |
| POST | `/api/auth/logout` | 登出并吊销 JWT |

### 容器
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/containers` | 容器列表 |
| POST | `/api/container/:id/start` | 启动 |
| POST | `/api/container/:id/stop` | 停止 |
| POST | `/api/container/:id/restart` | 重启 |
| POST | `/api/container/:id/rename` | 重命名 |
| POST | `/api/container/:id/update` | 更新镜像 |

### 镜像
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/images` | 镜像列表 |
| GET | `/api/image/detail/:id` | 镜像详情 |
| POST | `/api/image/pull` | 拉取镜像 |
| DELETE | `/api/image/:id` | 删除镜像 |
| POST | `/api/image/prune` | 清理镜像（`keep` / `dangling` / `dryRun`） |

### 备份 / 还原
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/container/backup` | 备份容器配置（json） |
| GET | `/api/container/backup2compose` | 备份为 compose yaml |
| GET | `/api/container/listBackups` | 备份列表 |
| POST | `/api/container/backups/restore` | 还原容器配置 |
| DELETE | `/api/container/backups` | 删除备份 |

### 空间体检（M1）
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/api/system/cleanup/scan` | 扫描可回收对象，返回 safe/review/keep 分级报告 |
| POST | `/api/system/cleanup/apply` | 按 ID 执行清理；含 review 项须 `acknowledgeRisk` |

可扫描类别：`danglingImage` / `unusedImage` / `orphanVolume` / `buildCache` / `staleBackup`。

### 备份含数据卷（M2）
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/api/container/backup/full` | 全量备份（配置 + 数据卷），支持排除规则与备份时暂停 |
| GET | `/api/container/:id/backup/volumes` | 列出该容器可备份的挂载点（路径/类型/体积） |
| POST | `/api/container/backups/restoreData` | 还原（配置 + 数据卷），sha256 校验；默认不覆盖，落到 `<原路径>-restored-<ts>` |

产出为目录形态归档：`manifest.json` + `container.json` + `data/*.tar.gz`，逐个挂载点 sha256 校验。

### 卷浏览（M3a）
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/volume/:name/tree` | 卷目录树（单页最多 500 条，超出置 `truncated`） |
| GET | `/api/volume/:name/file` | 单文件下载（上限 100 MB，超限 413） |

只读，不提供写/删/上传；根路径来自 `VolumeInspect.Mountpoint`，双层路径校验防 symlink 逃逸。

### 模板中心（M3b）
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/templates` | 模板清单（含 `verified` 标记与 `updatedAt`） |
| GET | `/api/templates/:slug` | 模板详情 + 需用户填写的表单字段 |
| POST | `/api/templates/:slug/plan` | 预检：端口冲突检测 + 建议端口，返回 `planToken` |
| POST | `/api/templates/:slug/deploy` | 部署（须带 `planToken`），幂等：同名容器已存在返回 409 |

### 系统 / 设置
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/system/df` | 磁盘占用 |
| POST | `/api/system/prune` | 系统全量清理（构建缓存 / 悬空镜像） |
| GET | `/api/settings` | 获取设置 |
| POST | `/api/settings` | 更新设置（自动更新、清理策略、通知等） |
| POST | `/api/settings/test-notify` | 测试通知 |

### 图标
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/icons` | 获取图标 |
| POST | `/api/icons` | 上传自定义图标 |

### 进度 / 版本
| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/progress/:taskid` | 查询异步任务进度 |
| PUT | `/api/program` | 程序自更新 |
| GET | `/api/version` | 版本与构建信息 |

## 使用

docker compose 安装

```yaml
services:
  dockercopilot:
    container_name: dockercopilot
    restart: always
    privileged: true
    network_mode: bridge
    ports:
      - 12712:12712
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - ./data:/data
    environment:
      - TZ=Asia/Shanghai
      - DOCKER_HOST=unix:///var/run/docker.sock
      - secretKey=密码，不少于八位且非纯数字
    image: 0nlylty/dockercopilot:latest
```

### 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `secretKey` | — | JWT 签名密钥，至少 8 位且非纯数字（必填） |
| `BACKUP_DIR` | `/data/backups` | 备份归档目录 |
| `DATA_DIR` | `/data/apps` | 模板部署时相对路径的落盘根目录 |
| `githubProxy` | — | GitHub 代理（拉取远程版本时用） |
| `NOTIFY_ALLOW_PRIVATE` | `0` | 通知是否允许内网地址（SSRF 防护开关） |

## 开发环境

- Go 1.21+
- `go build ./...` 编译，`go test ./...` 跑单测（CI 另做 amd64/arm64 交叉编译）

## 开发计划

v2.2 四个里程碑：M1 空间体检、M2 备份含数据卷、M3a 卷浏览、M3b 模板中心。
详见 `docs/dev-plan-v2.2.md`。
