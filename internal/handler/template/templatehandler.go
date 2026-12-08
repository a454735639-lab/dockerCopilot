package template

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/onlyLTY/dockerCopilot/internal/logic/template"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// ListHandler 模板清单 GET /api/templates
func ListHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := template.NewTemplateLogic(r.Context(), svcCtx)
		resp, _ := l.List()
		httpx.WriteJson(w, resp.Code, resp)
	}
}

// DetailHandler 模板详情 GET /api/templates/:slug
func DetailHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.TemplateSlugReq
		if err := httpx.Parse(r, &req); err != nil {
			httpx.WriteJson(w, 400, &types.Resp{Code: 400, Msg: "参数解析失败", Data: map[string]string{}})
			return
		}
		l := template.NewTemplateLogic(r.Context(), svcCtx)
		resp, _ := l.Detail(req.Slug)
		httpx.WriteJson(w, resp.Code, resp)
	}
}

// PlanHandler 模板预检 POST /api/templates/:slug/plan
func PlanHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.TemplatePlanReq
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				httpx.WriteJson(w, 400, &types.Resp{Code: 400, Msg: "参数解析失败", Data: map[string]string{}})
				return
			}
		}
		l := template.NewTemplateLogic(r.Context(), svcCtx)
		resp, _ := l.Plan(&req)
		httpx.WriteJson(w, resp.Code, resp)
	}
}

// DeployHandler 模板部署 POST /api/templates/:slug/deploy
func DeployHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.TemplateDeployReq
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				httpx.WriteJson(w, 400, &types.Resp{Code: 400, Msg: "参数解析失败", Data: map[string]string{}})
				return
			}
		}
		l := template.NewTemplateLogic(r.Context(), svcCtx)
		resp, _ := l.Deploy(&req)
		httpx.WriteJson(w, resp.Code, resp)
	}
}
