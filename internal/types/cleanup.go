package types

// ============================================================================
// 空间体检（cleanup）请求类型 —— 手写，勿放入 types.go（goctl 生成）
// ============================================================================

// CleanupScanReq 空间体检扫描请求
type CleanupScanReq struct {
	Categories []string `json:"categories"` // 缺省 = 全部；可选值：danglingImage/unusedImage/orphanVolume/buildCache/staleBackup
	Keep       int      `json:"keep"`       // 每个仓库保留 tag 数，缺省 2
	BackupKeep int      `json:"backupKeep"` // 保留最近 N 份备份，缺省 5
}

// CleanupApplyReq 空间清理执行请求
type CleanupApplyReq struct {
	IDs             []string `json:"ids"`
	AcknowledgeRisk bool     `json:"acknowledgeRisk"`
}
