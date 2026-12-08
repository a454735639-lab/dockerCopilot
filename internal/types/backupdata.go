package types

// ============================================================================
// 备份含数据卷（M2）请求类型 —— 手写，勿放入 types.go（goctl 生成）
// ============================================================================

// BackupFullReq 创建含数据卷的全量备份请求
type BackupFullReq struct {
	ID                string   `json:"id"`                // 容器 ID
	Exclude           []string `json:"exclude"`           // 排除规则（** 通配符），可空
	PauseDuringBackup bool     `json:"pauseDuringBackup"` // 备份期间暂停容器，默认 false
}

// ContainerBackupVolumesReq 列出容器可备份挂载点请求
type ContainerBackupVolumesReq struct {
	Id string `path:"id"`
}

// ContainerRestoreDataReq 含数据卷还原请求（目录形态备份）
type ContainerRestoreDataReq struct {
	Filename    string `json:"filename"`    // 备份目录名 <container>-<ts>
	RestoreData bool   `json:"restoreData"` // 是否还原数据卷，默认 false（仅重建容器）
	Overwrite   bool   `json:"overwrite"`   // 是否覆盖原路径数据，默认 false（解包到 <原路径>-restored-<ts>）
}
