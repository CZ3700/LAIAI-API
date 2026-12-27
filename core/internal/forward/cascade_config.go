package forward

import (
	"cmp"
	"fmt"
	"maps"
	"strconv"
	"strings"
)

var defaultCascadeResMul = map[string]float64{
	"480p":  1.5,
	"720p":  2.15,
	"1080p": 2.25,
	"2k":    2.5,
	"4k":    4.0,
}

var defaultCascadeResBase = map[string]string{
	"480p":  "480p",
	"720p":  "480p",
	"1080p": "720p",
	"2k":    "1080p",
	"4k":    "1080p",
}

func cloneLowerFloatMap(in map[string]float64) map[string]float64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]float64, len(in))
	for k, v := range in {
		out[strings.ToLower(strings.TrimSpace(k))] = v
	}
	return out
}

func cloneLowerBoolMap(in map[string]FlexBool) map[string]bool {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[strings.ToLower(strings.TrimSpace(k))] = bool(v)
	}
	return out
}

func cloneLowerStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	return out
}

func cloneLowerIntMap(in map[string]int) map[string]int {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]int, len(in))
	for k, v := range in {
		out[strings.ToLower(strings.TrimSpace(k))] = v
	}
	return out
}

// LookupResMul 返回级联超分规则在目标分辨率下的 token/用量倍率；非级联规则恒返回 1.0。
func (f *ResolvedForward) LookupResMul(targetRes string) float64 {
	if f == nil || !f.IsCascade {
		return 1.0
	}
	key := strings.ToLower(strings.TrimSpace(targetRes))
	if key == "" {
		key = "720p"
	}
	table := f.ResMul
	if len(table) == 0 {
		table = defaultCascadeResMul
	}
	if v, ok := table[key]; ok && v > 0 {
		return v
	}
	for k, v := range table {
		if strings.EqualFold(k, key) && v > 0 {
			return v
		}
	}
	if v, ok := defaultCascadeResMul[key]; ok && v > 0 {
		return v
	}
	return 1.5
}

// IsResEnhanceEnabled 判断该目标分辨率是否需要进入二阶段画质超分（480p 默认跳过 S2，720p+ 默认开启）。
func (f *ResolvedForward) IsResEnhanceEnabled(targetRes string) bool {
	if f == nil || !f.IsCascade {
		return false
	}
	key := strings.ToLower(strings.TrimSpace(targetRes))
	if key == "" {
		key = "720p"
	}
	if len(f.ResEnhanceEnabled) > 0 {
		if v, ok := f.ResEnhanceEnabled[key]; ok {
			return v
		}
		for k, v := range f.ResEnhanceEnabled {
			if strings.EqualFold(k, key) {
				return v
			}
		}
	}
	return key != "480p"
}

// CascadeResolveBase 解析一阶段提交给生成渠道的底稿分辨率（如 1080p -> 720p，720p -> 480p）。
func (f *ResolvedForward) CascadeResolveBase(targetRes string) string {
	key := strings.ToLower(strings.TrimSpace(targetRes))
	if key == "" {
		key = "720p"
	}
	if f != nil && len(f.ResBase) > 0 {
		if v, ok := f.ResBase[key]; ok && v != "" {
			return v
		}
		for k, v := range f.ResBase {
			if strings.EqualFold(k, key) && v != "" {
				return v
			}
		}
	}
	if v, ok := defaultCascadeResBase[key]; ok {
		return v
	}
	return "480p"
}

