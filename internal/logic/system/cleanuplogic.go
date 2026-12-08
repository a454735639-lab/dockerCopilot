package system

import (
	"context"
	"fmt"

	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/types"
	"github.com/onlyLTY/dockerCopilot/internal/utiles"
	"github.com/zeromicro/go-zero/core/logx"
)

type CleanupLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCleanupLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CleanupLogic {
	return &CleanupLogic{Logger: logx.WithContext(ctx), ctx: ctx, svcCtx: svcCtx}
}

// Scan 空间体检扫描，返回分级报告
func (l *CleanupLogic) Scan(req *types.CleanupScanReq) (resp *types.Resp, err error) {
	// 校验 categories（可选，缺省=全部）
	cats := make([]utiles.CleanupCategory, 0, len(req.Categories))
	if len(req.Categories) > 0 {
		valid := map[string]bool{
			"danglingImage": true,
			"unusedImage":   true,
			"orphanVolume":  true,
			"buildCache":    true,
			"staleBackup":   true,
		}
		for _, c := range req.Categories {
			if !valid[c] {
				return &types.Resp{Code: 400, Msg: fmt.Sprintf("无效类别：%s", c), Data: map[string]string{}}, nil
			}
			cats = append(cats, utiles.CleanupCategory(c))
		}
	}

	report, scanErr := utiles.CleanupScan(l.svcCtx, &utiles.CleanupScanOptions{
		Categories: cats,
		Keep:       req.Keep,
		BackupKeep: req.BackupKeep,
	})
	if scanErr != nil {
		l.Errorf("空间体检扫描失败: %v", scanErr)
		return &types.Resp{Code: 500, Msg: "空间体检扫描失败：" + scanErr.Error(), Data: map[string]string{}}, nil
	}
	return &types.Resp{Code: 200, Msg: "success", Data: report}, nil
}

// Apply 执行空间清理
func (l *CleanupLogic) Apply(req *types.CleanupApplyReq) (resp *types.Resp, err error) {
	if len(req.IDs) == 0 {
		return &types.Resp{Code: 400, Msg: "未指定要清理的条目", Data: map[string]string{}}, nil
	}

	result, applyErr := utiles.CleanupApply(l.svcCtx, &utiles.CleanupApplyOptions{
		IDs:             req.IDs,
		AcknowledgeRisk: req.AcknowledgeRisk,
	})
	if applyErr != nil {
		l.Errorf("空间清理执行失败: %v", applyErr)
		return &types.Resp{Code: 500, Msg: "空间清理执行失败：" + applyErr.Error(), Data: map[string]string{}}, nil
	}
	return &types.Resp{Code: 200, Msg: "success", Data: result}, nil
}
