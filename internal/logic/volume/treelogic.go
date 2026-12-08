package volume

import (
	"context"

	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/types"
	"github.com/onlyLTY/dockerCopilot/internal/utiles"
	"github.com/zeromicro/go-zero/core/logx"
)

type VolumeTreeLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewVolumeTreeLogic(ctx context.Context, svcCtx *svc.ServiceContext) *VolumeTreeLogic {
	return &VolumeTreeLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// Tree 卷目录树 GET /api/volume/:name/tree
func (l *VolumeTreeLogic) Tree(req *types.VolumeTreeReq) (resp *types.Resp, err error) {
	resp = &types.Resp{}
	if req.Name == "" {
		resp.Code = 400
		resp.Msg = "缺少卷名称"
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	tree, err := utiles.VolumeBrowseTree(l.svcCtx, req.Name, req.Path)
	if err != nil {
		l.Errorf("卷目录树获取失败: %v", err)
		resp.Code = 400
		resp.Msg = err.Error()
		resp.Data = map[string]interface{}{}
		return resp, nil
	}
	resp.Code = 200
	resp.Msg = "success"
	resp.Data = tree
	return resp, nil
}
