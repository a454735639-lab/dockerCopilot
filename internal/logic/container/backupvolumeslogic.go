package container

import (
	"context"

	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/types"
	"github.com/onlyLTY/dockerCopilot/internal/utiles"
	"github.com/zeromicro/go-zero/core/logx"
)

type BackupVolumesLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewBackupVolumesLogic(ctx context.Context, svcCtx *svc.ServiceContext) *BackupVolumesLogic {
	return &BackupVolumesLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// BackupVolumes 列出容器可备份的数据挂载点
func (l *BackupVolumesLogic) BackupVolumes(req *types.ContainerBackupVolumesReq) (resp *types.Resp, err error) {
	resp = &types.Resp{}
	if req.Id == "" {
		resp.Code = 400
		resp.Msg = "缺少容器 ID"
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	points, err := utiles.BackupMountPoints(l.svcCtx, req.Id)
	if err != nil {
		l.Errorf("获取挂载点失败: %v", err)
		resp.Code = 500
		resp.Msg = "获取挂载点失败：" + err.Error()
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	resp.Code = 200
	resp.Msg = "success"
	resp.Data = map[string]interface{}{
		"mounts": points,
	}
	return resp, nil
}
