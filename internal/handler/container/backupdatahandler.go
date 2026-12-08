package container

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/onlyLTY/dockerCopilot/internal/logic/container"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// BackupFullHandler 创建含数据卷的全量备份 POST /api/container/backup/full
func BackupFullHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.BackupFullReq
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				httpx.WriteJson(w, 400, &types.Resp{Code: 400, Msg: "参数解析失败", Data: map[string]string{}})
				return
			}
		}
		l := container.NewBackupFullLogic(r.Context(), svcCtx)
		resp, _ := l.BackupFull(&req)
		httpx.WriteJson(w, resp.Code, resp)
	}
}

// BackupVolumesHandler 列出容器可备份挂载点 GET /api/container/:id/backup/volumes
func BackupVolumesHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.ContainerBackupVolumesReq
		if err := httpx.Parse(r, &req); err != nil {
			httpx.WriteJson(w, 400, &types.Resp{Code: 400, Msg: "参数解析失败", Data: map[string]string{}})
			return
		}
		l := container.NewBackupVolumesLogic(r.Context(), svcCtx)
		resp, _ := l.BackupVolumes(&req)
		httpx.WriteJson(w, resp.Code, resp)
	}
}

// RestoreDataHandler 还原含数据卷备份 POST /api/container/backups/restoreData
func RestoreDataHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.ContainerRestoreDataReq
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<14))
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				httpx.WriteJson(w, 400, &types.Resp{Code: 400, Msg: "参数解析失败", Data: map[string]string{}})
				return
			}
		}
		l := container.NewRestoreDataLogic(r.Context(), svcCtx)
		resp, _ := l.RestoreData(&req)
		httpx.WriteJson(w, resp.Code, resp)
	}
}
