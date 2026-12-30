package playground

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/laiai/laiai-next/core/internal/pricing"
)

// SchemeParam describes a single dynamic control for a model scheme.
type SchemeParam struct {
	Key          string            `json:"key"`
	Label        string            `json:"label"`
	Type         string            `json:"type"` // radio | select | switch | number | input | slider
	Options      []any             `json:"options,omitempty"`
	Default      any               `json:"default"`
	Unit         string            `json:"unit,omitempty"`
	Hint         string            `json:"hint,omitempty"`
	Description  string            `json:"description,omitempty"`
	Min          *float64          `json:"min,omitempty"`
	Max          *float64          `json:"max,omitempty"`
	Step         *float64          `json:"step,omitempty"`
	Placeholder  string            `json:"placeholder,omitempty"`
	OptionLabels map[string]string `json:"option_labels,omitempty"`
	Quick        bool              `json:"quick,omitempty"`
	DisplayStyle string            `json:"display_style,omitempty"`
	Group        string            `json:"group,omitempty"`
	HideLabel    bool              `json:"hide_label,omitempty"`
	Required     *bool             `json:"required,omitempty"`
}

// ImageSpecialSection toggles aspect_ratio / resolution / size controls on image models.
type ImageSpecialSection struct {
	Enabled   bool     `json:"enabled"`
	Key       string   `json:"key,omitempty"`
	InRequest *bool    `json:"in_request,omitempty"`
	Options   []string `json:"options,omitempty"`
	Default   string   `json:"default,omitempty"`
}

// ImageSpecialCustomPixels enables custom WxH pixel dimensions.
type ImageSpecialCustomPixels struct {
	Enabled   bool   `json:"enabled"`
	MinPixels int    `json:"min_pixels,omitempty"`
	MaxPixels int    `json:"max_pixels,omitempty"`
	MinAspect string `json:"min_aspect,omitempty"`
	MaxAspect string `json:"max_aspect,omitempty"`
	Step      int    `json:"step,omitempty"`
}

// ImageSpecialSizeSection describes size_map and custom pixels configuration.
type ImageSpecialSizeSection struct {
	Enabled   bool                         `json:"enabled"`
	Key       string                       `json:"key,omitempty"`
	InRequest *bool                        `json:"in_request,omitempty"`
	SizeMap   map[string]map[string]string `json:"size_map,omitempty"`
	Custom    *ImageSpecialCustomPixels    `json:"custom,omitempty"`
}

// ImageSpecialParamsConfig aligns with tkeapi's image_special_params contract.
type ImageSpecialParamsConfig struct {
	Enabled     bool                     `json:"enabled"`
	SmartSize   string                   `json:"smart_size,omitempty"`
	Required    *bool                    `json:"required,omitempty"`
	AspectRatio *ImageSpecialSection     `json:"aspect_ratio,omitempty"`
	ImageSize   *ImageSpecialSizeSection `json:"image_size,omitempty"`
	Resolution  *ImageSpecialSection     `json:"resolution,omitempty"`
}

// VoiceLibraryConfig configures built-in voice libraries on TTS models.
type VoiceLibraryConfig struct {
	Enabled   bool     `json:"enabled"`
	Catalog   string   `json:"catalog,omitempty"`
	Default   string   `json:"default,omitempty"`
	Allowlist []string `json:"allowlist,omitempty"`
}

// Scheme defines a reusable generation parameter schema.
type Scheme struct {
	ID                 string                    `json:"id"`
	Name               string                    `json:"name"`
	Type               string                    `json:"type"` // image | video | audio | chat | video_enhance
	IsSystem           bool                      `json:"is_system,omitempty"`
	Description        string                    `json:"description"`
	Endpoint           string                    `json:"endpoint"`
	PollEndpoint       string                    `json:"poll_endpoint,omitempty"`
	MaxReferenceImages int                       `json:"max_reference_images,omitempty"`
	Params             []SchemeParam             `json:"params"`
	ImageSpecialParams *ImageSpecialParamsConfig `json:"image_special_params,omitempty"`
	VoiceLibrary       *VoiceLibraryConfig       `json:"voice_library,omitempty"`
}

// ModelOverride stores admin-configured overrides for a model in Playground 2026.
type ModelOverride struct {
	Enabled               *bool                     `json:"enabled,omitempty"`
	SchemeID              string                    `json:"scheme_id,omitempty"`
	SortOrder             *int                      `json:"sort_order,omitempty"`
	IsDefault             bool                      `json:"is_default,omitempty"`
	FeatureKeys           []string                  `json:"feature_keys,omitempty"`
	PromptOptimizeEnabled *bool                     `json:"prompt_optimize_enabled,omitempty"`
	ImageSpecialParams    *ImageSpecialParamsConfig `json:"image_special_params,omitempty"`
	VoiceLibrary          *VoiceLibraryConfig       `json:"voice_library,omitempty"`
}

// ErrorMapping maps raw upstream error substrings to user-friendly Chinese messages.
type ErrorMapping struct {
	Pattern string `json:"pattern"`
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

// PromptOptimizeConfig configures the Playground 2026 prompt optimization helper.
type PromptOptimizeConfig struct {
	Enabled      bool   `json:"enabled"`
	ModelID      string `json:"model_id"`
	SystemPrompt string `json:"system_prompt"`
}

// UserNavModule controls visibility and Chinese label of sidebar modules.
type UserNavModule struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
	Title   string `json:"title"`
}

// PromptPreset represents a quick prompt chip on the Playground Home view.
type PromptPreset struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Prompt   string `json:"prompt"`
	Modality string `json:"modality"` // image | video | audio | chat
}

