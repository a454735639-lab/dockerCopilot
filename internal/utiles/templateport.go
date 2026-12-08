package utiles

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/zeromicro/go-zero/core/logx"
)

// ============================================================================
// 模板部署端口冲突检测
//
// 设计：
//   - 只做检测和建议，不做全局端口池（会与用户手写 compose 打架）
//   - 扫描所有容器（含停止）的 HostConfig.PortBindings，汇总已占用宿主端口
//   - 冲突时返回 3 个建议端口（从冲突端口向上找最近空闲）
// ============================================================================

// PortConflict 单个端口冲突
type PortConflict struct {
	Host       int    `json:"host"`
	Container  int    `json:"container"`  // 模板期望映射的容器端口
	UsedBy     string `json:"usedBy"`     // 占用该端口的容器名
	UsedByPort string `json:"usedByPort"` // 占用容器里的哪个端口
}

// PortSuggestion 端口建议
type PortSuggestion struct {
	Container int   `json:"container"`
	Current   int   `json:"current"` // 用户/模板填写的端口
	Suggested []int `json:"suggested"` // 3 个最近空闲端口
}

// ScanOccupiedHostPorts 扫描所有容器已绑定的宿主机端口集合
func ScanOccupiedHostPorts(ctx context.Context, svcCtx *svc.ServiceContext) (map[int]string, error) {
	containers, err := svcCtx.DockerClient.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, fmt.Errorf("获取容器列表失败: %w", err)
	}
	occupied := make(map[int]string) // hostPort -> 容器名
	for _, c := range containers {
		name := ""
		if len(c.Names) > 0 {
			name = c.Names[0]
			if len(name) > 0 && name[0] == '/' {
				name = name[1:]
			}
		}
		// 优先读 Ports（运行中容器），再读 HostConfig（已停止容器）
		for _, p := range c.Ports {
			if p.PublicPort > 0 {
				occupied[int(p.PublicPort)] = name
			}
		}
		// 已停止容器 Ports 为空，需 inspect HostConfig
		if len(c.Ports) == 0 {
			inspect, err := svcCtx.DockerClient.ContainerInspect(ctx, c.ID)
			if err != nil {
				logx.Errorf("inspect 容器 %s 失败: %v", c.ID, err)
				continue
			}
			for _, bindings := range inspect.HostConfig.PortBindings {
				for _, b := range bindings {
					hostPort := parseHostPort(b.HostPort)
					if hostPort > 0 {
						occupied[hostPort] = name
					}
				}
			}
		}
	}
	return occupied, nil
}

// parseHostPort 解析端口号，兼容 nat.Port 格式（"8080/tcp"）和纯数字字符串
func parseHostPort(s string) int {
	// 取 / 之前的部分
	if idx := strings.IndexByte(s, '/'); idx > 0 {
		s = s[:idx]
	}
	var n int
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// CheckPortConflicts 对给定的端口映射列表做冲突检测
// 返回 (冲突列表, 无冲突时为空)
func CheckPortConflicts(
	ctx context.Context,
	svcCtx *svc.ServiceContext,
	desired []struct{ Container, Host int },
) ([]PortConflict, error) {
	occupied, err := ScanOccupiedHostPorts(ctx, svcCtx)
	if err != nil {
		return nil, err
	}
	var conflicts []PortConflict
	for _, d := range desired {
		if usedBy, ok := occupied[d.Host]; ok {
			conflicts = append(conflicts, PortConflict{
				Host:       d.Host,
				Container:  d.Container,
				UsedBy:     usedBy,
				UsedByPort: fmt.Sprintf("%d", d.Container),
			})
		}
	}
	return conflicts, nil
}

// SuggestFreePorts 为冲突端口寻找 3 个最近的空闲端口
// 从 current+1 向上扫描，跳过已占用端口
func SuggestFreePorts(
	ctx context.Context,
	svcCtx *svc.ServiceContext,
	containerPort, currentHost int,
) ([]int, error) {
	occupied, err := ScanOccupiedHostPorts(ctx, svcCtx)
	if err != nil {
		return nil, err
	}
	var result []int
	candidate := currentHost + 1
	for len(result) < 3 && candidate < 65536 {
		if _, used := occupied[candidate]; !used {
			result = append(result, candidate)
		}
		candidate++
	}
	sort.Ints(result)
	return result, nil
}
