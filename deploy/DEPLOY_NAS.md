# dockerCopilot（企业微信通知版）部署到 NAS 指南

## 前置
- 你的 NAS 架构：**arm64**（绝大多数家用 NAS：群晖、威联通、绿联、极空间、飞牛均为 arm64；x86 NAS 请改用 amd64 二进制）。
- NAS 上需有 **Docker / Container Manager**（群晖 Container Manager、威联通 Container Station、绿联 Docker 等）。
- 本包内已含 **预编译的 linux/arm64 二进制**（release/linux/arm64/dockerCopilot）。

---

## 方式一：本机构建镜像再导入 NAS（推荐，无需联网拉取）

### 1. 在 NAS 上创建项目目录
```bash
mkdir -p /volume1/docker/dockercopilot && cd /volume1/docker/dockercopilot
```
（群晖 `/volume1` 为存储卷路径，其它 NAS 请按实际卷名调整。）

### 2. 把本 deploy 包上传到该目录
通过 SMB/File Station/SCP 上传 `deploy` 目录下所有内容到上面的目录，保持目录结构：
```
/volume1/docker/dockercopilot/
├── Dockerfile
├── docker-compose.yml
├── start.sh
└── release/
    ├── etc/dockerCopilot.yaml
    └── linux/arm64/dockerCopilot
```

### 3. 构建镜像（在 NAS 的 SSH 或容器终端执行）
```bash
cd /volume1/docker/dockercopilot
docker build -f Dockerfile -t dockercopilot:wecom .
```
- 若 NAS 未安装 docker 命令行，用 Container Manager / Docker GUI 的「构建」功能，上下文选当前目录、Dockerfile 选 `Dockerfile`。

### 4. 修改 docker-compose.yml
编辑 `docker-compose.yml`：
- 把 `secretKey: xxx` 改成你自己的登录密钥（至少 16 位随机串）。
- 确认 `network_mode: host` 且端口 `12712` 未被占用。
- 把挂载 `./data:/data` 的 `./data` 换成你想要的持久化目录。

### 5. 启动
```bash
cd /volume1/docker/dockercopilot
docker compose up -d
# 或旧版：docker-compose up -d
docker ps   # 确认 dockercopilot 容器运行
```
访问 `http://<NAS_IP>:12712`，用 secretKey 登录。

---

## 方式二：GitHub Actions 自动构建（推荐，适合长期更新）

1. 把 `feature/wecom-notify` 分支推送到你的 GitHub 仓库（本包已基于该分支）。
2. 仓库 Settings → Actions → 在 `.github/workflows/docker-build-test.yml` 中填入 DockerHub/`DOCKERHUB_USERNAME`+`DOCKERHUB_TOKEN` secrets（可选，不填则只推 GHCR）。
3. 手动触发 Actions 工作流「docker-images」，或 push 到 `latest`/`test` 分支自动构建。
4. 构建完成后镜像推送到 GHCR（`ghcr.io/你的用户名/dockercopilot:latest`）或 DockerHub。
5. 在 NAS 上拉取：
```bash
docker pull ghcr.io/你的用户名/dockercopilot:latest
docker run -d --name dockercopilot --restart unless-stopped --privileged \
  --network host \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /volume1/docker/dockercopilot/data:/data \
  -e secretKey=你的密钥 \
  -e TZ=Asia/Shanghai \
  ghcr.io/你的用户名/dockercopilot:latest
```

---

## 配置企业微信通知（Web 界面）
启动后访问 `http://<NAS_IP>:12712` → 登录 → **设置 / Bot** 页 → **企业微信通知** 卡片：
- 填 `CorpID`、`AgentId`、`AppSecret`（企业微信自建应用，需可信 IP 配置）。
- `ToUser`：接收者 UserID，多个用换行/逗号分隔；`@all` 表示全员。
- `NotifyTargets`：触发通知的事件目标，留空表示全部。
- 保存后**自动热重载**，无需重启容器。

## 注意事项
- 企业微信自建应用需在「企业微信管理后台 → 应用管理」创建，并把 NAS 出口 IP 加入应用的**可信 IP**，否则 `gettoken` 会报 `60020`。
- `network_mode: host` 时端口 `12712` 为宿主机直连端口。
- 首次启动会在 `./data` 生成配置与备份，确保该目录可写。
