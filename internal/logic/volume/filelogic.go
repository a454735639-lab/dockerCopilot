package volume

import (
	"context"
	"fmt"
	"io"

	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/types"
	"github.com/onlyLTY/dockerCopilot/internal/utiles"
	"github.com/zeromicro/go-zero/core/logx"
)

type VolumeFileLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewVolumeFileLogic(ctx context.Context, svcCtx *svc.ServiceContext) *VolumeFileLogic {
	return &VolumeFileLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// File 卷单文件下载 GET /api/volume/:name/file
// 返回 (内容读取器, 大小, 文件名, 错误)。handler 负责写响应体并关闭读取器。
func (l *VolumeFileLogic) File(req *types.VolumeFileReq) (io.ReadCloser, int64, string, error) {
	if req.Name == "" {
		return nil, 0, "", fmt.Errorf("缺少卷名称")
	}
	if req.Path == "" {
		return nil, 0, "", fmt.Errorf("缺少文件路径")
	}
	reader, size, filename, err := utiles.VolumeBrowseFile(l.svcCtx, req.Name, req.Path)
	if err != nil {
		return nil, 0, "", err
	}
	return reader, size, filename, nil
}
