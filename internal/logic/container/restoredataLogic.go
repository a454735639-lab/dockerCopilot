package container

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/types"
	"github.com/onlyLTY/dockerCopilot/internal/utiles"
	"github.com/zeromicro/go-zero/core/logx"
)

type RestoreDataLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRestoreDataLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RestoreDataLogic {
	return &RestoreDataLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// RestoreData 还原含数据卷的目录形态备份
func (l *RestoreDataLogic) RestoreData(req *types.ContainerRestoreDataReq) (resp *types.Resp, err error) {
	resp = &types.Resp{}
	if req.Filename == "" {
		resp.Code = 400
		resp.Msg = "缺少备份目录名"
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	// 提前校验目录名，挡住非法输入
	if _, pathErr := utiles.ResolveBackupDir(req.Filename); pathErr != nil {
		resp.Code = 400
		resp.Msg = pathErr.Error()
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	taskID := uuid.New().String()
	go func() {
		// panic 也必须让进度结束，否则前端会永远轮询一个未完成的任务。
		defer func() {
			if r := recover(); r != nil {
				l.Errorf("Recovered from panic in RestoreFull: %v", r)
				l.svcCtx.UpdateProgress(taskID, svc.TaskProgress{
					TaskID:     taskID,
					Percentage: 100,
					Message:    "还原失败（内部错误）",
					DetailMsg:  fmt.Sprintf("%v", r),
					Name:       "还原含数据备份",
					IsDone:     true,
				})
			}
		}()
		if rErr := utiles.RestoreFull(l.svcCtx, &utiles.RestoreFullOptions{
			BackupName:  req.Filename,
			RestoreData: req.RestoreData,
			Overwrite:   req.Overwrite,
		}); rErr != nil {
			l.Errorf("还原含数据备份失败: %v", rErr)
		}
	}()
	resp.Code = 200
	resp.Msg = "success"
	resp.Data = map[string]interface{}{
		"taskID": taskID,
	}
	return resp, nil
}
