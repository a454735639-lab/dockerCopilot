package system

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/onlyLTY/dockerCopilot/internal/logic/system"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// CleanupScanHandler 空间体检扫描 POST /api/system/cleanup/scan
func CleanupScanHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CleanupScanReq
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<14))
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				httpx.WriteJson(w, 400, &types.Resp{Code: 400, Msg: "参数解析失败", Data: map[string]string{}})
				return
			}
		}
		l := system.NewCleanupLogic(r.Context(), svcCtx)
		resp, _ := l.Scan(&req)
		httpx.WriteJson(w, resp.Code, resp)
	}
}

// CleanupApplyHandler 空间清理执行 POST /api/system/cleanup/apply
func CleanupApplyHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CleanupApplyReq
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				httpx.WriteJson(w, 400, &types.Resp{Code: 400, Msg: "参数解析失败", Data: map[string]string{}})
				return
			}
		}
		l := system.NewCleanupLogic(r.Context(), svcCtx)
		resp, _ := l.Apply(&req)
		httpx.WriteJson(w, resp.Code, resp)
	}
}
