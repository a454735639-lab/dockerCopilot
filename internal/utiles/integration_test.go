package utiles

// ============================================================================
// 集成测试（需要真实 Docker daemon）
//
// 这些用例会真实调用 Docker API（创建卷、拉镜像、跑容器、打包备份）。
// 默认全部跳过，只有当环境变量 TESTING_DOCKER=1 且能连通 Docker daemon
// 时才实际执行；普通 `go test ./...` 与 CI 主 job 中它们都是 skip。
// 在 .github/workflows/ci.yml 的 integration job（带 docker:dind service）
// 中才真正跑起来。
// ============================================================================

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/go-connections/nat"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
)

// ============================================================================
// 辅助：门控 + 客户端构建
// ============================================================================

// dockerAvailable 检查是否满足跑集成测试的条件：
//  1. 环境变量 TESTING_DOCKER=1（显式开关）
//  2. 能连通 Docker daemon（client.Ping 成功）
//
// 任一条件不满足 → 调用方应 t.Skip。
func dockerAvailable(t *testing.T) (*svc.ServiceContext, bool) {
	t.Helper()
	if os.Getenv("TESTING_DOCKER") != "1" {
		t.Log("TESTING_DOCKER!=1, 集成测试跳过")
		return nil, false
	}

	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Logf("无法创建 Docker 客户端: %v, 集成测试跳过", err)
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := cli.Ping(ctx); err != nil {
		t.Logf("Docker daemon 不可达: %v, 集成测试跳过", err)
		return nil, false
	}

	svcCtx := &svc.ServiceContext{
		DockerClient:  cli,
		ProgressStore: make(svc.ProgressStoreType),
	}
	return svcCtx, true
}

// shortCtx 集成测试用的短超时上下文（防止用例挂死）
func shortCtx(t *testing.T, d time.Duration) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), d)
}

// ============================================================================
// M1：空间体检 —— 悬空镜像 + 孤儿卷
// ============================================================================