// ResolveVolcEnhanceTarget 解析二阶段火山 MediaKit 超分模式、上游路径与增强模型标识。
func (f *ResolvedForward) ResolveVolcEnhanceTarget(targetRes string) (mode, upstreamPath, model string) {
	key := strings.ToLower(strings.TrimSpace(targetRes))
	tier := "standard"
	if f != nil && len(f.ResEnhance) > 0 {
		if v, ok := f.ResEnhance[key]; ok && v != "" {
			tier = strings.ToLower(strings.TrimSpace(v))
		} else {
			for k, v := range f.ResEnhance {
				if strings.EqualFold(k, key) && v != "" {
					tier = strings.ToLower(strings.TrimSpace(v))
					break
				}
			}
		}
	}
	var overrideModel string
	if f != nil {
		overrideModel = strings.TrimSpace(f.CascadeS2Model)
	}
	switch tier {
	case "fast", "vve-ft":
		return "fast", "/api/v1/tools/enhance-video-fast", cmp.Or(overrideModel, "vve-ft")
	case "pro", "professional", "vve-pf":
		return "professional", "/api/v1/tools/enhance-video", cmp.Or(overrideModel, "vve-pf")
	case "ai", "generative", "vve-gt":
		return "generative", "/api/v1/tools/enhance-video-generative", cmp.Or(overrideModel, "vve-gt")
	default:
		return "standard", "/api/v1/tools/enhance-video", cmp.Or(overrideModel, "vve-sd")
	}
}

// DefaultCascadeResMulCopy 返回默认级联倍率表副本。
func DefaultCascadeResMulCopy() map[string]float64 {
	return maps.Clone(defaultCascadeResMul)
}

// Version 1 res_limit values are left untouched until an operator has chosen
// pixels or concurrency. The version 2 schema accepts each meaning separately.
type CascadeMigrationPreview struct {
	Version         int               `json:"version"`
	AmbiguousLimits map[string]int    `json:"ambiguous_limits,omitempty"`
	LegacyFallback  string            `json:"legacy_fallback,omitempty"`
	ShortEdgePX     map[string]int    `json:"res_short_edge_px,omitempty"`
	Concurrency     map[string]int    `json:"res_concurrency,omitempty"`
	Base            map[string]string `json:"res_base,omitempty"`
	BaseDefault     string            `json:"res_base_default,omitempty"`
	Enhance         map[string]string `json:"res_enhance,omitempty"`
	Scene           string            `json:"res_scene,omitempty"`
	Crop480p        *[4]uint32        `json:"crop_coords_480p,omitempty"`
}

func (f ResolvedForward) CascadePreview() CascadeMigrationPreview {
	view := CascadeMigrationPreview{
		Version: 1, Scene: f.ResScene, Crop480p: f.CropCoords480p,
		Base: maps.Clone(f.ResBase), Enhance: maps.Clone(f.ResEnhance),
	}
	if f.CascadeVersion == 2 {
		view.Version = 2
		view.ShortEdgePX = maps.Clone(f.ResShortEdgePX)
		view.Concurrency = maps.Clone(f.ResConcurrency)
		view.BaseDefault = f.ResBaseDefault
	} else {
		view.AmbiguousLimits = maps.Clone(f.ResLimit)
		view.LegacyFallback = f.ResLimitFallback
	}
	return view
}

func ResolutionPixels(res string) int {
	switch strings.ToLower(strings.TrimSpace(res)) {
	case "480p":
		return 480
	case "720p":
		return 720
	case "1080p":
		return 1080
	case "2k":
		return 1440
	case "4k":
		return 2160
	}
	return 0
}

// CascadeRatio is a lookup key. The original vendor spelling is preserved
// on the wire, but equivalent ratios cannot allocate separate capacity slots.
func CascadeRatio(value string) string {
	w, h, ok := strings.Cut(strings.TrimSpace(value), ":")
	x, ex := strconv.ParseUint(w, 10, 16)
	y, ey := strconv.ParseUint(h, 10, 16)
	if !ok || ex != nil || ey != nil || x == 0 || y == 0 {
		return ""
	}
	a, b := x, y
	for b != 0 {
		a, b = b, a%b
	}
	return fmt.Sprintf("%d:%d", x/a, y/a)
}

