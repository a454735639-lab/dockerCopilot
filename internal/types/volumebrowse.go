package types

// ============================================================================
// 卷内容浏览（M3a）请求类型 —— 手写，勿放入 types.go（goctl 生成）
// ============================================================================

// VolumeTreeReq 卷目录树请求 GET /api/volume/:name/tree
type VolumeTreeReq struct {
	Name string `path:"name"`
	Path string `form:"path,optional"` // 相对卷根目录的路径，缺省 /
}

// VolumeFileReq 卷单文件下载请求 GET /api/volume/:name/file
type VolumeFileReq struct {
	Name string `path:"name"`
	Path string `form:"path"` // 相对卷根目录的文件路径
}
