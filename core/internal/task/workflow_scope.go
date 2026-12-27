package task

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/laiai/laiai-next/core/internal/forward"
)

func (p modelPolicy) valid() bool {
	const week = 7 * 86400
	return p.CreateRPM >= 0 && p.TimeoutSec >= 0 && p.BindSec >= 0 && p.TimeoutSec <= week && p.BindSec <= week
}

// Omission keeps the existing defaults. Explicit null, quoted numbers and
// negative values must not silently turn a configured limit into zero.
type workflowLimit int

func (v *workflowLimit) UnmarshalJSON(raw []byte) error {
	n, err := strconv.ParseUint(string(raw), 10, strconv.IntSize-1)
	if err != nil {
		return errUnavailable
	}
	*v = workflowLimit(n)
	return nil
}

// Project a pair selector into a fresh single-request policy. No other
// organization's limit, model or opt-in can reach downstream video actions.
// Reads, polling and recovery do not need to interpret this create selector.
func policyForCreate(raw []byte, in *SubmitInput) (mediaPolicy, error) {
	var parsed struct {
		mediaPolicy
		Pairs json.RawMessage `json:"org_models"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return mediaPolicy{}, errUnavailable
	}
	p := parsed.mediaPolicy
	if len(parsed.Pairs) == 0 {
		return p, nil
	}
	if len(p.OrgIDs) != 0 || len(p.Models) != 0 || forward.ValidateAdapterObject(raw) != nil {
		return mediaPolicy{}, errUnavailable
	}
	var rules []struct {
		Org     uint64        `json:"org_id"`
		Model   string        `json:"model"`
		RPM     workflowLimit `json:"create_rpm"`
		Timeout workflowLimit `json:"timeout_seconds"`
		Bind    workflowLimit `json:"bind_seconds"`
	}
	d := json.NewDecoder(bytes.NewReader(parsed.Pairs))
	d.DisallowUnknownFields()
	if d.Decode(&rules) != nil || rules == nil {
		return mediaPolicy{}, errUnavailable
	}
	type scope struct {
		org   uint64
		model string
	}
	seen := make(map[scope]bool, len(rules))
	for _, rule := range rules {
		k := scope{rule.Org, rule.Model}
		cfg := modelPolicy{CreateRPM: int(rule.RPM), TimeoutSec: int(rule.Timeout), BindSec: int(rule.Bind)}
		if k.org == 0 || k.org > math.MaxInt64 || k.model == "" || strings.TrimSpace(k.model) != k.model ||
			utf8.RuneCountInString(k.model) > 255 || strings.IndexByte(k.model, 0) >= 0 || !cfg.valid() || seen[k] {
			return mediaPolicy{}, errUnavailable
		}
		seen[k] = true
		if k.org == in.OrgID && k.model == in.Model {
			p.OrgIDs = []uint64{k.org}
			p.Models = map[string]modelPolicy{k.model: cfg}
		}
	}
	return p, nil
}
