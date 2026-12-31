package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
	"github.com/shopspring/decimal"
)

const (
	marketplaceFormatAuto        = "auto"
	marketplaceFormatMarketplace = "marketplace"
	marketplaceFormatNewAPI      = "newapi"
)

var (
	defaultNewAPIQuotaPerUnit = decimal.NewFromInt(500_000)
	decOneThousand            = decimal.NewFromInt(1_000)
	decOneMillion             = decimal.NewFromInt(1_000_000)
)

// newAPIPricingResponse strictly models only base prices, tiered pricing expressions, and vendors.
// Group pricing fields (group_ratio, usable_group, enable_groups, auto_groups, billing_plugin_variants) are intentionally excluded.
type newAPIPricingResponse struct {
	Success bool                  `json:"success"`
	Data    []newAPIPricingModel  `json:"data"`
	Vendors []newAPIPricingVendor `json:"vendors"`
}

type newAPIPricingVendor struct {
	ID   upstreamVendorID `json:"id"`
	Name string           `json:"name"`
	Icon string           `json:"icon"`
}

type newAPIPricingModel struct {
	ModelName              string           `json:"model_name"`
	QuotaType              int              `json:"quota_type"`
	ModelRatio             decimal.Decimal  `json:"model_ratio"`
	ModelPrice             decimal.Decimal  `json:"model_price"`
	CompletionRatio        decimal.Decimal  `json:"completion_ratio"`
	CacheRatio             decimal.Decimal  `json:"cache_ratio"`
	CreateCacheRatio       decimal.Decimal  `json:"create_cache_ratio"`
	ImageRatio             decimal.Decimal  `json:"image_ratio"`
	SupportedEndpointTypes []string         `json:"supported_endpoint_types"`
	VendorID               upstreamVendorID `json:"vendor_id"`
	OwnerBy                string           `json:"owner_by"`
	Description            string           `json:"description"`
	Tags                   json.RawMessage  `json:"tags"`
	BillingMode            string           `json:"billing_mode"`
	BillingExpr            string           `json:"billing_expr"`
}

type parsedExprTier struct {
	Name            string
	MaxPromptTokens decimal.Decimal // K tokens; <= 0 denotes unlimited upper tier
	Rates           map[string]decimal.Decimal
}

func normalizeSyncSourceFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case marketplaceFormatMarketplace, "laiai", "tkeapi":
		return marketplaceFormatMarketplace
	case marketplaceFormatNewAPI, "oneapi", "pricing":
		return marketplaceFormatNewAPI
	default:
		return marketplaceFormatAuto
	}
}

func urlPathHintsNewAPI(rawSourceURL string) bool {
	trimmed := strings.TrimSpace(rawSourceURL)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, "/pricing") || strings.Contains(lower, "/api/pricing")
}