// PlaygroundModelView is the frontend-ready model card returned by /public-config.
type PlaygroundModelView struct {
	ID                    uint64                    `json:"id"`
	Mid                   string                    `json:"mid"`
	Name                  string                    `json:"name"`
	ModelID               string                    `json:"model_id"`
	Description           string                    `json:"description"`
	TypeName              string                    `json:"type_name"`
	ProviderID            uint64                    `json:"provider_id"`
	ProviderName          string                    `json:"provider_name"`
	SchemeID              string                    `json:"scheme_id"`
	SchemeName            string                    `json:"scheme_name"`
	SchemeType            string                    `json:"scheme_type"`
	MaxReferenceImages    int                       `json:"max_reference_images,omitempty"`
	Endpoint              string                    `json:"endpoint"`
	PollEndpoint          string                    `json:"poll_endpoint,omitempty"`
	Params                []SchemeParam             `json:"params"`
	GlobalDiscount        float64                   `json:"global_discount"`
	GlobalDiscountEnabled int8                      `json:"global_discount_enabled"`
	SortOrder             int                       `json:"sort_order"`
	FeatureKeys           []string                  `json:"feature_keys"`
	IsDefault             bool                      `json:"is_default"`
	ImageSpecialParams    *ImageSpecialParamsConfig `json:"image_special_params,omitempty"`
	VoiceLibrary          *VoiceLibraryConfig       `json:"voice_library,omitempty"`
	PromptOptimize        *bool                     `json:"prompt_optimize_enabled,omitempty"`
}

func f64p(v float64) *float64 { return &v }
func boolp(v bool) *bool      { return &v }

// DefaultUserNavModules returns M2 sidebar navigation module defaults.
func DefaultUserNavModules() []UserNavModule {
	return []UserNavModule{
		{ID: "home", Enabled: true, Title: "首页"},
		{ID: "image", Enabled: true, Title: "图片"},
		{ID: "video", Enabled: true, Title: "视频"},
		{ID: "video_enhance", Enabled: true, Title: "AI Super超画质"},
		{ID: "audio", Enabled: true, Title: "音频"},
		{ID: "chat", Enabled: true, Title: "文本（LLM）"},
		{ID: "image_edit", Enabled: true, Title: "图片编辑"},
		{ID: "skills", Enabled: true, Title: "Skills 技能"},
		{ID: "workflow", Enabled: true, Title: "工作流"},
	}
}

// DefaultErrorMappings returns friendly Chinese translations for common upstream failures.
func DefaultErrorMappings() []ErrorMapping {
	return []ErrorMapping{
		{Pattern: "insufficient_quota", Code: "insufficient_balance", Message: "账户余额或额度不足，请前往钱包充值后重试。"},
		{Pattern: "insufficient balance", Code: "insufficient_balance", Message: "账户余额不足，请前往钱包充值后重试。"},
		{Pattern: "rate_limit", Code: "rate_limit", Message: "当前请求频率过高，请稍等几秒后重试。"},
		{Pattern: "too many requests", Code: "rate_limit", Message: "触发并发限流，请稍后再试。"},
		{Pattern: "content_filter", Code: "content_policy", Message: "提示词或参考素材未通过内容安全审核，请调整描述后重试。"},
		{Pattern: "sensitive", Code: "content_policy", Message: "内容触发敏感词策略，请修改后重试。"},
		{Pattern: "timeout", Code: "timeout", Message: "上游模型响应超时，请稍后重试或适当降低输出规格。"},
		{Pattern: "model_not_found", Code: "model_unavailable", Message: "所选模型暂不可用，请切换其他模型重试。"},
		{Pattern: "not available", Code: "model_unavailable", Message: "当前模型通道暂不可用，请稍后或切换模型重试。"},
		{Pattern: "invalid_image_url", Code: "invalid_media", Message: "参考图片地址无效或无法访问，请重新上传后再试。"},
		{Pattern: "invalid api key", Code: "invalid_api_key", Message: "上游渠道 API 密钥无效或未配置，请联系管理员检查渠道配置。"},
		{Pattern: "unauthorized", Code: "invalid_api_key", Message: "上游渠道鉴权失败，请联系管理员检查渠道密钥配置。"},
	}
}

// DefaultPromptOptimizeConfig returns the default prompt optimization configuration.
func DefaultPromptOptimizeConfig() PromptOptimizeConfig {
	return PromptOptimizeConfig{
		Enabled:      true,
		ModelID:      "",
		SystemPrompt: "你是专业的 AI 多模态提示词优化师。请把用户简短或口语化的需求改写为画面具体、光影质感清晰、构图明确、可直接用于图像或视频生成模型的优质提示词。\n\n要求：\n- 保持用户的核心意图与语言（中文输入输出中文，英文输入输出英文）。\n- 补充合理的主体细节、环境氛围、镜头语言与画质关键词，不要堆砌空洞形容词。\n- 只输出优化后的提示词正文，不要输出解释、前缀或引号。",
	}
}