func normalizeCascadeKeys[V any](table *map[string]V) bool {
	if len(*table) == 0 {
		return true
	}
	out := make(map[string]V, len(*table))
	for key, value := range *table {
		res, raw, hasRatio := strings.Cut(strings.ToLower(strings.TrimSpace(key)), "@")
		if ResolutionPixels(res) == 0 {
			return false
		}
		res = strings.TrimSpace(res)
		if hasRatio {
			ratio := CascadeRatio(raw)
			if ratio == "" {
				return false
			}
			res += "@" + ratio
		}
		if _, exists := out[res]; exists {
			return false
		}
		out[res] = value
	}
	*table = out
	return true
}
func validateCascadeConfig(cfg *ForwardConfig) error {
	if cfg.CascadeVersion == 0 || cfg.CascadeVersion == 1 {
		if len(cfg.ResShortEdgePX) > 0 || len(cfg.ResConcurrency) > 0 || cfg.ResBaseDefault != "" {
			return fmt.Errorf("typed cascade settings require cascade_version 2")
		}
		return nil
	}
	if cfg.CascadeVersion != 2 || !cfg.IsCascade || len(cfg.ResLimit) > 0 || cfg.ResLimitFallback != "" {
		return fmt.Errorf("invalid or ambiguous cascade_version 2 settings")
	}
	if cfg.ResBaseDefault != "" && ResolutionPixels(cfg.ResBaseDefault) == 0 {
		return fmt.Errorf("invalid res_base_default")
	}
	if cfg.S2TimeoutMins > 7*24*60 {
		return fmt.Errorf("invalid s2_timeout_mins")
	}
	if !normalizeCascadeKeys(&cfg.ResShortEdgePX) || !normalizeCascadeKeys(&cfg.ResConcurrency) ||
		!normalizeCascadeKeys(&cfg.ResBase) || !normalizeCascadeKeys(&cfg.ResEnhance) ||
		!normalizeCascadeKeys(&cfg.ResEnhanceEnabled) || !normalizeCascadeKeys(&cfg.ResMul) {
		return fmt.Errorf("invalid or conflicting cascade resolution and ratio")
	}
	for _, n := range cfg.ResShortEdgePX {
		if n < 1 || n > 16384 {
			return fmt.Errorf("invalid res_short_edge_px")
		}
	}
	for _, n := range cfg.ResConcurrency {
		if n < 1 {
			return fmt.Errorf("invalid res_concurrency")
		}
	}
	for _, res := range cfg.ResBase {
		if ResolutionPixels(res) == 0 {
			return fmt.Errorf("invalid res_base")
		}
	}
	for _, mode := range cfg.ResEnhance {
		switch strings.ToLower(strings.TrimSpace(mode)) {
		case "standard", "fast", "pro", "professional", "ai", "generative", "vve-ft", "vve-sd", "vve-pf", "vve-gt":
		default:
			return fmt.Errorf("invalid res_enhance mode")
		}
	}
	for _, mul := range cfg.ResMul {
		if mul <= 0 {
			return fmt.Errorf("invalid res_mul")
		}
	}
	return nil
}

func ratioOverride[T any](table map[string]T, key, ratio string) map[string]T {
	v, ok := table[key+"@"+ratio]
	if !ok || ratio == "" {
		return table
	}
	out := maps.Clone(table)
	out[key] = v
	return out
}

// Return a per-request copy so concurrent aspect ratios cannot alter one
// another's base resolution, enhancement profile, multiplier or slot budget.
func (f ResolvedForward) CascadeFor(res, ratio string) ResolvedForward {
	if f.CascadeVersion != 2 {
		return f
	}
	ratio = CascadeRatio(ratio)
	f.ResBase = ratioOverride(f.ResBase, res, ratio)
	f.ResEnhance = ratioOverride(f.ResEnhance, res, ratio)
	f.ResEnhanceEnabled = ratioOverride(f.ResEnhanceEnabled, res, ratio)
	f.ResMul = ratioOverride(f.ResMul, res, ratio)
	f.ResConcurrency = ratioOverride(f.ResConcurrency, res, ratio)
	f.ResShortEdgePX = ratioOverride(f.ResShortEdgePX, res, ratio)
	if f.ResBase[res] == "" && f.ResBaseDefault != "" {
		f.ResBase = maps.Clone(f.ResBase)
		if f.ResBase == nil {
			f.ResBase = map[string]string{}
		}
		f.ResBase[res] = f.ResBaseDefault
	}
	return f
}
