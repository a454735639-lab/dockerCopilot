package container

import (
	"context"

	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/types"
	"github.com/onlyLTY/dockerCopilot/internal/utiles"
	"github.com/zeromicro/go-zero/core/logx"
)

type BackupFullLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewBackupFullLogic(ctx context.Context, svcCtx *svc.ServiceContext) *BackupFullLogic {
	return &BackupFullLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// BackupFull 创建含数据卷的全量备份
func (l *BackupFullLogic) BackupFull(req *types.BackupFullReq) (resp *types.Resp, err error) {
	resp = &types.Resp{}
	if req.ID == "" {
		resp.Code = 400
		resp.Msg = "缺少容器 ID"
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	// 排除规则数量上限，防止超大配置打爆内存
	if len(req.Exclude) > 100 {
		resp.Code = 400
		resp.Msg = "排除规则过多（最多 100 条）"
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	backupName, err := utiles.BackupFull(l.svcCtx, &utiles.BackupFullOptions{
		ContainerID:       req.ID,
		ExcludePatterns:   req.Exclude,
		PauseDuringBackup: req.PauseDuringBackup,
	})
	if err != nil {
		l.Errorf("全量备份失败: %v", err)
		resp.Code = 500
		resp.Msg = "全量备份失败：" + err.Error()
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	resp.Code = 200
	resp.Msg = "success"
	resp.Data = map[string]interface{}{
		"backup": backupName,
	}
	return resp, nil
}