func parseNewAPIStatusQuotaPerUnit(raw []byte) (decimal.Decimal, bool) {
	var body struct {
		QuotaPerUnit decimal.Decimal `json:"quota_per_unit"`
		Data         *struct {
			QuotaPerUnit decimal.Decimal `json:"quota_per_unit"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return decimal.Zero, false
	}
	if body.QuotaPerUnit.IsPositive() {
		return body.QuotaPerUnit, true
	}
	if body.Data != nil && body.Data.QuotaPerUnit.IsPositive() {
		return body.Data.QuotaPerUnit, true
	}
	return decimal.Zero, false
}

func (s *Server) fetchNewAPIQuotaPerUnit(ctx context.Context, cl *http.Client, origin string) decimal.Decimal {
	statusCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, code, err := s.fetchHTTPBytes(statusCtx, cl, origin+"/api/status", "application/json", 2<<20)
	if err != nil || code < 200 || code >= 300 {
		return defaultNewAPIQuotaPerUnit
	}
	if q, ok := parseNewAPIStatusQuotaPerUnit(raw); ok {
		return q
	}
	return defaultNewAPIQuotaPerUnit
}

// normalizeNewAPIIconSlug converts NewAPI Lobe-style icon identifiers (e.g. "Claude.Color") into local SVG slugs.
func normalizeNewAPIIconSlug(rawIcon, vendorName, modelName string) string {
	trimmed := strings.TrimSpace(rawIcon)
	for _, suf := range []string{".Color", ".color", ".Mono", ".mono", ".Dark", ".dark", ".Light", ".light"} {
		trimmed = strings.TrimSuffix(trimmed, suf)
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case "claude", "anthropic":
		return "claude"
	case "gemini", "google", "vertexai":
		return "gemini"
	case "doubao", "bytedance", "volcengine":
		return "doubao"
	case "zhipu", "glm", "zai":
		return "zai"
	case "qwen", "aliyun", "alibabacloud":
		return "qwen"
	case "spark", "iflytek":
		return "spark"
	case "moonshot", "kimi":
		return "kimi"
	case "openai":
		return "openai"
	case "deepseek":
		return "deepseek"
	}
	if slug := safeIconSlug(lower); slug != "" {
		return slug
	}
	combined := strings.ToLower(vendorName + " " + modelName)
	switch {
	case strings.Contains(combined, "claude") || strings.Contains(combined, "anthropic"):
		return "claude"
	case strings.Contains(combined, "gemini") || strings.Contains(combined, "google") || strings.Contains(combined, "veo"):
		return "gemini"
	case strings.Contains(combined, "openai") || strings.Contains(combined, "gpt-") || strings.HasPrefix(strings.ToLower(modelName), "o1") || strings.HasPrefix(strings.ToLower(modelName), "o3") || strings.HasPrefix(strings.ToLower(modelName), "o4"):
		return "openai"
	case strings.Contains(combined, "deepseek"):
		return "deepseek"
	case strings.Contains(combined, "doubao") || strings.Contains(combined, "seedance") || strings.Contains(combined, "字节") || strings.Contains(combined, "火山"):
		return "doubao"
	case strings.Contains(combined, "qwen") || strings.Contains(combined, "阿里"):
		return "qwen"
	case strings.Contains(combined, "zhipu") || strings.Contains(combined, "glm") || strings.Contains(combined, "智谱"):
		return "zai"
	case strings.Contains(combined, "kimi") || strings.Contains(combined, "moonshot"):
		return "kimi"
	case strings.Contains(combined, "spark") || strings.Contains(combined, "讯飞"):
		return "spark"
	}
	return ""
}

func isClaudeModelOrVendor(modelName, vendorName string) bool {
	combined := strings.ToLower(modelName + " " + vendorName)
	return strings.Contains(combined, "claude") || strings.Contains(combined, "anthropic")
}

func stripOuterParens(s string) string {
	s = strings.TrimSpace(s)
	for len(s) >= 2 && s[0] == '(' && s[len(s)-1] == ')' {
		depth := 0
		inQuote := byte(0)
		balanced := true
		for i := 0; i < len(s); i++ {
			ch := s[i]
			if inQuote != 0 {
				if ch == '\\' {
					i++
					continue
				}
				if ch == inQuote {
					inQuote = 0
				}
				continue
			}
			if ch == '"' || ch == '\'' {
				inQuote = ch
				continue
			}
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
				if depth == 0 && i < len(s)-1 {
					balanced = false
					break
				}
			}
		}
		if !balanced || depth != 0 {
			break
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func findTopLevelTernary(expr string) (qPos, cPos int, ok bool) {
	depth := 0
	ternDepth := 0
	inQuote := byte(0)
	qPos = -1
	for i := 0; i < len(expr); i++ {
		ch := expr[i]
		if inQuote != 0 {
			if ch == '\\' {
				i++
				continue
			}
			if ch == inQuote {
				inQuote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			inQuote = ch
			continue
		}
		switch ch {
		case '(':
			depth++
		case ')':
			depth--
		case '?':
			if depth == 0 {
				if ternDepth == 0 {
					qPos = i
				}
				ternDepth++
			}
		case ':':
			if depth == 0 && ternDepth > 0 {
				if ternDepth == 1 {
					return qPos, i, true
				}
				ternDepth--
			}
		}
	}
	return -1, -1, false
}

func splitTopLevelOnce(expr string, sep byte) (string, string, bool) {
	depth := 0
	inQuote := byte(0)
	for i := 0; i < len(expr); i++ {
		ch := expr[i]
		if inQuote != 0 {
			if ch == '\\' {
				i++
				continue
			}
			if ch == inQuote {
				inQuote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			inQuote = ch
			continue
		}
		switch ch {
		case '(':
			depth++
		case ')':
			depth--
		default:
			if depth == 0 && ch == sep {
				return strings.TrimSpace(expr[:i]), strings.TrimSpace(expr[i+1:]), true
			}
		}
	}
	return "", "", false
}

func parsePositiveDecimalLiteral(raw string) (decimal.Decimal, bool) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "_", ""))
	if strings.HasPrefix(s, ".") {
		s = "0" + s
	}
	if s == "" {
		return decimal.Zero, false
	}
	d, err := decimal.NewFromString(s)
	if err != nil || d.IsNegative() {
		return decimal.Zero, false
	}
	return d, true
}

func parseLenCondition(cond string) (isUpperTrue bool, thresholdK decimal.Decimal, ok bool) {
	c := stripOuterParens(cond)
	var op string
	var lhs, rhs string
	for _, candidate := range []string{"<=", ">=", "<", ">"} {
		if l, r, found := strings.Cut(c, candidate); found {
			op = candidate
			lhs = strings.TrimSpace(l)
			rhs = strings.TrimSpace(r)
			break
		}
	}
	if op == "" {
		return false, decimal.Zero, false
	}

	isLenVar := func(v string) bool {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "len", "prompt_tokens", "input_tokens":
			return true
		default:
			return false
		}
	}

	var numStr string
	switch {
	case isLenVar(lhs):
		numStr = rhs
	case isLenVar(rhs):
		numStr = lhs
		switch op {
		case "<=":
			op = ">="
		case "<":
			op = ">"
		case ">=":
			op = "<="
		case ">":
			op = "<"
		}
	default:
		return false, decimal.Zero, false
	}

	tokensVal, ok := parsePositiveDecimalLiteral(numStr)
	if !ok || !tokensVal.IsPositive() {
		return false, decimal.Zero, false
	}
	capK := tokensVal.Div(decOneThousand)
	if capK.Equal(capK.Truncate(0)) {
		capK = capK.Truncate(0)
	}
	isUpperTrue = op == "<=" || op == "<"
	return isUpperTrue, capK, true
}

func isExprIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 && !unicode.IsLetter(r) && r != '_' {
			return false
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return true
}

func unquoteExprString(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return strings.TrimSpace(s[1 : len(s)-1]), true
	}
	return "", false
}

func parseLinearRateSum(expr string) (map[string]decimal.Decimal, bool) {
	s := stripOuterParens(expr)
	if s == "" {
		return nil, false
	}
	rates := make(map[string]decimal.Decimal)
	for part := range strings.SplitSeq(s, "+") {
		term := stripOuterParens(strings.TrimSpace(part))
		if term == "" {
			return nil, false
		}
		if strings.Contains(term, "*") {
			lhs, rhs, _ := strings.Cut(term, "*")
			lhs = stripOuterParens(lhs)
			rhs = stripOuterParens(rhs)
			if strings.Contains(rhs, "*") {
				return nil, false
			}
			var ident string
			var rate decimal.Decimal
			var ok bool
			switch {
			case isExprIdentifier(lhs):
				ident = strings.ToLower(lhs)
				rate, ok = parsePositiveDecimalLiteral(rhs)
			case isExprIdentifier(rhs):
				ident = strings.ToLower(rhs)
				rate, ok = parsePositiveDecimalLiteral(lhs)
			default:
				return nil, false
			}
			if !ok {
				return nil, false
			}
			rates[ident] = rates[ident].Add(rate)
			continue
		}
		if d, ok := parsePositiveDecimalLiteral(term); ok && d.IsZero() {
			continue
		}
		return nil, false
	}
	if len(rates) == 0 {
		return nil, false
	}
	return rates, true
}

func minBoundedCap(parentCapK, newCapK decimal.Decimal) decimal.Decimal {
	if !parentCapK.IsPositive() {
		return newCapK
	}
	if newCapK.LessThan(parentCapK) {
		return newCapK
	}
	return parentCapK
}

func parseExprTiersRec(expr string, maxTokensK decimal.Decimal) ([]parsedExprTier, bool) {
	s := stripOuterParens(expr)
	if s == "" {
		return nil, false
	}
	if qPos, cPos, hasTern := findTopLevelTernary(s); hasTern {
		condStr := s[:qPos]
		trueExpr := s[qPos+1 : cPos]
		falseExpr := s[cPos+1:]
		isUpperTrue, capK, ok := parseLenCondition(condStr)
		if !ok {
			return nil, false
		}
		trueCap, falseCap := maxTokensK, minBoundedCap(maxTokensK, capK)
		if isUpperTrue {
			trueCap = minBoundedCap(maxTokensK, capK)
			falseCap = maxTokensK
		}
		tList, ok1 := parseExprTiersRec(trueExpr, trueCap)
		fList, ok2 := parseExprTiersRec(falseExpr, falseCap)
		if !ok1 || !ok2 {
			return nil, false
		}
		return append(tList, fList...), true
	}

	name := "standard"
	sumExpr := s
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "tier(") && strings.HasSuffix(s, ")") {
		inner := strings.TrimSpace(s[5 : len(s)-1])
		rawName, rawBody, ok := splitTopLevelOnce(inner, ',')
		if !ok {
			return nil, false
		}
		parsedName, ok := unquoteExprString(rawName)
		if !ok {
			return nil, false
		}
		name = cmp.Or(parsedName, "standard")
		sumExpr = rawBody
	}
	rates, ok := parseLinearRateSum(sumExpr)
	if !ok {
		return nil, false
	}
	return []parsedExprTier{{
		Name:            name,
		MaxPromptTokens: maxTokensK,
		Rates:           rates,
	}}, true
}

// parseTieredBillingExpr safely parses NewAPI/mux.la tiered_expr formulas into ordered billing tiers.
func parseTieredBillingExpr(expr string) ([]parsedExprTier, bool) {
	tiers, ok := parseExprTiersRec(expr, decimal.Zero)
	if !ok || len(tiers) == 0 {
		return nil, false
	}
	hasPositive := false
	for _, tier := range tiers {
		for _, v := range tier.Rates {
			if v.IsPositive() {
				hasPositive = true
				break
			}
		}
		if hasPositive {
			break
		}
	}
	if !hasPositive {
		return nil, false
	}
	slices.SortStableFunc(tiers, func(a, b parsedExprTier) int {
		aBounded := a.MaxPromptTokens.IsPositive()
		bBounded := b.MaxPromptTokens.IsPositive()
		if aBounded != bBounded {
			if aBounded {
				return -1
			}
			return 1
		}
		return a.MaxPromptTokens.Cmp(b.MaxPromptTokens)
	})
	return tiers, true
}

func roundRate6(d decimal.Decimal) decimal.Decimal {
	if !d.IsPositive() {
		return decimal.Zero
	}
	return d.Round(6)
}

func setExtDecimalIfPositive(ext map[string]any, key string, val decimal.Decimal) {
	if val.IsPositive() {
		ext[key] = trimDecimalStr(roundRate6(val))
	}
}

func marshalRawJSON(v any, empty string) json.RawMessage {
	if v == nil {
		return json.RawMessage(empty)
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 {
		return json.RawMessage(empty)
	}
	return json.RawMessage(b)
}

func buildGPTConfigJSON(inputText, cachedText, inputImage, cachedImage, outputImage decimal.Decimal) json.RawMessage {
	gptCfg := map[string]any{
		"input_text": map[string]any{
			"enabled": inputText.IsPositive(),
			"rate":    roundRate6(inputText),
		},
		"cached_input_text": map[string]any{
			"enabled": cachedText.IsPositive(),
			"rate":    roundRate6(cachedText),
		},
		"input_image": map[string]any{
			"enabled": inputImage.IsPositive(),
			"rate":    roundRate6(inputImage),
		},
		"cached_input_image": map[string]any{
			"enabled": cachedImage.IsPositive(),
			"rate":    roundRate6(cachedImage),
		},
		"output_image": map[string]any{
			"enabled": outputImage.IsPositive(),
			"rate":    roundRate6(outputImage),
		},
	}
	return marshalRawJSON(map[string]any{"gpt_config": gptCfg}, "{}")
}

func buildLegacyNewAPIBilling(m newAPIPricingModel, vendorName string, unitFactor decimal.Decimal) (*upstreamMarketplaceBilling, bool) {
	isImageHint := slices.Contains(m.SupportedEndpointTypes, "image-generation") ||
		strings.Contains(strings.ToLower(m.ModelName), "image") ||
		strings.Contains(strings.ToLower(m.ModelName), "dall-e") ||
		strings.Contains(strings.ToLower(m.ModelName), "seedream") ||
		strings.Contains(strings.ToLower(m.ModelName), "flux")

	if m.QuotaType == 1 {
		if !m.ModelPrice.IsPositive() {
			return nil, true
		}
		ruleName := "fixed"
		if isImageHint {
			ruleName = "per_image"
		}
		return &upstreamMarketplaceBilling{
			BillingType: pricing.BillingTypeRequests,
			BillingRule: ruleName,
			FixedRate:   roundRate6(m.ModelPrice),
		}, false
	}

	prompt := roundRate6(m.ModelRatio.Mul(unitFactor))
	comp := roundRate6(prompt.Mul(m.CompletionRatio))
	cached := decimal.Zero
	if m.CacheRatio.IsPositive() {
		cached = roundRate6(prompt.Mul(m.CacheRatio))
	}
	cacheWrite := decimal.Zero
	if m.CreateCacheRatio.IsPositive() {
		cacheWrite = roundRate6(prompt.Mul(m.CreateCacheRatio))
	}

	if m.ImageRatio.IsPositive() {
		imgIn := roundRate6(prompt.Mul(m.ImageRatio))
		return &upstreamMarketplaceBilling{
			BillingType:    pricing.BillingTypeTokens,
			BillingRule:    "gpt_billing",
			PromptRate:     prompt,
			CompletionRate: comp,
			CachedRate:     cached,
			ExtendedConfig: buildGPTConfigJSON(prompt, cached, imgIn, decimal.Zero, comp),
		}, false
	}

	if cacheWrite.IsPositive() && isClaudeModelOrVendor(m.ModelName, vendorName) {
		return &upstreamMarketplaceBilling{
			BillingType:             pricing.BillingTypeTokens,
			BillingRule:             "claude",
			PromptRate:              prompt,
			CompletionRate:          comp,
			CachedRate:              cached,
			ClaudeCacheCreationRate: cacheWrite,
			ClaudeCacheReadRate:     cached,
		}, false
	}

	ext := map[string]any{}
	setExtDecimalIfPositive(ext, "cache_write_rate", cacheWrite)
	extRaw := json.RawMessage("{}")
	if len(ext) > 0 {
		extRaw = marshalRawJSON(ext, "{}")
	}

	return &upstreamMarketplaceBilling{
		BillingType:    pricing.BillingTypeTokens,
		BillingRule:    "standard",
		PromptRate:     prompt,
		CompletionRate: comp,
		CachedRate:     cached,
		ExtendedConfig: extRaw,
	}, false
}

var (
	newAPIFixedCall = regexp.MustCompile(`(?i)\bfixed\s*\(`)
	newAPIFixedTier = regexp.MustCompile(`(?i)^tier\s*\(\s*(?:"[^"\\]*"|'[^'\\]*')\s*,\s*` +
		`fixed\s*\(\s*([0-9]{1,12}(?:\.[0-9]{1,8})?|\.[0-9]{1,8})\s*\)\s*\)` +
		`\s*(?:\*\s*(image_count))?$`)
)

// fixed() specifies an amount, not a token ratio. Only the explicit image
// multiplier makes it per-image. Never substitute a placeholder model_ratio
// for a conditional or mixed expression we cannot reproduce.
func newAPIFixedBilling(m newAPIPricingModel) (*upstreamMarketplaceBilling, error) {
	if !strings.EqualFold(strings.TrimSpace(m.BillingMode), "tiered_expr") || !newAPIFixedCall.MatchString(m.BillingExpr) {
		return nil, nil
	}
	match := newAPIFixedTier.FindStringSubmatch(stripOuterParens(m.BillingExpr))
	if match == nil {
		return nil, errors.New("unsupported fixed pricing expression")
	}
	rate, err := decimal.NewFromString(match[1])
	if err != nil || !rate.Equal(roundRate6(rate)) {
		return nil, errors.New("fixed price is outside supported precision")
	}
	rule := "fixed"
	if match[2] != "" {
		rule = "per_image"
	}
	return &upstreamMarketplaceBilling{
		BillingType: pricing.BillingTypeRequests,
		BillingRule: rule,
		FixedRate:   rate,
	}, nil
}

func buildBillingFromNewAPIModel(m newAPIPricingModel, vendorName string, quotaPerUnit decimal.Decimal) (billing *upstreamMarketplaceBilling, isTiered bool, fellBackLegacy bool, invalid bool) {
	if !quotaPerUnit.IsPositive() {
		quotaPerUnit = defaultNewAPIQuotaPerUnit
	}
	unitFactor := decOneMillion.Div(quotaPerUnit)

	if strings.EqualFold(strings.TrimSpace(m.BillingMode), "tiered_expr") && strings.TrimSpace(m.BillingExpr) != "" {
		if tiers, ok := parseTieredBillingExpr(m.BillingExpr); ok {
			if len(tiers) >= 2 {
				outTiers := make([]pricing.PricingTier, 0, len(tiers))
				extraTiers := make([]map[string]any, 0)
				for _, t := range tiers {
					outTiers = append(outTiers, pricing.PricingTier{
						MaxPromptTokens:  t.MaxPromptTokens,
						PromptRate:       roundRate6(t.Rates["p"]),
						CompletionRate:   roundRate6(t.Rates["c"]),
						CachedRate:       roundRate6(t.Rates["cr"]),
						CacheWriteRate:   roundRate6(t.Rates["cc"]),
						CacheWrite1hRate: roundRate6(t.Rates["cc1h"]),
						AudioPromptRate:  roundRate6(t.Rates["ai"]),
					})
					extra := map[string]any{}
					for _, extKey := range []string{"cc12h", "img", "img_cr", "img_o", "ao", "vo"} {
						if val := t.Rates[extKey]; val.IsPositive() {
							extra[extKey] = trimDecimalStr(roundRate6(val))
						}
					}
					if len(extra) > 0 {
						extra["tier"] = t.Name
						extra["max_prompt_tokens"] = t.MaxPromptTokens
						extraTiers = append(extraTiers, extra)
					}
				}
				ext := map[string]any{}
				if len(extraTiers) > 0 {
					ext["extra_tier_rates"] = extraTiers
				}
				setExtDecimalIfPositive(ext, "cache_write_12h_rate", tiers[0].Rates["cc12h"])
				setExtDecimalIfPositive(ext, "audio_completion_rate", tiers[0].Rates["ao"])
				setExtDecimalIfPositive(ext, "video_output_rate", tiers[0].Rates["vo"])
				extRaw := json.RawMessage("{}")
				if len(ext) > 0 {
					extRaw = marshalRawJSON(ext, "{}")
				}
				return &upstreamMarketplaceBilling{
					BillingType:    pricing.BillingTypeTokens,
					BillingRule:    "tiered",
					PromptRate:     roundRate6(tiers[0].Rates["p"]),
					CompletionRate: roundRate6(tiers[0].Rates["c"]),
					CachedRate:     roundRate6(tiers[0].Rates["cr"]),
					PricingTiers:   marshalRawJSON(outTiers, "[]"),
					ExtendedConfig: extRaw,
				}, true, false, false
			}

			r := tiers[0].Rates
			if r["img_o"].IsPositive() {
				compRate := roundRate6(cmp.Or(r["c"], r["img_o"]))
				return &upstreamMarketplaceBilling{
					BillingType:    pricing.BillingTypeTokens,
					BillingRule:    "gpt_billing",
					PromptRate:     roundRate6(r["p"]),
					CompletionRate: compRate,
					CachedRate:     roundRate6(r["cr"]),
					ExtendedConfig: buildGPTConfigJSON(r["p"], r["cr"], r["img"], r["img_cr"], r["img_o"]),
				}, false, false, false
			}

			if r["img"].IsPositive() {
				ext := map[string]any{}
				setExtDecimalIfPositive(ext, "image_prompt_rate", r["img"])
				setExtDecimalIfPositive(ext, "cache_write_rate", r["cc"])
				setExtDecimalIfPositive(ext, "cache_write_1h_rate", r["cc1h"])
				setExtDecimalIfPositive(ext, "cache_write_12h_rate", r["cc12h"])
				setExtDecimalIfPositive(ext, "audio_prompt_rate", r["ai"])
				setExtDecimalIfPositive(ext, "audio_completion_rate", r["ao"])
				setExtDecimalIfPositive(ext, "video_output_rate", r["vo"])
				return &upstreamMarketplaceBilling{
					BillingType:    pricing.BillingTypeTokens,
					BillingRule:    "multimodal",
					PromptRate:     roundRate6(r["p"]),
					CompletionRate: roundRate6(r["c"]),
					CachedRate:     roundRate6(r["cr"]),
					ExtendedConfig: marshalRawJSON(ext, "{}"),
				}, false, false, false
			}

			if (r["cc"].IsPositive() || r["cc1h"].IsPositive()) && isClaudeModelOrVendor(m.ModelName, vendorName) {
				ext := map[string]any{}
				setExtDecimalIfPositive(ext, "claude_cache_creation_1h_rate", r["cc1h"])
				setExtDecimalIfPositive(ext, "cache_write_12h_rate", r["cc12h"])
				setExtDecimalIfPositive(ext, "audio_prompt_rate", r["ai"])
				setExtDecimalIfPositive(ext, "audio_completion_rate", r["ao"])
				setExtDecimalIfPositive(ext, "video_output_rate", r["vo"])
				extRaw := json.RawMessage("{}")
				if len(ext) > 0 {
					extRaw = marshalRawJSON(ext, "{}")
				}
				return &upstreamMarketplaceBilling{
					BillingType:             pricing.BillingTypeTokens,
					BillingRule:             "claude",
					PromptRate:              roundRate6(r["p"]),
					CompletionRate:          roundRate6(r["c"]),
					CachedRate:              roundRate6(r["cr"]),
					ClaudeCacheCreationRate: roundRate6(r["cc"]),
					ClaudeCacheReadRate:     roundRate6(r["cr"]),
					ExtendedConfig:          extRaw,
				}, false, false, false
			}

			ext := map[string]any{}
			setExtDecimalIfPositive(ext, "cache_write_rate", r["cc"])
			setExtDecimalIfPositive(ext, "cache_write_1h_rate", r["cc1h"])
			setExtDecimalIfPositive(ext, "cache_write_12h_rate", r["cc12h"])
			setExtDecimalIfPositive(ext, "audio_prompt_rate", r["ai"])
			setExtDecimalIfPositive(ext, "audio_completion_rate", r["ao"])
			setExtDecimalIfPositive(ext, "video_output_rate", r["vo"])
			extRaw := json.RawMessage("{}")
			if len(ext) > 0 {
				extRaw = marshalRawJSON(ext, "{}")
			}
			return &upstreamMarketplaceBilling{
				BillingType:    pricing.BillingTypeTokens,
				BillingRule:    "standard",
				PromptRate:     roundRate6(r["p"]),
				CompletionRate: roundRate6(r["c"]),
				CachedRate:     roundRate6(r["cr"]),
				ExtendedConfig: extRaw,
			}, false, false, false
		}
		b, inv := buildLegacyNewAPIBilling(m, vendorName, unitFactor)
		return b, false, !inv, inv
	}

	b, inv := buildLegacyNewAPIBilling(m, vendorName, unitFactor)
	return b, false, false, inv
}

func inferNewAPIModelType(m newAPIPricingModel, b *upstreamMarketplaceBilling) (string, string) {
	if b != nil {
		if b.BillingRule == "gpt_billing" || b.BillingRule == "per_image" {
			return "图片", "Image"
		}
		if strings.Contains(string(b.ExtendedConfig), `"video_output_rate"`) {
			return "视频", "Video"
		}
	}
	epSet := make(map[string]bool, len(m.SupportedEndpointTypes))
	for _, ep := range m.SupportedEndpointTypes {
		epSet[strings.ToLower(strings.TrimSpace(ep))] = true
	}
	switch {
	case epSet["rerank"]:
		return "排序", "Rerank"
	case epSet["embeddings"] || epSet["embedding"]:
		return "向量", "Embedding"
	case epSet["image-generation"] && !epSet["openai"] && !epSet["anthropic"] && !epSet["gemini"]:
		return "图片", "Image"
	case epSet["video"]:
		return "视频", "Video"
	case epSet["audio"] && !epSet["openai"]:
		return "音频", "Audio"
	}
	_, _, _, infTName, _ := v1compat.InferModelProviderAndType(m.OwnerBy, "", m.ModelName)
	return cmp.Or(infTName, "聊天"), ""
}

func convertNewAPIPricingToMarketplace(raw []byte, quotaPerUnit decimal.Decimal) (upstreamMarketplaceResponse, int, int, error) {
	var resp newAPIPricingResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return upstreamMarketplaceResponse{}, 0, 0, fmt.Errorf("parse newapi /api/pricing: %w", err)
	}
	if len(resp.Data) == 0 {
		return upstreamMarketplaceResponse{}, 0, 0, errors.New("newapi /api/pricing returned no models")
	}

	usedVendorIDs := make(map[upstreamVendorID]bool, len(resp.Data))
	for _, m := range resp.Data {
		if m.VendorID != "" && strings.TrimSpace(m.ModelName) != "" {
			usedVendorIDs[m.VendorID] = true
		}
	}

	vendorByID := make(map[upstreamVendorID]newAPIPricingVendor, len(resp.Vendors))
	providers := make([]upstreamMarketplaceProvider, 0, len(resp.Vendors))
	for _, v := range resp.Vendors {
		if !usedVendorIDs[v.ID] {
			continue
		}
		vendorByID[v.ID] = v
		provLogo := normalizeNewAPIIconSlug(v.Icon, v.Name, "")
		if canonicalBrandKey(v.Name, "", provLogo) == "volcengine" {
			provLogo = "volcengine"
		}
		providers = append(providers, upstreamMarketplaceProvider{
			ID:   v.ID,
			Logo: provLogo,
			Name: strings.TrimSpace(v.Name),
		})
	}

	models := make([]upstreamMarketplaceModel, 0, len(resp.Data))
	tieredCount := 0
	fallbackLegacyCount := 0
	for i, m := range resp.Data {
		modelID := strings.TrimSpace(m.ModelName)
		if modelID == "" {
			continue
		}
		vendor := vendorByID[m.VendorID]
		vendorName := strings.TrimSpace(vendor.Name)
		if vendorName == "" && strings.TrimSpace(m.OwnerBy) != "" {
			vendorName = strings.TrimSpace(m.OwnerBy)
		}
		modelLogo := normalizeNewAPIIconSlug(vendor.Icon, vendorName, modelID)
		provLogo := modelLogo
		if canonicalBrandKey(vendorName, "", provLogo) == "volcengine" {
			provLogo = "volcengine"
		}

		billing, err := newAPIFixedBilling(m)
		if err != nil {
			return upstreamMarketplaceResponse{}, 0, 0, fmt.Errorf("model %q: %w", modelID, err)
		}
		var invalid bool
		if billing == nil {
			var isTiered, fellBack bool
			billing, isTiered, fellBack, invalid = buildBillingFromNewAPIModel(m, vendorName, quotaPerUnit)
			if isTiered {
				tieredCount++
			}
			if fellBack {
				fallbackLegacyCount++
			}
		}
		typeName, typeNameEn := inferNewAPIModelType(m, billing)

		models = append(models, upstreamMarketplaceModel{
			ID:               uint64(i + 1),
			Name:             modelID,
			ModelID:          modelID,
			OriginalID:       modelID,
			ProviderID:       m.VendorID,
			ProviderName:     vendorName,
			ProviderLogo:     provLogo,
			TypeName:         typeName,
			TypeNameEn:       typeNameEn,
			Logo:             modelLogo,
			ModelDescription: strings.TrimSpace(m.Description),
			Billing:          billing,
			BillingInvalid:   invalid,
		})
	}

	stdTypes := v1compat.StandardModelTypes()
	upTypes := make([]upstreamMarketplaceType, 0, len(stdTypes))
	for _, st := range stdTypes {
		upTypes = append(upTypes, upstreamMarketplaceType{
			ID:     st.ID,
			Logo:   st.Logo,
			Name:   st.Name,
			NameEn: st.NameEn,
		})
	}

	return upstreamMarketplaceResponse{
		Providers: providers,
		Types:     upTypes,
		Models:    models,
	}, tieredCount, fallbackLegacyCount, nil
}
