package relay

import (
	"encoding/json"
)

// Cache TTL observation and billing are separate. For example a legacy total
// carries no TTL information even though it is billed at the lower rate.
type cacheObservation struct {
	Short   int64 `json:"ephemeral_5m_input_tokens,omitempty"`
	Long    int64 `json:"ephemeral_1h_input_tokens,omitempty"`
	Unknown int64 `json:"unknown_input_tokens,omitempty"`
}

func (v cacheObservation) total() int64 { return v.Short + v.Long + v.Unknown }

func (v cacheObservation) fields() map[string]any {
	f := map[string]any{}
	if v.Short > 0 {
		f["ephemeral_5m_input_tokens"] = v.Short
	}
	if v.Long > 0 {
		f["ephemeral_1h_input_tokens"] = v.Long
	}
	if v.Unknown > 0 {
		f["unknown_input_tokens"] = v.Unknown
	}
	return f
}

func (v cacheObservation) reconcile(total int64) cacheObservation {
	if total <= 0 {
		return cacheObservation{}
	}
	if v.Short < 0 || v.Long < 0 || v.Short > total || v.Long > total-v.Short {
		return cacheObservation{Unknown: total}
	}
	v.Unknown = total - v.Short - v.Long
	return v
}

func (a *anthropicUsage) UnmarshalJSON(raw []byte) error {
	type wire anthropicUsage
	var v struct {
		wire
		Total *int64 `json:"cache_creation_input_tokens"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	*a = anthropicUsage(v.wire)
	if v.Total != nil {
		a.CacheCreationInputTokens = *v.Total
	}
	check := func(n int64) bool { return n >= 0 && n <= 1<<42 }
	if !check(a.InputTokens) || !check(a.OutputTokens) || !check(a.CacheReadInputTokens) || !check(a.CacheCreationInputTokens) {
		return errInvalidOutput
	}
	if d := a.CacheCreation; d != nil {
		if !check(d.Ephemeral5m) || !check(d.Ephemeral1h) {
			return errInvalidOutput
		}
		if v.Total == nil {
			a.CacheCreationInputTokens = d.Ephemeral5m + d.Ephemeral1h
		}
		if a.CacheCreationInputTokens == 0 {
			a.CacheCreation = nil
		}
	}
	return nil
}

func (a anthropicUsage) observation() cacheObservation {
	var v cacheObservation
	if d := a.CacheCreation; d != nil {
		v.Short, v.Long = d.Ephemeral5m, d.Ephemeral1h
	}
	return v.reconcile(a.CacheCreationInputTokens)
}

func (a anthropicUsage) setPrompt(u *usage) {
	u.PromptTokens = a.promptTotal()
	u.PromptTokensDetails.CachedTokens = a.CacheReadInputTokens
	u.CacheWrite5m, u.CacheWrite1h = a.cacheWrites()
	u.cacheObserved = a.observation()
}

func (u usage) cacheObservation() cacheObservation {
	if u.cacheObserved.total() > 0 {
		return u.cacheObserved
	}
	s, l := u.CacheWrites()
	return cacheObservation{Short: s, Long: l}
}
