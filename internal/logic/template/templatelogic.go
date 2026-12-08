package template

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/templates"
	"github.com/onlyLTY/dockerCopilot/internal/types"
	"github.com/onlyLTY/dockerCopilot/internal/utiles"
	"github.com/zeromicro/go-zero/core/logx"
)

type TemplateLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewTemplateLogic(ctx context.Context, svcCtx *svc.ServiceContext) *TemplateLogic {
	return &TemplateLogic{Logger: logx.WithContext(ctx), ctx: ctx, svcCtx: svcCtx}
}

// List 模板清单 GET /api/templates
func (l *TemplateLogic) List() (resp *types.Resp, err error) {
	resp = &types.Resp{}
	index := templates.List()
	if index == nil {
		resp.Code = 500
		resp.Msg = "模板尚未加载"
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	resp.Code = 200
	resp.Msg = "success"
	resp.Data = index
	return resp, nil
}

// Detail 模板详情 GET /api/templates/:slug
func (l *TemplateLogic) Detail(slug string) (resp *types.Resp, err error) {
	resp = &types.Resp{}
	if slug == "" {
		resp.Code = 400
		resp.Msg = "缺少 slug"
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	tpl := templates.GetBySlug(slug)
	if tpl == nil {
		resp.Code = 404
		resp.Msg = "模板不存在"
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	resp.Code = 200
	resp.Msg = "success"
	resp.Data = tpl
	return resp, nil
}

// Plan 模板预检 POST /api/templates/:slug/plan
func (l *TemplateLogic) Plan(req *types.TemplatePlanReq) (resp *types.Resp, err error) {
	resp = &types.Resp{}
	if len(req.Containers) == 0 {
		resp.Code = 400
		resp.Msg = "未指定容器"
		resp.Data = map[string]interface{}{}
		return resp, nil
	}

	ctx := l.ctx

	// 解析数据目录
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "/data/apps"
	}

	// 逐个渲染 + 端口冲突检测
	preview := make([]map[string]interface{}, 0, len(req.Containers))
	planToken := fmt.Sprintf("%x", time.Now().UnixNano())
	var conflicts []map[string]interface{}
	for _, dc := range req.Containers {
		// 找模板（按 image 或 name 匹配）
		tpl := findTemplateByContainer(dc)
		slug := ""
		if tpl != nil {
			slug = tpl.Slug
		}
		// 渲染
		rendered := renderTemplateContainer(slug, dataDir, dc)
		// 端口冲突
		desired := make([]struct{ Container, Host int }, 0, len(rendered.Ports))
		for _, p := range rendered.Ports {
			desired = append(desired, struct{ Container, Host int }{p.Container, p.Host})
		}
		portConflicts, _ := utiles.CheckPortConflicts(ctx, l.svcCtx, desired)
		if len(portConflicts) > 0 {
			for _, pc := range portConflicts {
				suggestions, _ := utiles.SuggestFreePorts(ctx, l.svcCtx, pc.Container, pc.Host)
				conflicts = append(conflicts, map[string]interface{}{
					"host":       pc.Host,
					"container":  pc.Container,
					"usedBy":     pc.UsedBy,
					"suggestions": suggestions,
				})
			}
		}
		preview = append(preview, map[string]interface{}{
			"name":    rendered.Name,
			"image":   rendered.Image,
			"ports":   rendered.Ports,
			"volumes": rendered.Volumes,
			"env":     rendered.Env,
		})
	}

	data := map[string]interface{}{
		"planToken": planToken,
		"preview":   preview,
		"conflicts": conflicts,
	}
	if len(conflicts) > 0 {
		resp.Code = 409
		resp.Msg = fmt.Sprintf("%d 个端口冲突，请选择建议端口后重新提交", len(conflicts))
	} else {
		resp.Code = 200
		resp.Msg = "success"
	}
	resp.Data = data
	return resp, nil
}

// Deploy 模板部署 POST /api/templates/:slug/deploy
func (l *TemplateLogic) Deploy(req *types.TemplateDeployReq) (resp *types.Resp, err error) {
	resp = &types.Resp{}
	if req.PlanToken == "" {
		resp.Code = 400
		resp.Msg = "缺少 planToken（须先调用 plan 接口）"
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	if len(req.Containers) == 0 {
		resp.Code = 400
		resp.Msg = "未指定容器"
		resp.Data = map[string]interface{}{}
		return resp, nil
	}

	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "/data/apps"
	}

	rendered := make([]utiles.RenderedTemplateContainer, 0, len(req.Containers))
	for _, dc := range req.Containers {
		tpl := findTemplateByContainer(dc)
		slug := ""
		if tpl != nil {
			slug = tpl.Slug
		}
		rendered = append(rendered, renderTemplateContainer(slug, dataDir, dc))
	}

	successList, failList, deployErr := utiles.DeployTemplateContainers(l.ctx, l.svcCtx, "", rendered)
	if deployErr != nil {
		resp.Code = 500
		resp.Msg = "部署失败：" + deployErr.Error()
	} else if len(failList) > 0 {
		resp.Code = 500
		resp.Msg = fmt.Sprintf("%d 个容器失败", len(failList))
	} else {
		resp.Code = 200
		resp.Msg = "success"
	}
	resp.Data = map[string]interface{}{
		"success": successList,
		"failed":  failList,
	}
	return resp, nil
}

// findTemplateByContainer 根据用户输入的容器定义匹配模板
func findTemplateByContainer(dc types.TemplateDeployContainer) *templates.Template {
	index := templates.List()
	if index == nil {
		return nil
	}
	// 优先按 image 匹配
	for _, entry := range index.Templates {
		tpl := templates.GetBySlug(entry.Slug)
		if tpl == nil {
			continue
		}
		for _, tc := range tpl.Containers {
			if tc.Image == dc.Image || (dc.Name != "" && tc.Name == dc.Name) {
				return tpl
			}
		}
	}
	return nil
}

// renderTemplateContainer 把用户输入渲染成 RenderedTemplateContainer
func renderTemplateContainer(slug, dataDir string, dc types.TemplateDeployContainer) utiles.RenderedTemplateContainer {
	rtc := utiles.RenderedTemplateContainer{
		Name:  dc.Name,
		Image: dc.Image,
	}
	for _, p := range dc.Ports {
		rtc.Ports = append(rtc.Ports, utiles.RenderedPort{Container: p.Container, Host: p.Host})
	}
	for _, v := range dc.Volumes {
		rtc.Volumes = append(rtc.Volumes, utiles.RenderedVolume{Source: v.Source, Target: v.Target})
	}
	for _, e := range dc.Env {
		rtc.Env = append(rtc.Env, fmt.Sprintf("%s=%s", e.Key, e.Value))
	}
	// 相对路径解析
	rtc = utiles.RenderTemplate(slug, dataDir, []utiles.RenderedTemplateContainer{rtc})[0]
	return rtc
}
