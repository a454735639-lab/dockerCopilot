package types

// ============================================================================
// 模板中心（M3b）请求/响应类型 —— 手写，勿放入 types.go（goctl 生成）
// ============================================================================

// TemplateSlugReq 模板详情/预检/部署的 slug 路径参数
type TemplateSlugReq struct {
	Slug string `path:"slug"`
}

// TemplateDeployPort 部署时用户指定的端口映射
type TemplateDeployPort struct {
	Container int `json:"container"`
	Host      int `json:"host"`
}

// TemplateDeployVolume 部署时用户指定的卷路径
type TemplateDeployVolume struct {
	Target string `json:"target"` // 容器内挂载点（用于匹配模板里的卷）
	Source string `json:"source"` // 用户指定的宿主机绝对路径
}

// TemplateDeployEnv 部署时用户指定的环境变量
type TemplateDeployEnv struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// TemplatePlanReq 模板预检请求
type TemplatePlanReq struct {
	Containers []TemplateDeployContainer `json:"containers"`
}

// TemplateDeployContainer 部署单个容器的用户输入
type TemplateDeployContainer struct {
	Name    string                 `json:"name"`    // 容器名（可自定义，模板默认名可被覆盖）
	Image   string                 `json:"image"`   // 镜像（可覆盖模板默认值）
	Ports   []TemplateDeployPort   `json:"ports"`   // 用户指定的宿主机端口
	Volumes []TemplateDeployVolume `json:"volumes"` // 用户指定的宿主机路径
	Env     []TemplateDeployEnv    `json:"env"`     // 用户编辑后的环境变量
}

// TemplateDeployReq 模板部署请求
type TemplateDeployReq struct {
	PlanToken string                    `json:"planToken"` // 必须来自 plan 接口
	Containers []TemplateDeployContainer `json:"containers"`
}
