// Package provider 的「配置清单」声明能力。
//
// 背景:管理端新建渠道的表单原本只有固定两项 —— "API Key" 和 "Scope"。
// 而不同上游要的维度完全不同(火山要 resource_id、Azure 要 region、
// OpenAI 兼容上游要 base_url),前端只能靠 ExecJS 猜键名、靠提示文案硬解释,
// 新增一个上游就得改一次前端。
//
// 本文件让适配器**自己**声明"我需要用户填什么、每项该怎么渲染",
// 前端只负责把 []ConfigField 画成表单,不再认识任何厂商知识。
//
// 键名约定:
//   - Key == "api_key"  → 落到 Credentials.APIKey
//   - 其它任意 Key       → 落到 Credentials.Scope[Key]
//
// 因此适配器可以自由追加 scope 维度(如 openai 的 base_url),
// 不需要动接口、不需要动前端、不需要动库表(scope 本来就是 map)。
package provider

import (
	"fmt"
	"strings"
)

// FieldType 是前端渲染提示,不是数据校验规则。
// 前端按类型选择控件;未知类型必须降级为 text(向前兼容)。
type FieldType string

const (
	FieldText   FieldType = "text"   // 普通单行文本
	FieldSecret FieldType = "secret" // 密钥:密码框 + 显示/隐藏切换,回显恒为空
	FieldURL    FieldType = "url"    // 出站地址:走 SSRF 校验,样式等宽
	FieldNumber FieldType = "number" // 数字
	FieldSelect FieldType = "select" // 枚举:只能从 Options 里选
)

// Option 是 FieldSelect 的可选值。
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// ConfigField 描述一个配置项。
//
// 只有 Key / Label / Type 是必填,其余字段留空即"不展示/不校验"。
type ConfigField struct {
	// Key 是存储键:api_key 落到 Credentials.APIKey,其余落到 Credentials.Scope[Key]。
	Key string `json:"key"`
	// Label 是表单标签,由适配器决定措辞(厂商术语,前端不懂也不需要懂)。
	Label string `json:"label"`
	// Type 决定控件;空值按 text 处理。
	Type FieldType `json:"type"`
	// Required 为 true 时,创建渠道缺这一项直接 400,不等到第一次调用才 503。
	Required bool `json:"required"`
	// Placeholder 是输入框占位提示。
	Placeholder string `json:"placeholder,omitempty"`
	// Default 是新建时预填值(编辑时以库里已有值为准)。
	Default string `json:"default,omitempty"`
	// Options 仅在 Type == select 时有意义。
	Options []Option `json:"options,omitempty"`
	// Help 是字段下方的说明文字,用于解释"这个值去哪儿抄"。
	Help string `json:"help,omitempty"`
	// Advanced 为 true 时前端折进"高级选项",默认收起(避免主流程被干扰)。
	Advanced bool `json:"advanced,omitempty"`
}

// ConfigSchemaer 是**可选**接口:适配器借此声明自己需要的配置项。
//
// 不实现的 provider 回退到 DefaultConfigSchema()(api_key + scope.resource_id),
// 保证旧适配器与第三方自建适配器不会因为这条新接口而编译失败或不可用。
type ConfigSchemaer interface {
	ConfigSchema() []ConfigField
}

// DefaultConfigSchema 是不实现 ConfigSchemaer 时的兜底清单:
// 一个 API Key + 一个泛化 Scope(历史字段 resource_id)。
func DefaultConfigSchema() []ConfigField {
	return []ConfigField{
		{
			Key:         "api_key",
			Label:       "API Key",
			Type:        FieldSecret,
			Required:    true,
			Placeholder: "上游 API Key",
			Help:        "该适配器未声明配置清单,按通用约定填写",
		},
		{
			Key:         "resource_id",
			Label:       "Scope / 资源 ID",
			Type:        FieldText,
			Placeholder: "上游要求的路由维度(可选)",
			Help:        "该适配器未声明配置清单,值原样存入 scope.resource_id",
			Advanced:    true,
		},
	}
}

// SchemaFor 返回某 provider 的配置清单;provider 未注册或未实现接口时返回默认清单。
func SchemaFor(name string) []ConfigField {
	p, ok := Get(name)
	if !ok {
		return DefaultConfigSchema()
	}
	s, ok := p.(ConfigSchemaer)
	if !ok {
		return DefaultConfigSchema()
	}
	fields := s.ConfigSchema()
	if len(fields) == 0 {
		return DefaultConfigSchema()
	}
	for i := range fields {
		if fields[i].Type == "" {
			fields[i].Type = FieldText
		}
	}
	return fields
}

// SchemaMap 返回全部已注册 provider 的配置清单(管理端一次性拉走,避免前端
// 每换一次 provider 就发一次请求)。
func SchemaMap() map[string][]ConfigField {
	names := Names()
	out := make(map[string][]ConfigField, len(names))
	for _, n := range names {
		out[n] = SchemaFor(n)
	}
	return out
}

// FieldValue 取某个配置项在凭据里的当前值。
func FieldValue(creds Credentials, key string) string {
	if key == "api_key" {
		return creds.APIKey
	}
	return creds.Scope[key]
}

// ApplyField 把某个配置项写进凭据(空值写入空串,由调用方决定是否清理)。
func ApplyField(creds *Credentials, key, value string) {
	if key == "api_key" {
		creds.APIKey = value
		return
	}
	if creds.Scope == nil {
		creds.Scope = make(map[string]string)
	}
	creds.Scope[key] = value
}

// MissingConfigError 表示某个必填配置项缺失。
// 用具体类型而不是 fmt.Errorf 字符串,便于上层映射成 400 missing_config 错误码。
type MissingConfigError struct {
	Key   string
	Label string
}

func (e *MissingConfigError) Error() string {
	return fmt.Sprintf("缺少必填配置项 %q(%s)", e.Key, e.Label)
}

// ValidateConfig 按 schema 校验必填项,返回第一个缺失项的友好错误。
//
// 调用时机:normalize 之后(否则 azure 的 resource_id→region 搬运还没发生,
// 会误报缺 region)。
func ValidateConfig(name string, creds Credentials) error {
	for _, f := range SchemaFor(name) {
		if !f.Required {
			continue
		}
		if strings.TrimSpace(FieldValue(creds, f.Key)) == "" {
			return &MissingConfigError{Key: f.Key, Label: f.Label}
		}
	}
	return nil
}

// PruneUnknown 丢弃 schema 之外的 scope 键,避免前端传脏数据进库。
//
// 只对声明了 ConfigSchemaer 的 provider 生效:未声明清单的适配器保持
// 原样透传(它们可能依赖历史键,清掉会破坏兼容)。
func PruneUnknown(name string, creds Credentials) Credentials {
	p, ok := Get(name)
	if !ok {
		return creds
	}
	if _, ok := p.(ConfigSchemaer); !ok {
		return creds
	}
	allowed := map[string]bool{"api_key": true}
	for _, f := range SchemaFor(name) {
		allowed[f.Key] = true
	}
	if len(creds.Scope) == 0 {
		return creds
	}
	kept := make(map[string]string, len(creds.Scope))
	for k, v := range creds.Scope {
		if allowed[k] {
			kept[k] = v
		}
	}
	creds.Scope = kept
	return creds
}
