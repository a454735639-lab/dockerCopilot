package volume

import (
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/onlyLTY/dockerCopilot/internal/logic/volume"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// VolumeTreeHandler 卷目录树 GET /api/volume/:name/tree
func VolumeTreeHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.VolumeTreeReq
		if err := httpx.Parse(r, &req); err != nil {
			httpx.WriteJson(w, 400, &types.Resp{Code: 400, Msg: "参数解析失败", Data: map[string]string{}})
			return
		}
		l := volume.NewVolumeTreeLogic(r.Context(), svcCtx)
		resp, _ := l.Tree(&req)
		httpx.WriteJson(w, resp.Code, resp)
	}
}

// VolumeFileHandler 卷单文件下载 GET /api/volume/:name/file
func VolumeFileHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.VolumeFileReq
		if err := httpx.Parse(r, &req); err != nil {
			httpx.WriteJson(w, 400, &types.Resp{Code: 400, Msg: "参数解析失败", Data: map[string]string{}})
			return
		}
		l := volume.NewVolumeFileLogic(r.Context(), svcCtx)
		reader, size, filename, err := l.File(&req)
		if err != nil {
			status := mapStatusFromMsg(err.Error())
			httpx.WriteJson(w, status, &types.Resp{Code: status, Msg: err.Error(), Data: map[string]string{}})
			return
		}
		defer reader.Close()

		w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
		w.Header().Set("Content-Type", "application/octet-stream")
		if size > 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		}
		w.WriteHeader(200)
		_, _ = io.Copy(w, reader)
	}
}

// mapStatusFromMsg 根据错误信息映射 HTTP 状态码
func mapStatusFromMsg(msg string) int {
	switch {
	case strings.Contains(msg, "100 MB") || strings.Contains(msg, "上限"):
		return 413
	case strings.Contains(msg, "不存在") || strings.Contains(msg, "无法打开") || strings.Contains(msg, "无法访问"):
		return 404
	default:
		return 400
	}
}