// DefaultPromptPresets returns curated quick prompt chips for the Home composer.
func DefaultPromptPresets() []PromptPreset {
	return []PromptPreset{
		{ID: "p1", Label: "大理石产品照", Modality: "image", Prompt: "极简北欧风格白色大理石台面上的琥珀色玻璃香水瓶，清晨自然斜射光，柔和焦外，商业静物摄影，8K高清质感"},
		{ID: "p2", Label: "电影感人像", Modality: "image", Prompt: "雨夜东京霓虹街头撑透明雨伞的年轻女性半身肖像，青橙电影色调，湿润路面反光，35mm镜头浅景深"},
		{ID: "p3", Label: "阅读角落", Modality: "image", Prompt: "阳光洒进落地窗的温暖木质阅读角落，奶油色懒人沙发，龟背竹绿植，一杯冒热气的咖啡，胶片摄影颗粒感"},
		{ID: "p4", Label: "极简几何海报", Modality: "image", Prompt: "瑞士国际主义排版风格建筑展览海报，深邃钛黑背景搭配拉丝银灰与电光蓝几何切面，干净留白"},
		{ID: "p5", Label: "微距清晨咖啡", Modality: "image", Prompt: "清晨窗边木桌上的手工陶瓷杯拿铁微距特写，绵密奶泡与细腻拉花，金色侧逆光穿透蒸汽"},
		{ID: "p6", Label: "未来建筑透视", Modality: "image", Prompt: "流线型白色参数化美术馆中庭仰视广角，天窗洒下几何光束，极简混凝土与玻璃材质，建筑摄影"},
		{ID: "p7", Label: "黄昏航拍掠过", Modality: "video", Prompt: "无人机平稳航拍一座海滨城市的黄昏，金色晚霞映照着海面与玻璃幕墙高楼，镜头缓慢向前掠过海岸线"},
		{ID: "p8", Label: "慢镜头倒咖啡", Modality: "video", Prompt: "微距慢动作镜头下，丝滑浓缩咖啡从无底手柄缓缓流入玻璃杯，琥珀色油脂层翻涌，暖调咖啡馆灯光"},
		{ID: "p9", Label: "霓虹雨夜街道", Modality: "video", Prompt: "雨夜霓虹闪烁的赛博都市街头，积水倒映流光溢彩的招牌，行人撑伞缓步穿行，电影级低机位跟拍"},
		{ID: "p10", Label: "海浪日落慢镜", Modality: "video", Prompt: "黄金时刻海边黑色火山岩上的慢动作海浪拍岸，浪花在逆光下化作金色水雾，平稳横移镜头"},
		{ID: "p11", Label: "微距咖啡萃取", Modality: "video", Prompt: "微距特写浓缩咖啡从无底手柄缓缓萃出，丝滑油脂层在暖光下泛着琥珀光泽，缓慢升格摄影"},
		{ID: "p12", Label: "新品发布", Modality: "audio", Prompt: "大家好。今天介绍我们的最新作品：新一代多模态创作平台现已上线，在一个工作台里无缝完成高清生图、电影级视频与自然语音合成。"},
		{ID: "p13", Label: "睡前故事开头", Modality: "audio", Prompt: "很久很久以前，在一座被星光与云海包围的小山谷里，住着一只总喜欢在夜晚收集回声的小狐狸。"},
		{ID: "p14", Label: "播客开场", Modality: "audio", Prompt: "欢迎收听本期的灵感电台，我是你的主播。今天我们要聊一个很有意思的话题：当工具越来越懂审美，创作者的时间该花在哪里？"},
		{ID: "p15", Label: "温暖电台旁白", Modality: "audio", Prompt: "欢迎来到今晚的夜间电台。放下白天的忙碌，让我们在轻柔的雨声里，聊聊关于灵感与创造的故事。"},
	}
}