// TestIntegrationM1CleanupOrphanVolume 创建一个未被容器引用的卷，
// 验证 CleanupScan 能把它识别为 CatOrphanVolume；然后 CleanupApply 把它删掉。
func TestIntegrationM1CleanupOrphanVolume(t *testing.T) {
	svcCtx, ok := dockerAvailable(t)
	if !ok {
		t.Skip("docker not available")
	}
	ctx, cancel := shortCtx(t, 60*time.Second)
	defer cancel()

	// 1. 建一个孤儿卷（不挂任何容器）
	volName := fmt.Sprintf("dc-int-test-vol-%d", time.Now().UnixNano()%1_000_000_000)
	_, err := svcCtx.DockerClient.VolumeCreate(ctx, volume.CreateOptions{Name: volName})
	if err != nil {
		t.Fatalf("VolumeCreate %s: %v", volName, err)
	}
	defer func() { _ = svcCtx.DockerClient.VolumeRemove(ctx, volName, false) }()

	// 2. 扫一次，期望 Items 里出现 vol:<name>
	report, err := CleanupScan(svcCtx, &CleanupScanOptions{
		Categories: []CleanupCategory{CatOrphanVolume},
	})
	if err != nil {
		t.Fatalf("CleanupScan: %v", err)
	}
	var found *CleanupItem
	for i := range report.Items {
		if report.Items[i].ID == "vol:"+volName {
			found = &report.Items[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("orphan volume %s not found in scan report items=%d", volName, len(report.Items))
	}
	if found.Kind != CatOrphanVolume {
		t.Fatalf("kind = %s, want CatOrphanVolume", found.Kind)
	}

	// 3. 应用删除（无数据 → 小卷默认 RiskSafe，acknowledgeRisk=false 即可）
	res, err := CleanupApply(svcCtx, &CleanupApplyOptions{
		IDs: []string{"vol:" + volName},
	})
	if err != nil {
		t.Fatalf("CleanupApply: %v", err)
	}
	if len(res.Removed) != 1 || res.Removed[0].ID != "vol:"+volName {
		t.Fatalf("CleanupApply removed=%v failed=%v skipped=%v", res.Removed, res.Failed, res.Skipped)
	}

	// 4. 卷应当已消失
	if _, err := svcCtx.DockerClient.VolumeInspect(ctx, volName); err == nil {
		t.Errorf("volume %s should be removed but inspect succeeded", volName)
	}
}

// ============================================================================
// M2：含数据卷备份 —— alpine 容器 + 数据卷 + 打包
// ============================================================================

// TestIntegrationM2BackupWithDataVolume 起一个 alpine 容器挂载一个 Docker
// 卷，写入已知内容，然后调 BackupFull，验证 manifest + sha256 文件生成。
func TestIntegrationM2BackupWithDataVolume(t *testing.T) {
	svcCtx, ok := dockerAvailable(t)
	if !ok {
		t.Skip("docker not available")
	}

	// 备份落盘到临时目录，避免污染 /data/backups
	tmp := t.TempDir()
	t.Setenv("BACKUP_DIR", tmp)

	ctx, cancel := shortCtx(t, 180*time.Second)
	defer cancel()

	// 1. 拉 alpine
	if _, err := svcCtx.DockerClient.ImagePull(ctx, "alpine:3.20", image.PullOptions{}); err != nil {
		t.Fatalf("pull alpine:3.20: %v", err)
	}

	// 2. 建 Docker 卷
	volName := fmt.Sprintf("dc-int-backup-vol-%d", time.Now().UnixNano()%1_000_000_000)
	if _, err := svcCtx.DockerClient.VolumeCreate(ctx, volume.CreateOptions{Name: volName}); err != nil {
		t.Fatalf("VolumeCreate: %v", err)
	}
	defer func() { _ = svcCtx.DockerClient.VolumeRemove(ctx, volName, true) }()

	// 3. 起容器挂载该卷
	cntrName := "dc-int-backup-" + fmt.Sprintf("%d", time.Now().UnixNano()%1_000_000_000)
	cfg := &container.Config{
		Image:  "alpine:3.20",
		Env:    []string{"TERM=xterm"},
		Cmd:    []string{"sh", "-c", "mkdir -p /data && sleep infinity"},
		Labels: map[string]string{"dockercopilot-integration-test": "1"},
	}
	hostCfg := &container.HostConfig{
		// Docker 卷挂载：docker 内部把 <volName>: /data 解析为 /var/lib/docker/volumes/<volName>/_data:/data
		Binds:         []string{volName + ":/data"},
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
	}
	created, err := svcCtx.DockerClient.ContainerCreate(ctx, cfg, hostCfg, netNetworkingConfig(), nil, cntrName)
	if err != nil {
		t.Fatalf("ContainerCreate: %v", err)
	}
	defer func() {
		_ = svcCtx.DockerClient.ContainerRemove(ctx, created.ID, container.RemoveOptions{Force: true})
	}()
	if err := svcCtx.DockerClient.ContainerStart(ctx, created.ID, container.StartOptions{
		CheckpointID: "", CheckpointDir: "",
	}); err != nil {
		t.Fatalf("ContainerStart: %v", err)
	}

	// 4. 容器内往 /data 写点东西（exec 写一个已知文件，供后续打包断言）
	{
		execCfg, err := svcCtx.DockerClient.ContainerExecCreate(ctx, created.ID, container.ExecOptions{
			Cmd:            []string{"sh", "-c", "mkdir -p /data && echo dc-int-test > /data/hello.txt"},
			AttachStdout:   true,
			AttachStderr:   true,
		})
		if err != nil {
			t.Fatalf("ExecCreate: %v", err)
		}
		if err := svcCtx.DockerClient.ContainerExecStart(ctx, execCfg.ID, container.ExecStartOptions{}); err != nil {
			t.Fatalf("ExecStart: %v", err)
		}
		// 等 exec 完成（inspect 拿到 Running=false）
		deadline := time.Now().Add(15 * time.Second)
		for {
			inspect, inspectErr := svcCtx.DockerClient.ContainerExecInspect(ctx, execCfg.ID)
			if inspectErr == nil && !inspect.Running {
				break
			}
			if time.Now().After(deadline) {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
	}

	// 5. 稍等卷数据写入，然后调 BackupFull
	time.Sleep(500 * time.Millisecond)
	backupName, err := BackupFull(svcCtx, &BackupFullOptions{ContainerID: created.ID})
	if err != nil {
		t.Fatalf("BackupFull: %v", err)
	}
	if backupName == "" {
		t.Fatalf("empty backup name")
	}

	// 6. 校验目录形态：manifest.json + container.json + data/ 下至少 1 个 tar.gz
	backupDir := filepath.Join(tmp, backupName)
	manifestPath := filepath.Join(backupDir, "manifest.json")
	if _, err := os.Stat(manifestPath); err != nil {
		t.Fatalf("manifest.json missing under %s: %v", backupDir, err)
	}
	var manifest BackupManifest
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if manifest.Container != strings.TrimPrefix(cntrName, "/") {
		t.Errorf("manifest.Container = %q, want %q", manifest.Container, cntrName)
	}
	if len(manifest.Mounts) == 0 {
		t.Fatalf("manifest has no mounts")
	}
	// 校验 data 目录下每个 mount 的 tar.gz 都生成、sha256 非空
	for _, m := range manifest.Mounts {
		archivePath := filepath.Join(backupDir, "data", m.Archive)
		if _, err := os.Stat(archivePath); err != nil {
			t.Errorf("missing archive %s: %v", archivePath, err)
		}
		if m.SHA256 == "" || len(m.SHA256) != 64 {
			t.Errorf("archive %s has bad sha256: %q", m.Archive, m.SHA256)
		}
	}
}

// netNetworkingConfig 默认 bridge 网络（模板/容器共用占位）
func netNetworkingConfig() *network.NetworkingConfig {
	return &network.NetworkingConfig{
		EndpointsConfig: map[string]*network.EndpointSettings{},
	}
}

// natBindings 构建宿主端口绑定（用于 M3b 端口扫描用例）
func natBindings(hostPort string) nat.PortMap {
	pm := nat.PortMap{}
	pm[nat.Port("80/tcp")] = []nat.PortBinding{{HostPort: hostPort}}
	return pm
}

// ============================================================================
// M3b：模板部署 —— 路径解析 + 端口扫描
// ============================================================================

// TestIntegrationM3bRenderTemplatePathResolution 验证 RenderTemplate
// 把相对路径 ./xxx 解析到 dataDir/<slug>/xxx，并把绝对路径原样保留。
func TestIntegrationM3bRenderTemplatePathResolution(t *testing.T) {
	// 不依赖 Docker —— 纯逻辑，可以本地跑
	dataDir := t.TempDir()
	containers := []RenderedTemplateContainer{
		{
			Name:  "nginx-test",
			Image: "nginx:1.25",
			Volumes: []RenderedVolume{
				{Source: "./html", Target: "/usr/share/nginx/html"},
				{Source: "/var/www", Target: "/srv"},
			},
		},
	}
	_ = RenderTemplate("nginx", dataDir, containers)
	if !strings.HasPrefix(containers[0].Volumes[0].Source, dataDir+"/nginx/html") {
		t.Errorf("relative path not resolved to dataDir: %q", containers[0].Volumes[0].Source)
	}
	if containers[0].Volumes[1].Source != "/var/www" {
		t.Errorf("absolute path should be preserved, got %q", containers[0].Volumes[1].Source)
	}
}

// TestIntegrationM3bPortScanWithRunningContainer 起一个容器绑定宿主端口，
// 验证 ScanOccupiedHostPorts 能识别到，CheckPortConflicts 能给出建议。
func TestIntegrationM3bPortScanWithRunningContainer(t *testing.T) {
	svcCtx, ok := dockerAvailable(t)
	if !ok {
		t.Skip("docker not available")
	}
	ctx, cancel := shortCtx(t, 120*time.Second)
	defer cancel()

	// 拉 nginx
	if _, err := svcCtx.DockerClient.ImagePull(ctx, "nginx:1.25", image.PullOptions{}); err != nil {
		t.Fatalf("pull nginx:1.25: %v", err)
	}

	hostPort := 18091
	cntrName := "dc-int-port-" + fmt.Sprintf("%d", time.Now().UnixNano()%1_000_000_000)
	netCfg := netNetworkingConfig()
	created, err := svcCtx.DockerClient.ContainerCreate(ctx, &container.Config{
		Image: "nginx:1.25",
	}, &container.HostConfig{
		PortBindings: natBindings(fmt.Sprintf("%d", hostPort)),
	}, netCfg, nil, cntrName)
	if err != nil {
		t.Fatalf("ContainerCreate: %v", err)
	}
	defer func() {
		_ = svcCtx.DockerClient.ContainerRemove(ctx, created.ID, container.RemoveOptions{Force: true})
	}()
	if err := svcCtx.DockerClient.ContainerStart(ctx, created.ID, container.StartOptions{
		CheckpointID: "", CheckpointDir: "",
	}); err != nil {
		t.Fatalf("ContainerStart: %v", err)
	}

	// 1. 扫占用端口
	occupied, err := ScanOccupiedHostPorts(ctx, svcCtx)
	if err != nil {
		t.Fatalf("ScanOccupiedHostPorts: %v", err)
	}
	if usedBy, ok := occupied[hostPort]; !ok || usedBy != cntrName {
		t.Errorf("port %d not occupied by %s, got %q (total=%d)", hostPort, cntrName, usedBy, len(occupied))
	}

	// 2. 冲突检测：期望 hostPort 与容器端口 80 的映射冲突
	conflicts, err := CheckPortConflicts(ctx, svcCtx, []struct{ Container, Host int }{
		{Container: 80, Host: hostPort},
		{Container: 443, Host: hostPort + 1},
	})
	if err != nil {
		t.Fatalf("CheckPortConflicts: %v", err)
	}
	var matched int
	for _, c := range conflicts {
		if c.Host == hostPort {
			matched++
		}
	}
	if matched != 1 {
		t.Errorf("expected exactly 1 conflict on port %d, got %d", hostPort, len(conflicts))
	}

	// 3. 建议空闲端口：从 hostPort+1 起找 3 个
	sug, err := SuggestFreePorts(ctx, svcCtx, 80, hostPort)
	if err != nil {
		t.Fatalf("SuggestFreePorts: %v", err)
	}
	if len(sug) != 3 {
		t.Errorf("SuggestFreePorts returned %d, want 3: %v", len(sug), sug)
	}
}
