// 音色字段清单:适配器声明"配一个音色时,哪些字段有意义、该怎么叫"。
//
// 背景:音色表单长期只有火山的形状 —— 「Speaker (火山音色 ID)」+「资源 ID」+
// 「Model(seed-tts-2.0-standard)」,而 OpenAI 只有 voice 名、Azure 只有
// voice 全名(zh-CN-XiaoxiaoNeural)。前端写死这些,新增上游就得改页面。
//
// 本文件把"音色坐标系"从后端声明出来:前端只按 KeyLabel/Placeholder 渲染,
// 按 ModelLabel 决定显不显示模型字段,按 ResourceIDLabel 决定显不显示
// 音色级资源 ID(渠道凭据里已有 resource_id 后,这个字段基本只剩历史兼容)。
package provider

// VoiceSpec 描述一个上游的"音色"长什么样。
//
// 全部字段都是渲染提示,不做校验;空字符串表示"该字段对这类上游无意义"。
type VoiceSpec struct {
	// KeyLabel 是音色标识字段的标签,如 Speaker / Voice / 音色名。
	KeyLabel string `json:"key_label"`
	// KeyPlaceholder 是标识字段的占位示例,如 S_xxx / alloy / zh-CN-XiaoxiaoNeural。
	KeyPlaceholder string `json:"key_placeholder"`
	// KeyHelp 是标识字段的说明,解释"这个值去哪儿抄"。
	KeyHelp string `json:"key_help,omitempty"`
	// ModelLabel 非空时前端才显示模型字段;空 = 这类上游不需要按音色指定模型
	// (OpenAI/Azure 的模型由渠道名承担)。
	ModelLabel string `json:"model_label,omitempty"`
	// ModelPlaceholder / ModelDefault 配合 ModelLabel 使用。
	ModelPlaceholder string `json:"model_placeholder,omitempty"`
	ModelDefault     string `json:"model_default,omitempty"`
	// ResourceIDLabel 非空时前端显示音色级资源 ID(历史火山形态)。
	// STAGE6 之后资源 ID 属于渠道凭据,这里默认留空。
	ResourceIDLabel string `json:"resource_id_label,omitempty"`
	// LanguageHint 是语言字段的占位提示,如 "zh / en / ja"。
	LanguageHint string `json:"language_hint,omitempty"`
}

// VoiceSpecer 是**可选**接口:适配器声明自己的音色字段形状。
type VoiceSpecer interface {
	VoiceSpec() VoiceSpec
}

// DefaultVoiceSpec 是未实现 VoiceSpecer 时的兜底:只要一个通用音色标识。
func DefaultVoiceSpec() VoiceSpec {
	return VoiceSpec{
		KeyLabel:       "音色标识",
		KeyPlaceholder: "上游音色 ID",
		KeyHelp:        "该适配器未声明音色字段,按通用约定填写",
		LanguageHint:   "zh / en / ja",
	}
}

// VoiceSpecFor 返回某 provider 的音色字段清单。
func VoiceSpecFor(name string) VoiceSpec {
	p, ok := Get(name)
	if !ok {
		return DefaultVoiceSpec()
	}
	s, ok := p.(VoiceSpecer)
	if !ok {
		return DefaultVoiceSpec()
	}
	spec := s.VoiceSpec()
	if spec.KeyLabel == "" {
		spec.KeyLabel = DefaultVoiceSpec().KeyLabel
	}
	return spec
}

// VoiceSpecMap 返回全部已注册 provider 的音色字段清单(管理端一次拉走)。
func VoiceSpecMap() map[string]VoiceSpec {
	names := Names()
	out := make(map[string]VoiceSpec, len(names))
	for _, n := range names {
		out[n] = VoiceSpecFor(n)
	}
	return out
}
