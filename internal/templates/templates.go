package templates

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"sync"
)

// Package templates 加载并缓存模板清单与详情。
// 模板目录在仓库根 templates/，由 main 包 embed 后通过 SetFS 注入。
// 这样做是因为 Go embed 只能引用同目录及子目录的文件。

// TemplateEntry 模板清单条目（index.json 里的列表项）
type TemplateEntry struct {
	Slug            string `json:"slug"`
	Name            string `json:"name"`
	Category        string `json:"category"`
	Verified        bool   `json:"verified"`
	VerifiedVersion string `json:"verifiedVersion,omitempty"`
	Description     string `json:"description"`
}

// TemplateIndex index.json 的完整结构
type TemplateIndex struct {
	UpdatedAt string          `json:"updatedAt"`
	Templates []TemplateEntry `json:"templates"`
}

// TemplatePort 模板中的端口定义
type TemplatePort struct {
	Container int    `json:"container"`
	Host      int    `json:"host"`
	Required  bool   `json:"required"`
	Label     string `json:"label,omitempty"`
}

// TemplateVolume 模板中的卷定义
type TemplateVolume struct {
	Source string `json:"source"` // ./data 相对路径或绝对路径
	Target string `json:"target"` // 容器内挂载点
	Label  string `json:"label,omitempty"`
}

// TemplateEnv 模板中的环境变量定义
type TemplateEnv struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	Editable bool   `json:"editable"`
	Label    string `json:"label,omitempty"`
}

// TemplateContainer 模板中的单个容器定义
type TemplateContainer struct {
	Name    string           `json:"name"`
	Image   string           `json:"image"`
	Restart string           `json:"restart"`
	Ports   []TemplatePort   `json:"ports,omitempty"`
	Volumes []TemplateVolume `json:"volumes,omitempty"`
	Env     []TemplateEnv    `json:"env,omitempty"`
}

// Template 完整模板结构（template.json）
type Template struct {
	Slug            string              `json:"slug"`
	Name            string              `json:"name"`
	Category        string              `json:"category"`
	Verified        bool                `json:"verified"`
	VerifiedVersion string              `json:"verifiedVersion,omitempty"`
	Description     string              `json:"description"`
	Containers      []TemplateContainer `json:"containers"`
}

var (
	mu      sync.RWMutex
	index   *TemplateIndex
	details map[string]*Template
)

// SetFS 解析嵌入的模板 FS 并缓存，启动时调用一次。
// fsys 指向仓库根（即包含 templates/ 子目录的 FS）。
func SetFS(fsys fs.FS) error {
	if fsys == nil {
		return fmt.Errorf("fsys 不能为 nil")
	}
	idxData, err := fs.ReadFile(fsys, "templates/index.json")
	if err != nil {
		return fmt.Errorf("读取 templates/index.json 失败: %w", err)
	}
	idx := &TemplateIndex{}
	if err := json.Unmarshal(idxData, idx); err != nil {
		return fmt.Errorf("解析 index.json 失败: %w", err)
	}
	dtl := make(map[string]*Template)
	for _, entry := range idx.Templates {
		path := "templates/" + entry.Slug + "/template.json"
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return fmt.Errorf("读取 %s 失败: %w", path, err)
		}
		tpl := &Template{}
		if err := json.Unmarshal(data, tpl); err != nil {
			return fmt.Errorf("解析 %s 失败: %w", path, err)
		}
		dtl[tpl.Slug] = tpl
	}
	mu.Lock()
	defer mu.Unlock()
	index = idx
	details = dtl
	return nil
}

// List 返回模板索引；未加载时返回 nil。
func List() *TemplateIndex {
	mu.RLock()
	defer mu.RUnlock()
	return index
}

// GetBySlug 从缓存中取模板详情；未加载时返回 nil。
func GetBySlug(slug string) *Template {
	mu.RLock()
	defer mu.RUnlock()
	if details == nil {
		return nil
	}
	return details[slug]
}
