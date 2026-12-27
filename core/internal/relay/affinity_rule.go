package relay

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
)

// Rules are evaluated in order, on an exact method, public model and path.
// They are deliberately not templates or arbitrary JSON paths.
type AffinityRule struct {
	Method     string `json:"method"`
	Path       string `json:"path"`
	Model      string `json:"model"`
	Header     string `json:"header"`
	Field      string `json:"field"`
	TTLSeconds int    `json:"ttl_seconds"`
	Strict     bool   `json:"strict"`
	Prefix     bool   `json:"prefix"`
	Disabled   bool   `json:"disabled"`
}

type affinityChoice struct {
	key    string
	ttl    time.Duration
	strict bool
}

func ParseAffinityRules(raw string) ([]AffinityRule, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var rules []AffinityRule
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if !strings.HasPrefix(strings.TrimSpace(raw), "[") || dec.Decode(&rules) != nil || dec.Decode(new(any)) != io.EOF || len(rules) > 128 {
		return nil, errors.New("invalid session rules")
	}
	for i := range rules {
		rule := &rules[i]
		if rule.Method == "" {
			rule.Method = http.MethodPost
		}
		rule.Header = http.CanonicalHeaderKey(rule.Header)
		invalid := rule.Method != "POST" && rule.Method != "GET" ||
			rule.Path != "" && (!strings.HasPrefix(rule.Path, "/") || strings.ContainsAny(rule.Path, "?#")) ||
			rule.TTLSeconds < 0 || rule.TTLSeconds > 86400 ||
			rule.Header != "" && !slices.Contains([]string{"X-Session-Id", "X-Conversation-Id", "X-Thread-Id", "X-Prompt-Cache-Key"}, rule.Header) ||
			rule.Field != "" && !slices.Contains([]string{"session_id", "metadata.session_id", "metadata.user_id", "user", "prompt_cache_key"}, rule.Field) ||
			rule.Strict && (rule.Prefix || rule.Disabled || rule.Header == "" && rule.Field == "") ||
			rule.Header != "" && rule.Field != ""
		if invalid {
			return nil, fmt.Errorf("invalid session rule %d", i+1)
		}
	}
	return rules, nil
}

func (r *Relay) ConfigureAffinity(rules []AffinityRule, secret []byte) {
	r.affinityRules = slices.Clone(rules)
	r.affinitySecret = slices.Clone(secret)
}

var errSessionRequired = errors.New("a valid explicit session identifier is required")

func (r *Relay) affinityFor(req *http.Request, key *identity.APIKey, model string, obj map[string]any) (affinityChoice, error) {
	if key == nil || req == nil || obj["previous_response_id"] != nil || obj["conversation"] != nil {
		return affinityChoice{}, nil
	}
	rule := AffinityRule{Header: "X-Session-Id", Prefix: true}
	matched := false
	for _, v := range r.affinityRules {
		if v.Method != req.Method || v.Path != "" && v.Path != req.URL.Path || v.Model != "" && model != v.Model {
			continue
		}
		rule = v
		matched = true
		break
	}
	if rule.Disabled {
		return affinityChoice{}, nil
	}
	var token string
	ns := "s"
	if rule.Header != "" {
		if h := req.Header.Values(rule.Header); len(h) == 1 {
			token = strings.TrimSpace(h[0])
		}
		if rule.Header == "X-Prompt-Cache-Key" {
			ns = "c"
		}
	}
	if token == "" && !matched {
		rule.Field = "prompt_cache_key"
	}
	if token == "" && rule.Field != "" {
		v := obj[rule.Field]
		if name, ok := strings.CutPrefix(rule.Field, "metadata."); ok {
			meta, _ := obj["metadata"].(map[string]any)
			v = meta[name]
		}
		switch x := v.(type) {
		case string:
			token = strings.TrimSpace(x)
		case json.Number:
			token = x.String()
		case float64:
			if x >= 0 && x < 1<<53 && x == float64(int64(x)) {
				token = fmt.Sprint(int64(x))
			}
		}
		if rule.Field == "prompt_cache_key" {
			ns = "c"
		}
	}
	if len(token) > 512 || strings.ContainsAny(token, "\r\n\x00") {
		token = ""
	}
	if rule.Strict && token == "" {
		return affinityChoice{}, errSessionRequired
	}
	var raw []byte
	if token != "" {
		raw = []byte(token)
	} else if rule.Prefix {
		ns = "p"
		raw = extractPromptPrefix(obj, maxPrefixBytes)
	}
	if len(raw) == 0 {
		return affinityChoice{}, nil
	}
	ttl := affinityTTL
	if rule.TTLSeconds > 0 {
		ttl = time.Duration(rule.TTLSeconds) * time.Second
	}
	// The store never sees raw models, identity strings, prompts or headers.
	h := hmac.New(sha256.New, r.affinitySecret)
	fmt.Fprintf(h, "%s/%d/%d/%q/%q/%q/%q/%t/", ns, key.OrgID, key.ID, req.URL.Path, model, rule.Header, rule.Field, rule.Strict)
	_, _ = h.Write(raw)
	return affinityChoice{key: ns + ":" + hex.EncodeToString(h.Sum(nil)[:20]), ttl: ttl, strict: rule.Strict}, nil
}

type affinityTarget struct {
	Parent uint64
	Config uint64
	Digest string
}

func affinityTargetFor(ch *Channel, credentialID uint64, enc, model string) affinityTarget {
	if ch == nil {
		return affinityTarget{}
	}
	_, cfg := circuitTarget(ch)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%q/%q/%q/%d/%q", ch.Provider, ch.BaseURL, ch.UpstreamModel(model), credentialID, enc)))
	return affinityTarget{Parent: ch.ID, Config: cfg, Digest: hex.EncodeToString(sum[:16])}
}

func (c *routeCursor) pinAffinity(target affinityTarget, strict bool) {
	if target.Parent == 0 {
		return
	}
	c.sticky = target.Parent
	c.affinity = target
	c.strict = strict
}

// Narrow only a request-owned copy, and only inside the already authorized
// candidates. Provider preferences and priority tiers still precede a hint.
func (c *routeCursor) matchAffinity(cand *routedCandidate) *routedCandidate {
	if cand == nil || cand.ch == nil || cand.ch.ID != c.affinity.Parent {
		return nil
	}
	view := *cand.ch
	selected := *cand
	selected.ch = &view
	if len(view.subTargets) > 0 {
		maxPriority := view.subTargets[0].Priority
		for _, s := range view.subTargets {
			maxPriority = max(maxPriority, s.Priority)
		}
		for _, s := range view.subTargets {
			if s.ConfigID != c.affinity.Config || !c.strict && s.Priority < maxPriority {
				continue
			}
			sub := hydrateSubTarget(&view, s, cand)
			if sub == nil || affinityTargetFor(sub, 0, sub.CredentialEnc, c.model) != c.affinity {
				return nil
			}
			view.subTargets = []ChannelSubTargetMeta{s}
			return &selected
		}
		return nil
	}
	if len(view.Credentials) > 0 {
		for _, cred := range view.Credentials {
			if cred.Status == CredentialActive && affinityTargetFor(&view, cred.ID, cred.CredentialEnc, c.model) == c.affinity {
				// Prefix matches are channel hints. They must not collapse a
				// polling or weighted credential pool to a single account.
				if !c.prefixHint {
					view.Credentials = []ChannelCredential{cred}
				}
				return &selected
			}
		}
		return nil
	}
	if affinityTargetFor(&view, 0, view.CredentialEnc, c.model) == c.affinity {
		return &selected
	}
	return nil
}
