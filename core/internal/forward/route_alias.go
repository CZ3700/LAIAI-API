package forward

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"
)

// RouteRequest keeps public lookup keys independent of the model used to
// expand provider paths. All lookups below see one immutable rule set.
type RouteRequest struct {
	Model, UpstreamModel, Category, Path string
	ModelRule, ChannelRule               uint64
}

var ErrUnmatchedPath = errors.New("forward rule has no matching ingress")
var ErrInactiveRule = errors.New("forward rule inactive or unavailable")

func matchesCategory(category, requested string) bool {
	return requested == "" || category == "" || categoryMatches(category, requested)
}

func selectPath(cfg ForwardConfig, standard, request string) (string, bool) {
	if request == "" {
		request = standard
	}
	for _, p := range cfg.PathPassthrough {
		if PathMatches(request, p) {
			if strings.Contains(p, "{model}") {
				return p, true
			}
			return request, true
		}
	}
	pairs := CollectRewrites(cfg)
	// An explicit ingress beats another pair's destination path.
	for _, pair := range pairs {
		if pair.New != "" && pathEq(request, pair.Old) {
			return pair.New, true
		}
	}
	for _, pair := range pairs {
		if pair.New != "" && PathMatches(request, pair.Old) {
			return pair.New, true
		}
	}
	for _, pair := range pairs {
		if PathMatches(request, pair.New) {
			return pair.New, true
		}
	}
	// Public compatibility aliases use the canonical ingress only when
	// the rule did not explicitly bind the alias itself.
	switch request {
	case "/v1/audio/transcriptions":
		// The stock OpenAI audio rule declares only an identity mapping
		// for speech. Never forward a recording to a synthesis endpoint.
		if standard == "/v1/audio/speech" && (cfg.TargetType == "" || cfg.TargetType == "openai") {
			for _, p := range pairs {
				if p.Old == standard && p.New == standard {
					return request, true
				}
			}
		}
	case "/v1/images/edits", "/v1/images/variations":
		if cfg.TargetType == "" || cfg.TargetType == "openai" || (cfg.TargetType == "gpt" && request == "/v1/images/edits") {
			for _, p := range pairs {
				if p.Old == "/v1/images/generations" && strings.HasSuffix(p.New, "/images/generations") {
					return strings.TrimSuffix(p.New, "/images/generations") + strings.TrimPrefix(request, "/v1"), true
				}
			}
		}
	case "/api/v3/chat/completions":
		return selectPath(cfg, standard, "/v1/chat/completions")
	case "/api/v3/responses":
		return selectPath(cfg, standard, "/v1/responses")
	case "/anthropic/v1/messages", "/api/compatible/v1/messages":
		return selectPath(cfg, standard, "/v1/messages")
	case "/api/v1/services/rerank/text-rerank/text-rerank", "/compatible-api/v1/reranks":
		return selectPath(cfg, standard, "/v1/rerank")
	case "/api/v3/contents/generations":
		return selectPath(cfg, standard, "/v1/audio/speech")
	case "/compatible-mode/v1/embeddings":
		return selectPath(cfg, standard, "/v1/embeddings")
	}
	for _, pair := range pairs {
		if pair.New != "" && IsOpenAIVideoPath(request) && IsOpenAIVideoPath(pair.Old) {
			return pair.New, true
		}
	}
	if pathListHit(cfg.PathAccept, request) {
		// An explicitly accepted alias uses the unique operation mapping,
		// never an unrelated first entry.
		target := ""
		for _, p := range pairs {
			if !pathEq(standard, p.Old) || p.New == "" {
				continue
			}
			if target != "" && target != p.New {
				return "", false
			}
			target = p.New
		}
		if target != "" {
			return target, true
		}

		if len(pairs) == 1 && pairs[0].New != "" {
			return pairs[0].New, true
		}
		if len(pairs) == 0 {
			return standard, true
		}
	}
	// Studio separates generation from TTS. Older audio presets only
	// bind the speech route. Keep explicit generation mappings above.
	if request == "/v1/audio/generations" && standard == "/v1/audio/speech" {
		return selectPath(cfg, standard, standard)
	}
	if PathMatches(request, standard) {
		if len(pairs) == 1 && pairs[0].Old == "" && pairs[0].New != "" {
			return pairs[0].New, true
		}
		if len(pairs) == 0 && len(cfg.PathAccept) == 0 && len(cfg.PathPassthrough) == 0 {
			return standard, true
		}
	}
	return "", false
}

func (r *Resolver) ResolveRoute(ctx context.Context, db *gorm.DB, q RouteRequest) (*ResolvedForward, error) {
	if r == nil || db == nil || strings.TrimSpace(q.Model) == "" {
		return nil, nil
	}
	if err := r.ensureLoaded(ctx, db); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.resolveLoaded(q)
}

func (r *Resolver) resolveLoaded(q RouteRequest) (*ResolvedForward, error) {
	q.Category = strings.TrimSpace(q.Category)
	standard := CategoryEndpoint(q.Category)
	q.Path = cmp.Or(q.Path, standard)
	upstream := cmp.Or(q.UpstreamModel, q.Model)
	finish := func(e cachedRuleEntry) (*ResolvedForward, error) {
		out := buildResolvedForward(e.cfg, e.raw, standard, q.Path, e.rule.EID, e.rule.ID, e.rule.Name, upstream)
		out.Model = q.Model
		out.CancelPath = ExpandUpstreamPath(out.CancelPath, upstream, "")
		out.PollPath = ExpandUpstreamPath(out.PollPath, upstream, "")
		if out.UpstreamPath == "" {
			return nil, ErrUnmatchedPath
		}
		return &out, nil
	}
	for _, id := range []uint64{q.ModelRule, q.ChannelRule} {
		if id == 0 {
			continue
		}
		e, ok := r.rulesByID[id]
		if !ok || e.rule.IsActive != 1 {
			return nil, ErrInactiveRule
		}
		if !matchesCategory(e.rule.Category, q.Category) {
			continue
		}
		return finish(e)
	}
	binding, ok := r.bindingsByModel[q.Model]
	if !ok || !binding.isActive || len(binding.ruleIDs) == 0 {
		return nil, nil
	}
	std := strings.TrimLeft(standard, "/")
	open := PathMatches(q.Path, standard) || (IsOpenAIVideoPath(standard) && IsOpenAIVideoPath(q.Path))
	var best cachedRuleEntry
	bestScore := 0
	matchedCategory := false
	for _, id := range binding.ruleIDs {
		e, ok := r.rulesByID[id]
		if !ok || e.rule.IsActive != 1 || !matchesCategory(e.rule.Category, q.Category) {
			continue
		}
		matchedCategory = true
		if _, ok := selectPath(e.cfg, standard, q.Path); !ok {
			continue
		}
		score := max(1, scoreForwardConfig(e.cfg, std, q.Path, open))
		if score > bestScore {
			bestScore, best = score, e
			if score == 3 {
				break
			}
		}
	}
	if bestScore != 0 {
		return finish(best)
	}
	if matchedCategory {
		return nil, ErrUnmatchedPath
	}
	return nil, nil
}
