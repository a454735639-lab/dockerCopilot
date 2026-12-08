package utiles

import (
	"context"
	"fmt"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
)

// ============================================================================
// 模板部署：把结构化模板渲染成 Docker ContainerCreate
//
// 设计：
//   - 不用 compose 文件，直接走 Docker SDK 逐个 ContainerCreate
//   - 相对路径（./data）统一解析到 DATA_DIR/<slug>/
//   - 部署前先做幂等检查：同名容器已存在返回错误，不静默改名
//   - 端口冲突由调用方（handler）预先检测，这里不再做
// ============================================================================

// RenderedTemplateContainer 渲染后的容器定义（已把相对路径解析成绝对路径）
type RenderedTemplateContainer struct {
	Name    string
	Image   string
	Restart string
	Ports   []RenderedPort
	Volumes []RenderedVolume
	Env     []string
	Labels  map[string]string
}

// RenderedPort 渲染后的端口映射
type RenderedPort struct {
	Container int
	Host      int
}

// RenderedVolume 渲染后的卷映射
type RenderedVolume struct {
	Source string
	Target string
}

// RenderTemplate 把结构化模板容器渲染成部署定义
// 相对路径 ./xxx 解析到 dataDir/<slug>/xxx；绝对路径原样使用。
func RenderTemplate(slug, dataDir string, containers []RenderedTemplateContainer) []RenderedTemplateContainer {
	for i := range containers {
		for j := range containers[i].Volumes {
			src := containers[i].Volumes[j].Source
			// 相对路径（./xxx 或 xxx）→ dataDir/<slug>/xxx
			if !strings.HasPrefix(src, "/") && !strings.HasPrefix(src, `C:\`) {
				src = strings.TrimPrefix(src, "./")
				src = fmt.Sprintf("%s/%s/%s", dataDir, slug, src)
			}
			containers[i].Volumes[j].Source = src
		}
	}
	return containers
}

// DeployTemplateContainers 逐个创建容器并启动
func DeployTemplateContainers(ctx context.Context, svcCtx *svc.ServiceContext, slug string, containers []RenderedTemplateContainer) (successList, failList []string, err error) {
	for i, c := range containers {
		// 幂等检查：同名容器已存在
		exists, checkErr := containerExists(ctx, svcCtx, c.Name)
		if checkErr != nil {
			failList = append(failList, c.Name+" 检查失败: "+checkErr.Error())
			continue
		}
		if exists {
			failList = append(failList, c.Name+" 已存在")
			continue
		}

		// 拉镜像（本地已有则跳过）
		if _, _, inspectErr := svcCtx.DockerClient.ImageInspectWithRaw(ctx, c.Image); inspectErr != nil {
			reader, pullErr := svcCtx.DockerClient.ImagePull(ctx, c.Image, image.PullOptions{})
			if pullErr != nil {
				failList = append(failList, c.Name+" 拉取镜像 "+c.Image+" 失败: "+pullErr.Error())
				continue
			}
			defer func() { _ = reader.Close() }()
		}

		// 构建 Config + HostConfig + NetworkingConfig
		config, hostConfig, networkConfig, cfgErr := buildContainerConfig(&c)
		if cfgErr != nil {
			failList = append(failList, c.Name+" 配置构建失败: "+cfgErr.Error())
			continue
		}

		// 创建
		created, createErr := svcCtx.DockerClient.ContainerCreate(ctx, config, hostConfig, networkConfig, nil, c.Name)
		if createErr != nil {
			failList = append(failList, c.Name+" 创建失败: "+createErr.Error())
			continue
		}

		// 启动
		if startErr := svcCtx.DockerClient.ContainerStart(ctx, created.ID, container.StartOptions{
			CheckpointID:  "",
			CheckpointDir: "",
		}); startErr != nil {
			failList = append(failList, c.Name+" 启动失败: "+startErr.Error())
			// 启动失败则清理已创建的容器
			_ = svcCtx.DockerClient.ContainerRemove(ctx, created.ID, container.RemoveOptions{Force: true})
			continue
		}

		successList = append(successList, c.Name+" 部署成功（第 "+fmt.Sprintf("%d", i+1)+" 个）")
	}

	if len(failList) > 0 && len(successList) == 0 {
		err = fmt.Errorf("全部 %d 个容器部署失败", len(failList))
	}
	return
}

// containerExists 检查同名容器是否已存在（含停止的容器）
func containerExists(ctx context.Context, svcCtx *svc.ServiceContext, name string) (bool, error) {
	list, err := svcCtx.DockerClient.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return false, err
	}
	for _, c := range list {
		for _, n := range c.Names {
			if strings.TrimPrefix(n, "/") == name {
				return true, nil
			}
		}
	}
	return false, nil
}

// buildContainerConfig 从 RenderedTemplateContainer 构建 Docker 创建配置
func buildContainerConfig(c *RenderedTemplateContainer) (*container.Config, *container.HostConfig, *network.NetworkingConfig, error) {
	if c.Image == "" {
		return nil, nil, nil, fmt.Errorf("缺少镜像")
	}

	// 端口映射
	var portSet nat.PortSet
	var portBindings nat.PortMap
	for _, p := range c.Ports {
		containerPort := nat.Port(fmt.Sprintf("%d", p.Container))
		portSet[containerPort] = struct{}{}
		portBindings[containerPort] = []nat.PortBinding{{HostPort: fmt.Sprintf("%d", p.Host)}}
	}

	// 卷映射（bind mount）
	var binds []string
	for _, v := range c.Volumes {
		binds = append(binds, fmt.Sprintf("%s:%s", v.Source, v.Target))
	}

	// 环境变量
	envVars := c.Env
	if envVars == nil {
		envVars = []string{}
	}

	config := &container.Config{
		Image:        c.Image,
		Env:          envVars,
		Labels:       c.Labels,
		ExposedPorts: portSet,
	}
	hostConfig := &container.HostConfig{
		PortBindings: portBindings,
		Binds:        binds,
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyMode(c.Restart)},
	}
	networkConfig := &network.NetworkingConfig{}

	return config, hostConfig, networkConfig, nil
}