// OfficialSchemes17 returns the 17 official generation schemes aligned with tkeapi,
// plus the auxiliary chat, transcription and media tool schemes.
func OfficialSchemes17() []Scheme {
	ratiosImage := []string{"smart", "1:1", "4:3", "3:4", "16:9", "9:16", "3:2", "2:3", "21:9"}
	ratiosVideo := []any{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16", "adaptive"}

	seedreamSpecial := &ImageSpecialParamsConfig{
		Enabled: true,
		AspectRatio: &ImageSpecialSection{
			Enabled:   true,
			Key:       "ratio",
			InRequest: boolp(false),
			Options:   ratiosImage,
			Default:   "smart",
		},
		Resolution: &ImageSpecialSection{
			Enabled:   true,
			Key:       "resolution",
			InRequest: boolp(false),
			Options:   []string{"1K", "1.5K", "2K", "4K"},
			Default:   "1.5K",
		},
		ImageSize: &ImageSpecialSizeSection{
			Enabled:   true,
			Key:       "size",
			InRequest: boolp(true),
			SizeMap: map[string]map[string]string{
				"1K":   {"1:1": "1024x1024", "4:3": "1152x864", "3:4": "864x1152", "16:9": "1312x736", "9:16": "736x1312", "3:2": "1248x832", "2:3": "832x1248", "21:9": "1568x672"},
				"1.5K": {"1:1": "1536x1536", "4:3": "1728x1296", "3:4": "1296x1728", "16:9": "1920x1088", "9:16": "1088x1920", "3:2": "1872x1248", "2:3": "1248x1872", "21:9": "2352x1008"},
				"2K":   {"1:1": "2048x2048", "4:3": "2304x1728", "3:4": "1728x2304", "16:9": "2848x1600", "9:16": "1600x2848", "3:2": "2496x1664", "2:3": "1664x2496", "21:9": "3136x1344"},
				"4K":   {"1:1": "4096x4096", "4:3": "4704x3520", "3:4": "3520x4704", "16:9": "4096x2304", "9:16": "2304x4096", "3:2": "3744x2496", "2:3": "2496x3744", "21:9": "4704x2016"},
			},
			Custom: &ImageSpecialCustomPixels{
				Enabled:   true,
				MinPixels: 262144,
				MaxPixels: 16777216,
				MinAspect: "1:4",
				MaxAspect: "4:1",
				Step:      16,
			},
		},
	}

	return []Scheme{
		// 1-4: Seedream series
		{
			ID:                 "seedream_5_5",
			Name:               "Seedream 5.5 图片生成方案",
			Type:               "image",
			IsSystem:           true,
			Description:        "高清多比例图片生成，支持参考图编辑、背景透明与自动拆分图层",
			Endpoint:           "/v1/images/generations",
			MaxReferenceImages: 8,
			ImageSpecialParams: seedreamSpecial,
			Params: []SchemeParam{
				{Key: "watermark", Label: "水印", Type: "switch", Default: false, Group: "更多选项"},
				{Key: "output_format", Label: "输出格式", Type: "radio", Options: []any{"png", "jpeg"}, OptionLabels: map[string]string{"png": "PNG", "jpeg": "JPEG"}, Default: "png", Group: "更多选项"},
				{Key: "background", Label: "背景", Type: "radio", Options: []any{"opaque", "transparent"}, OptionLabels: map[string]string{"opaque": "不透明", "transparent": "透明"}, Default: "opaque", Group: "更多选项"},
				{Key: "auto_split_layers", Label: "自动拆分图层", Type: "switch", Default: false, Description: "把参考图拆成底图 + 透明图层；提示词可空", Group: "更多选项"},
				{Key: "prompt_extend", Label: "提示词优化", Type: "radio", Options: []any{"standard", "fast"}, OptionLabels: map[string]string{"standard": "标准", "fast": "快速"}, Default: "standard", Group: "更多选项"},
			},
		},
		{
			ID:                 "seedream_5_0",
			Name:               "Seedream 5.0 图片生成方案",
			Type:               "image",
			IsSystem:           true,
			Description:        "高质量 AI 图片生成，默认 1.5K 分辨率，支持参考图编辑、背景透明与自动拆分图层",
			Endpoint:           "/v1/images/generations",
			MaxReferenceImages: 6,
			ImageSpecialParams: seedreamSpecial,
			Params: []SchemeParam{
				{Key: "watermark", Label: "水印", Type: "switch", Default: false, Group: "更多选项"},
				{Key: "output_format", Label: "输出格式", Type: "radio", Options: []any{"png", "jpeg"}, OptionLabels: map[string]string{"png": "PNG", "jpeg": "JPEG"}, Default: "png", Required: boolp(false), Group: "更多选项"},
				{Key: "background", Label: "背景", Type: "radio", Options: []any{"opaque", "transparent"}, OptionLabels: map[string]string{"opaque": "不透明", "transparent": "透明"}, Default: "opaque", Group: "更多选项"},
				{Key: "auto_split_layers", Label: "自动拆分图层", Type: "switch", Default: false, Description: "把参考图拆成底图 + 透明图层；提示词可空", Group: "更多选项"},
				{Key: "prompt_extend", Label: "提示词优化", Type: "radio", Options: []any{"standard", "fast"}, OptionLabels: map[string]string{"standard": "标准", "fast": "快速"}, Default: "standard", Required: boolp(false), Group: "更多选项"},
			},
		},
		{
			ID:                 "seedream_4_5",
			Name:               "Seedream 4.5 图片生成方案",
			Type:               "image",
			IsSystem:           true,
			Description:        "适配 doubao-seedream-4.5 模型的高清生图方案",
			Endpoint:           "/v1/images/generations",
			MaxReferenceImages: 4,
			ImageSpecialParams: seedreamSpecial,
			Params: []SchemeParam{
				{Key: "n", Label: "生成数量", Type: "select", Options: []any{1, 2, 4}, Default: 1, Unit: "张", Quick: true},
				{Key: "watermark", Label: "水印", Type: "switch", Default: false},
			},
		},
		{
			ID:                 "seedream_4_0",
			Name:               "Seedream 4.0 图片生成方案",
			Type:               "image",
			IsSystem:           true,
			Description:        "适配 doubao-seedream-4.0 模型的经典多比例生图方案",
			Endpoint:           "/v1/images/generations",
			MaxReferenceImages: 4,
			ImageSpecialParams: seedreamSpecial,
			Params: []SchemeParam{
				{Key: "n", Label: "生成数量", Type: "select", Options: []any{1, 2, 4}, Default: 1, Unit: "张", Quick: true},
				{Key: "watermark", Label: "水印", Type: "switch", Default: false},
			},
		},
		// 5-8: Other Image schemes
		{
			ID:                 "openai_image",
			Name:               "OpenAI 图片生成方案",
			Type:               "image",
			IsSystem:           true,
			Description:        "OpenAI gpt-image / DALL·E 兼容方案，支持文生图与参考图编辑",
			Endpoint:           "/v1/images/generations",
			MaxReferenceImages: 4,
			ImageSpecialParams: &ImageSpecialParamsConfig{
				Enabled:   true,
				SmartSize: "auto",
				AspectRatio: &ImageSpecialSection{
					Enabled:   true,
					Key:       "ratio",
					InRequest: boolp(false),
					Options:   []string{"smart", "1:1", "3:2", "2:3", "16:9", "9:16"},
					Default:   "smart",
				},
				ImageSize: &ImageSpecialSizeSection{
					Enabled:   true,
					Key:       "size",
					InRequest: boolp(true),
					SizeMap: map[string]map[string]string{
						"1K": {"1:1": "1024x1024", "3:2": "1536x1024", "2:3": "1024x1536", "16:9": "1792x1024", "9:16": "1024x1792"},
					},
				},
			},
			Params: []SchemeParam{
				{Key: "n", Label: "生成数量", Type: "radio", Options: []any{1, 2, 4}, Default: 1, Unit: "张", Quick: true},
				{Key: "quality", Label: "画质", Type: "radio", Options: []any{"auto", "low", "medium", "high"}, OptionLabels: map[string]string{"auto": "自动", "low": "标准", "medium": "高清", "high": "超清"}, Default: "auto", Group: "更多选项"},
				{Key: "output_format", Label: "输出格式", Type: "radio", Options: []any{"png", "jpeg", "webp"}, OptionLabels: map[string]string{"png": "PNG", "jpeg": "JPEG", "webp": "WebP"}, Default: "png", Group: "更多选项"},
			},
		},
		{
			ID:                 "gemini_flash_image",
			Name:               "Gemini 3.1 Flash 图片方案",
			Type:               "image",
			IsSystem:           true,
			Description:        "Google Gemini 多模态图像生成，支持极端比例与 4K 分辨率",
			Endpoint:           "/v1/images/generations",
			MaxReferenceImages: 14,
			ImageSpecialParams: seedreamSpecial,
			Params: []SchemeParam{
				{Key: "n", Label: "生成数量", Type: "select", Options: []any{1, 2, 4}, Default: 1, Unit: "张", Quick: true},
				{Key: "google_search", Label: "搜索增强", Type: "switch", Default: false, Group: "更多选项"},
			},
		},
		{
			ID:                 "dashscope_image",
			Name:               "阿里云万相图片方案",
			Type:               "image",
			IsSystem:           true,
			Description:        "阿里云通义万相生图方案，支持多尺寸与提示词扩写",
			Endpoint:           "/v1/images/generations",
			MaxReferenceImages: 4,
			Params: []SchemeParam{
				{Key: "size", Label: "图片尺寸", Type: "radio", Options: []any{"1280*1280", "1104*1472", "1472*1104", "960*1696", "1696*960", "2048*2048"}, Default: "1280*1280", Quick: true},
				{Key: "n", Label: "生成数量", Type: "select", Options: []any{1, 2, 3, 4}, Default: 1, Unit: "张"},
				{Key: "prompt_extend", Label: "提示词扩写", Type: "switch", Default: false},
			},
		},
		{
			ID:                 "mj_image",
			Name:               "Midjourney 图片方案",
			Type:               "image",
			IsSystem:           true,
			Description:        "Midjourney 艺术图像生成方案",
			Endpoint:           "/v1/images/generations",
			MaxReferenceImages: 4,
			Params: []SchemeParam{
				{Key: "size", Label: "画面比例", Type: "radio", Options: []any{"1:1", "4:3", "3:4", "16:9", "9:16", "3:2", "2:3"}, Default: "1:1", Quick: true},
				{Key: "n", Label: "生成数量", Type: "select", Options: []any{1, 4}, Default: 1, Unit: "张"},
			},
		},
		// 9-15: Video schemes
		{
			ID:                 "seedance2.0",
			Name:               "Seedance 2.0 全模态视频方案",
			Type:               "video",
			IsSystem:           true,
			Description:        "全模态参考/文生/图生/首尾帧/编辑/延长视频生成方案",
			Endpoint:           "/v1/video/generations",
			PollEndpoint:       "/v1/tasks/{id}",
			MaxReferenceImages: 9,
			Params: []SchemeParam{
				{Key: "ratio", Label: "画面比例", Type: "radio", Options: ratiosVideo, Default: "16:9", Required: boolp(false), Quick: true, Hint: "文生、全能参考可选固定比例。首帧/首尾帧、编辑、延长必须 adaptive"},
				{Key: "duration", Label: "视频时长", Type: "slider", Min: f64p(4), Max: f64p(30), Step: f64p(1), Default: 5, Unit: "秒", Quick: true, Hint: "文生/图生/全能参考支持 4–30 秒；编辑由模型自选时长，延长可选总时长"},
				{Key: "resolution", Label: "输出分辨率", Type: "select", Options: []any{"480p", "720p", "1080p"}, Default: "720p", Required: boolp(false), Quick: true},
				{Key: "watermark", Label: "水印", Type: "switch", Default: false},
				{Key: "return_last_frame", Label: "返回最后一帧", Type: "switch", Default: false},
				{Key: "generate_audio", Label: "生成音频", Type: "switch", Default: true, Hint: "原生有声视频"},
				{Key: "web_search", Label: "联网搜索", Type: "switch", Default: false, Hint: "仅文生视频生效"},
			},
		},
		{
			ID:                 "seedance1.5pro",
			Name:               "Seedance 1.5 Pro 视频方案",
			Type:               "video",
			IsSystem:           true,
			Description:        "支持文生视频与图生视频，可选有声与固定机位",
			Endpoint:           "/v1/video/generations",
			PollEndpoint:       "/v1/tasks/{id}",
			MaxReferenceImages: 4,
			Params: []SchemeParam{
				{Key: "duration", Label: "视频时长", Type: "select", Options: []any{-1, 5, 10, 12}, Default: 5, Unit: "秒", Quick: true},
				{Key: "ratio", Label: "画面比例", Type: "radio", Options: ratiosVideo, Default: "16:9", Quick: true},
				{Key: "resolution", Label: "输出分辨率", Type: "select", Options: []any{"480p", "720p", "1080p"}, Default: "720p", Quick: true},
				{Key: "generate_audio", Label: "生成音频", Type: "switch", Default: true},
				{Key: "camera_fixed", Label: "固定摄像头", Type: "switch", Default: false},
				{Key: "watermark", Label: "水印", Type: "switch", Default: false},
			},
		},
		{
			ID:                 "openai_video",
			Name:               "OpenAI 兼容视频方案",
			Type:               "video",
			IsSystem:           true,
			Description:        "OpenAI 兼容视频生成协议（含 Sora 等），支持文生与图生视频",
			Endpoint:           "/v1/video/generations",
			PollEndpoint:       "/v1/tasks/{id}",
			MaxReferenceImages: 4,
			Params: []SchemeParam{
				{Key: "duration", Label: "视频时长", Type: "radio", Options: []any{4, 5, 8, 10, 12, 15}, Default: 5, Unit: "秒", Quick: true},
				{Key: "ratio", Label: "画面比例", Type: "radio", Options: ratiosVideo, Default: "16:9", Quick: true},
				{Key: "resolution", Label: "输出分辨率", Type: "radio", Options: []any{"480p", "720p", "1080p"}, Default: "720p", Quick: true},
				{Key: "generate_audio", Label: "生成音频", Type: "switch", Default: false},
			},
		},
		{
			ID:                 "kling_video",
			Name:               "可灵 3.0 / 4.0 视频方案",
			Type:               "video",
			IsSystem:           true,
			Description:        "可灵官方文生/图生/Omni 多模态视频方案",
			Endpoint:           "/v1/video/generations",
			PollEndpoint:       "/v1/tasks/{id}",
			MaxReferenceImages: 4,
			Params: []SchemeParam{
				{Key: "duration", Label: "视频时长", Type: "radio", Options: []any{5, 10}, Default: 5, Unit: "秒", Quick: true},
				{Key: "ratio", Label: "画面比例", Type: "radio", Options: []any{"16:9", "9:16", "1:1"}, Default: "16:9", Quick: true},
				{Key: "resolution", Label: "输出分辨率", Type: "radio", Options: []any{"720p", "1080p"}, Default: "720p", Quick: true},
				{Key: "generate_audio", Label: "生成音频", Type: "switch", Default: false},
			},
		},
		{
			ID:                 "vidu_video",
			Name:               "Vidu Q3 / Q4 视频方案",
			Type:               "video",
			IsSystem:           true,
			Description:        "Vidu 文生/图生/首尾帧/参考生视频方案",
			Endpoint:           "/v1/video/generations",
			PollEndpoint:       "/v1/tasks/{id}",
			MaxReferenceImages: 7,
			Params: []SchemeParam{
				{Key: "duration", Label: "视频时长", Type: "radio", Options: []any{4, 5, 8}, Default: 5, Unit: "秒", Quick: true},
				{Key: "ratio", Label: "画面比例", Type: "radio", Options: []any{"16:9", "9:16", "1:1"}, Default: "16:9", Quick: true},
				{Key: "resolution", Label: "输出分辨率", Type: "radio", Options: []any{"540p", "720p", "1080p"}, Default: "720p", Quick: true},
			},
		},
		{
			ID:                 "dashscope_video",
			Name:               "阿里云万相视频方案",
			Type:               "video",
			IsSystem:           true,
			Description:        "阿里云 DashScope 通义万相视频生成方案",
			Endpoint:           "/v1/video/generations",
			PollEndpoint:       "/v1/tasks/{id}",
			MaxReferenceImages: 4,
			Params: []SchemeParam{
				{Key: "duration", Label: "视频时长", Type: "radio", Options: []any{5, 10}, Default: 5, Unit: "秒", Quick: true},
				{Key: "ratio", Label: "画面比例", Type: "radio", Options: []any{"16:9", "9:16", "1:1", "4:3", "3:4"}, Default: "16:9", Quick: true},
				{Key: "resolution", Label: "输出分辨率", Type: "radio", Options: []any{"480p", "720p", "1080p"}, Default: "720p", Quick: true},
				{Key: "prompt_extend", Label: "提示词扩写", Type: "switch", Default: true},
			},
		},
		{
			ID:                 "minimax_video",
			Name:               "MiniMax H3 视频方案",
			Type:               "video",
			IsSystem:           true,
			Description:        "MiniMax 海螺视频生成方案，支持文生与图生运镜控制",
			Endpoint:           "/v1/video/generations",
			PollEndpoint:       "/v1/tasks/{id}",
			MaxReferenceImages: 3,
			Params: []SchemeParam{
				{Key: "duration", Label: "视频时长", Type: "radio", Options: []any{6, 10}, Default: 6, Unit: "秒", Quick: true},
				{Key: "resolution", Label: "输出分辨率", Type: "radio", Options: []any{"768p", "1080p"}, Default: "768p", Quick: true},
			},
		},
		// 16-19: Audio schemes (TTS & Audio Generation)
		{
			ID:          "doubao_tts_2",
			Name:        "Doubao 语音合成 2.0",
			Type:        "audio",
			IsSystem:    true,
			Description: "超自然中文与多语种语音合成，支持 100+ 官方音色试听",
			Endpoint:    "/v1/audio/speech",
			VoiceLibrary: &VoiceLibraryConfig{
				Enabled: true,
				Catalog: "doubao_tts_2",
				Default: "zh_female_vv_uranus_bigtts",
			},
			Params: []SchemeParam{
				{Key: "response_format", Label: "输出格式", Type: "select", Options: []any{"mp3", "wav", "pcm", "ogg_opus"}, OptionLabels: map[string]string{"mp3": "MP3", "wav": "WAV", "pcm": "PCM", "ogg_opus": "Ogg Opus"}, Default: "mp3", Quick: true},
				{Key: "sample_rate", Label: "采样率", Type: "select", Options: []any{24000, 48000}, OptionLabels: map[string]string{"24000": "24 kHz", "48000": "48 kHz"}, Default: 24000},
				{Key: "speed", Label: "语速", Type: "slider", Min: f64p(-50), Max: f64p(100), Step: f64p(1), Default: 0, Unit: "%", Hint: "语速调节（-50% ~ +100%，0 为标准语速）"},
			},
		},
		{
			ID:          "qwen_tts_3",
			Name:        "Qwen 语音合成 3.1",
			Type:        "audio",
			IsSystem:    true,
			Description: "通义千问自然语音合成 3.1 系列，支持多角色高质量播报",
			Endpoint:    "/v1/audio/speech",
			VoiceLibrary: &VoiceLibraryConfig{
				Enabled: true,
				Catalog: "qwen_tts_3",
				Default: "qwen_longanhuan_3_1",
			},
			Params: []SchemeParam{
				{Key: "response_format", Label: "输出格式", Type: "select", Options: []any{"mp3", "wav", "pcm", "ogg_opus"}, OptionLabels: map[string]string{"mp3": "MP3", "wav": "WAV", "pcm": "PCM", "ogg_opus": "Ogg Opus"}, Default: "mp3", Quick: true},
				{Key: "sample_rate", Label: "采样率", Type: "select", Options: []any{24000, 48000}, OptionLabels: map[string]string{"24000": "24 kHz", "48000": "48 kHz"}, Default: 24000},
			},
		},
		{
			ID:          "doubao_audio_1",
			Name:        "Doubao 音频生成方案",
			Type:        "audio",
			IsSystem:    true,
			Description: "支持提示词、参考图与参考音频生成音效、背景配乐与人声对白",
			Endpoint:    "/v1/audio/generations",
			VoiceLibrary: &VoiceLibraryConfig{
				Enabled: true,
				Catalog: "doubao_tts_2",
				Default: "",
			},
			Params: []SchemeParam{
				{Key: "response_format", Label: "输出格式", Type: "select", Options: []any{"mp3", "wav", "pcm"}, OptionLabels: map[string]string{"mp3": "MP3", "wav": "WAV", "pcm": "PCM"}, Default: "mp3", Quick: true},
				{Key: "sample_rate", Label: "采样率", Type: "select", Options: []any{44100, 24000, 48000}, OptionLabels: map[string]string{"44100": "44.1 kHz", "24000": "24 kHz", "48000": "48 kHz"}, Default: 44100},
				{Key: "speed", Label: "语速", Type: "slider", Min: f64p(-50), Max: f64p(100), Step: f64p(1), Default: 0},
				{Key: "volume", Label: "音量", Type: "slider", Min: f64p(-50), Max: f64p(100), Step: f64p(1), Default: 0},
				{Key: "pitch", Label: "音调", Type: "slider", Min: f64p(-12), Max: f64p(12), Step: f64p(1), Default: 0},
			},
		},
		{
			ID:          "qwen_audio_gen",
			Name:        "Qwen 音频生成方案",
			Type:        "audio",
			IsSystem:    true,
			Description: "通义千问多场景音频与音效生成方案，支持立体声输出",
			Endpoint:    "/v1/audio/generations",
			Params: []SchemeParam{
				{Key: "response_format", Label: "输出格式", Type: "select", Options: []any{"wav", "mp3", "pcm"}, OptionLabels: map[string]string{"wav": "WAV", "mp3": "MP3", "pcm": "PCM"}, Default: "wav", Required: boolp(false), Quick: true},
				{Key: "sample_rate", Label: "采样率", Type: "select", Options: []any{48000, 24000}, OptionLabels: map[string]string{"48000": "48 kHz", "24000": "24 kHz"}, Default: 48000},
				{Key: "channels", Label: "声道", Type: "select", Options: []any{1, 2}, OptionLabels: map[string]string{"1": "单声道 (1)", "2": "立体声双声道 (2)"}, Default: 2},
			},
		},
		{
			ID: "audio_transcription", Name: "语音转文字", Type: "audio", IsSystem: true,
			Endpoint: "/v1/audio/transcriptions", Params: []SchemeParam{},
		},
		{
			ID: "image_enhance", Name: "图片增强", Type: "image", IsSystem: true,
			Endpoint: "/api/v1/tools-sync/enhance-image", Params: []SchemeParam{}, MaxReferenceImages: 1,
		},
		{
			ID: "image_remove_background", Name: "移除图片背景", Type: "image", IsSystem: true,
			Endpoint: "/api/v1/tools-sync/remove-image-background", Params: []SchemeParam{}, MaxReferenceImages: 1,
		},
		{
			ID:          "chat_standard",
			Name:        "标准多轮对话方案",
			Type:        "chat",
			IsSystem:    true,
			Description: "支持流式 SSE、思考深度调节与多模态附件上传",
			Endpoint:    "/v1/chat/completions",
			Params: []SchemeParam{
				{Key: "temperature", Label: "创意度", Type: "slider", Min: f64p(0), Max: f64p(1), Step: f64p(0.05), Default: 1.0},
				{Key: "max_tokens", Label: "最大回复长度", Type: "slider", Min: f64p(256), Max: f64p(131072), Step: f64p(256), Default: 4096, Unit: "tokens"},
				{Key: "top_p", Label: "核采样", Type: "slider", Min: f64p(0.01), Max: f64p(1), Step: f64p(0.01), Default: 0.95},
			},
		},
		{
			ID:           "video_enhance",
			Name:         "AI Super 超画质方案",
			Type:         "video_enhance",
			IsSystem:     true,
			Description:  "视频画质超分辨率增强（720p/1080p/2K/4K）与智能插帧",
			Endpoint:     "/api/v1/tools/enhance-video",
			PollEndpoint: "/v1/tasks/{id}",
			Params: []SchemeParam{
				{Key: "resolution", Label: "目标分辨率", Type: "radio", Options: []any{"720p", "1080p", "2k", "4k"}, Default: "1080p", Quick: true},
				{Key: "frame_interpolation", Label: "智能插帧", Type: "switch", Default: false, Quick: true},
			},
		},
	}
}

// BuiltinSchemes returns the official scheme catalog.
func BuiltinSchemes() []Scheme {
	return OfficialSchemes17()
}

// MatchScheme chooses the best scheme for an operational model row.
func MatchScheme(modelID, typeName string, schemes []Scheme) Scheme {
	byID := make(map[string]Scheme, len(schemes))
	for _, s := range schemes {
		byID[s.ID] = s
	}
	ml := strings.ToLower(strings.TrimSpace(modelID))
	tl := strings.ToLower(strings.TrimSpace(typeName))

	// Older saved catalogs may predate transcription and media tool endpoints.
	// Never send a specialized task to chat or a generic generation endpoint.
	match := ml + " " + tl
	switch {
	case containsAny(match, "embedding", "rerank", "向量", "重排", "moderation"):
		return Scheme{}
	case containsAny(match, "whisper", "transcri", "asr", "录音转文字", "语音识别", "语音转文字", "语音转写"):
		return byID["audio_transcription"]
	case containsAny(match, "enhance-image", "image_enhance", "mediakit-img-enh", "图片增强", "图像增强"):
		return byID["image_enhance"]
	case containsAny(match, "remove-image-background", "remove_bg", "mediakit-img-bg", "背景移除", "去背景"):
		return byID["image_remove_background"]
	case containsAny(match, "vve-sd", "vve-ft", "vve-pf", "vve-gt", "enhance-video", "super-res", "超画质"):
		return byID["video_enhance"]
	}

	kind := ""
	switch {
	case strings.Contains(tl, "图") || strings.Contains(tl, "image"):
		kind = "image"
	case strings.Contains(tl, "视") || strings.Contains(tl, "video"):
		kind = "video"
	case strings.Contains(tl, "音") || strings.Contains(tl, "语音") || strings.Contains(tl, "audio") || strings.Contains(tl, "tts"):
		kind = "audio"
	case strings.Contains(tl, "聊") || strings.Contains(tl, "文本") || strings.Contains(tl, "chat"):
		kind = "chat"
	}
	if kind == "" {
		switch {
		case strings.Contains(ml, "seedream") || strings.Contains(ml, "gpt-image") || strings.Contains(ml, "dall-e") || strings.Contains(ml, "flux") || strings.Contains(ml, "mj-") || strings.Contains(ml, "midjourney") || strings.Contains(ml, "image"):
			kind = "image"
		case containsAny(ml, "seedance", "kling", "vidu", "wan", "sora", "video", "minimax-h", "artsdance", "veo", "hailuo"):
			kind = "video"
		case strings.Contains(ml, "tts") || strings.Contains(ml, "audio") || strings.Contains(ml, "speech") || strings.Contains(ml, "whisper") || strings.Contains(ml, "suno"):
			kind = "audio"
		default:
			kind = "chat"
		}
	}

	pick := func(id string) (Scheme, bool) {
		s, ok := byID[id]
		return s, ok
	}
	switch kind {
	case "image":
		switch {
		case strings.Contains(ml, "mj") || strings.Contains(ml, "midjourney"):
			if s, ok := pick("mj_image"); ok {
				return s
			}
		case strings.Contains(ml, "gemini") || strings.Contains(ml, "banana"):
			if s, ok := pick("gemini_flash_image"); ok {
				return s
			}
		case strings.Contains(ml, "gpt-image") || strings.Contains(ml, "dall-e"):
			if s, ok := pick("openai_image"); ok {
				return s
			}
		case strings.Contains(ml, "wan") || strings.Contains(ml, "qwen-image"):
			if s, ok := pick("dashscope_image"); ok {
				return s
			}
		case strings.Contains(ml, "seedream-4-0") || strings.Contains(ml, "seedream-4.0"):
			if s, ok := pick("seedream_4_0"); ok {
				return s
			}
		case strings.Contains(ml, "seedream-4-5") || strings.Contains(ml, "seedream-4.5"):
			if s, ok := pick("seedream_4_5"); ok {
				return s
			}
		case strings.Contains(ml, "seedream-5-0") || strings.Contains(ml, "seedream-5.0"):
			if s, ok := pick("seedream_5_0"); ok {
				return s
			}
		}
		if s, ok := pick("seedream_5_5"); ok {
			return s
		}
	case "video":
		switch {
		case strings.Contains(ml, "kling"):
			if s, ok := pick("kling_video"); ok {
				return s
			}
		case strings.Contains(ml, "vidu"):
			if s, ok := pick("vidu_video"); ok {
				return s
			}
		case strings.Contains(ml, "minimax"):
			if s, ok := pick("minimax_video"); ok {
				return s
			}
		case strings.Contains(ml, "wan"):
			if s, ok := pick("dashscope_video"); ok {
				return s
			}
		case strings.Contains(ml, "seedance-1") || strings.Contains(ml, "seedance-1.5"):
			if s, ok := pick("seedance1.5pro"); ok {
				return s
			}
		case strings.Contains(ml, "seedance") || strings.Contains(ml, "artsdance"):
			if s, ok := pick("seedance2.0"); ok {
				return s
			}
		}
		if s, ok := pick("openai_video"); ok {
			return s
		}
	case "audio":
		switch {
		case strings.Contains(ml, "qwen") && (strings.Contains(ml, "next") || strings.Contains(ml, "audio-gen") || strings.Contains(tl, "音频生成")):
			if s, ok := pick("qwen_audio_gen"); ok {
				return s
			}
		case strings.Contains(ml, "qwen") && (strings.Contains(ml, "tts") || strings.Contains(tl, "语音合成")):
			if s, ok := pick("qwen_tts_3"); ok {
				return s
			}
		case strings.Contains(ml, "tts") || strings.Contains(ml, "语音合成") || strings.Contains(ml, "doubao-tts") || strings.Contains(ml, "seed-tts"):
			if s, ok := pick("doubao_tts_2"); ok {
				return s
			}
		}
		if s, ok := pick("doubao_audio_1"); ok {
			return s
		}
	case "chat":
		return byID["chat_standard"]
	}
	// A removed scheme must not redirect a model into a different modality.
	return Scheme{}
}

func containsAny(value string, terms ...string) bool {
	for _, term := range terms {
		if strings.Contains(value, term) {
			return true
		}
	}
	return false
}

// BuildModelView converts a pricing.ModelRuleBinding into a frontend PlaygroundModelView.
func BuildModelView(
	b pricing.ModelRuleBinding,
	typeName, providerName string,
	schemes []Scheme,
) PlaygroundModelView {
	mv, _ := BuildModelViewWithOverride(b, typeName, providerName, schemes, nil, true)
	return mv
}

// BuildModelViewWithOverride applies an optional admin ModelOverride.
// Returns (view, false) for disabled models and models without a supported scheme.
func BuildModelViewWithOverride(
	b pricing.ModelRuleBinding,
	typeName, providerName string,
	schemes []Scheme,
	ov *ModelOverride,
	defaultPromptOpt bool,
) (PlaygroundModelView, bool) {
	if ov != nil && ov.Enabled != nil && !*ov.Enabled {
		return PlaygroundModelView{}, false
	}

	sc := MatchScheme(b.Model, typeName, schemes)
	if ov != nil && strings.TrimSpace(ov.SchemeID) != "" {
		id := strings.TrimSpace(ov.SchemeID)
		sc = Scheme{}
		for _, candidate := range schemes {
			if candidate.ID == id {
				sc = candidate
				break
			}
		}
	}

	if sc.ID == "" {
		return PlaygroundModelView{}, false
	}
	mid := cmp.Or(strings.TrimSpace(b.Mid), b.Model)
	name := cmp.Or(strings.TrimSpace(b.DisplayName), b.Model)

	features := []string{}
	if raw := strings.TrimSpace(b.FeatureAttributes); raw != "" && raw != "[]" {
		_ = json.Unmarshal([]byte(raw), &features)
	}
	if ov != nil && ov.FeatureKeys != nil {
		features = ov.FeatureKeys
	}
	if features == nil {
		features = []string{}
	}

	disc := 1.0
	if b.GlobalDiscountEnabled == 1 && b.GlobalDiscount.IsPositive() {
		disc, _ = b.GlobalDiscount.Float64()
	}

	params := sc.Params
	if params == nil {
		params = []SchemeParam{}
	}

	sortOrder := b.SortOrder
	if ov != nil && ov.SortOrder != nil {
		sortOrder = *ov.SortOrder
	}
	isDefault := false
	if ov != nil {
		isDefault = ov.IsDefault
	}
	imgSpecial := sc.ImageSpecialParams
	if ov != nil && ov.ImageSpecialParams != nil {
		imgSpecial = ov.ImageSpecialParams
	}
	voiceLib := sc.VoiceLibrary
	if ov != nil && ov.VoiceLibrary != nil {
		voiceLib = ov.VoiceLibrary
	}
	promptOpt := defaultPromptOpt
	if promptOpt && ov != nil && ov.PromptOptimizeEnabled != nil {
		promptOpt = *ov.PromptOptimizeEnabled
	}

	return PlaygroundModelView{
		ID:                    b.UID,
		Mid:                   mid,
		Name:                  name,
		ModelID:               b.Model,
		Description:           strings.TrimSpace(b.Remark),
		TypeName:              cmp.Or(typeName, sc.Type),
		ProviderID:            b.ProviderID,
		ProviderName:          providerName,
		SchemeID:              sc.ID,
		SchemeName:            sc.Name,
		SchemeType:            sc.Type,
		MaxReferenceImages:    sc.MaxReferenceImages,
		Endpoint:              sc.Endpoint,
		PollEndpoint:          sc.PollEndpoint,
		Params:                params,
		GlobalDiscount:        disc,
		GlobalDiscountEnabled: b.GlobalDiscountEnabled,
		SortOrder:             sortOrder,
		FeatureKeys:           features,
		IsDefault:             isDefault,
		ImageSpecialParams:    imgSpecial,
		VoiceLibrary:          voiceLib,
		PromptOptimize:        &promptOpt,
	}, true
}
