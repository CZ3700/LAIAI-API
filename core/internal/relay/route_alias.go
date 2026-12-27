package relay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// Legacy re: expressions sort lexically after explicitly ordered re[10]:
// expressions. Exact mappings, including intentional identity mappings,
// always outrank prefixes, and prefixes outrank all regular expressions.
var errInvalidMapping = errors.New("invalid channel model mapping")

func ValidateModelMapping(raw string) error {
	_, err := parseModelMapping(raw)
	return err
}
func parseModelMapping(raw string) (*compiledChannel, error) {
	cc := &compiledChannel{}
	if strings.TrimSpace(raw) == "" {
		return cc, nil
	}
	d := json.NewDecoder(strings.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, errInvalidMapping
	}
	cc.rawMapping = make(map[string]string)
	cc.exactMap = make(map[string]string)
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		var v string
		if err != nil || !ok || k == "" || d.Decode(&v) != nil || strings.TrimSpace(v) == "" || strings.TrimSpace(v) != v || strings.TrimSpace(k) != k {
			return nil, errInvalidMapping
		}
		if _, exists := cc.rawMapping[k]; exists {
			return nil, errInvalidMapping
		}
		cc.rawMapping[k] = v
		pm := patternMapping{key: k, target: v, order: 1<<31 - 1}
		switch {
		case strings.HasPrefix(k, "re:") || strings.HasPrefix(k, "re["):
			expr := strings.TrimPrefix(k, "re:")
			if rest, explicit := strings.CutPrefix(k, "re["); explicit {
				n, pattern, ok := strings.Cut(rest, "]:")
				pos, e := strconv.ParseUint(n, 10, 30)
				if !ok || e != nil {
					return nil, errInvalidMapping
				}
				pm.order = int(pos)
				expr = pattern
			}
			re, err := regexp.Compile(expr)
			if err != nil || expr == "" {
				return nil, errInvalidMapping
			}
			pm.re = re
		case strings.HasSuffix(k, "*"):
			pm.prefix = strings.TrimSuffix(k, "*")
		default:
			cc.exactMap[k] = v
			continue
		}
		cc.patternMaps = append(cc.patternMaps, pm)
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return nil, errInvalidMapping
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errInvalidMapping
	}
	slices.SortFunc(cc.patternMaps, func(a, b patternMapping) int {
		if (a.re == nil) != (b.re == nil) {
			if a.re == nil {
				return -1
			}
			return 1
		}
		if a.re == nil && len(a.prefix) != len(b.prefix) {
			return len(b.prefix) - len(a.prefix)
		}
		if a.order != b.order {
			return a.order - b.order
		}
		return strings.Compare(a.key, b.key)
	})
	return cc, nil
}

func (c *Channel) mappedModel(model string) (string, bool) {
	if c == nil {
		return model, false
	}
	if cm, ok := c.modelRuleMap[model]; ok && cm.UpstreamModel != "" {
		return cm.UpstreamModel, true
	}
	cc := c.compiled
	if cc == nil && c.ModelMapping != "" {
		cc, _ = parseModelMapping(c.ModelMapping)
	}
	if cc != nil {
		if v, ok := cc.exactMap[model]; ok {
			return v, true
		}
		for _, pm := range cc.patternMaps {
			if pm.re == nil && strings.HasPrefix(model, pm.prefix) || pm.re != nil && pm.re.MatchString(model) {
				return pm.target, true
			}
		}
	}
	return model, false
}

// MappingConflicts returns concrete ambiguous legacy regex matches only.
// Precedence resolves these deterministically, and operators can migrate
// them to explicit priorities without learning the raw mapping patterns.
func (c *Channel) MappingConflicts() []string {
	if c == nil {
		return nil
	}
	cc := c.compiled
	if cc == nil {
		cl := *c
		cl.compile()
		cc = cl.compiled
	}
	models := maps.Clone(cc.modelSet)
	for name := range c.modelRuleMap {
		models[name] = struct{}{}
	}
	var out []string
	for model := range models {
		if model == "*" || cc.exactMap[model] != "" || c.modelRuleMap[model].UpstreamModel != "" {
			continue
		}
		first := ""
		for _, p := range cc.patternMaps {
			if p.re == nil {
				if strings.HasPrefix(model, p.prefix) {
					break
				}
				continue
			}
			if p.re.MatchString(model) {
				if !strings.HasPrefix(p.key, "re:") {
					break
				}
				if first != "" && first != p.target {
					out = append(out, model)
					break
				}
				first = p.target
			}
		}
	}
	slices.Sort(out)
	return out
}

// Only public model names and platform identifiers leave the snapshot.
type MappingConflict struct {
	ChannelID uint64   `json:"channel_id"`
	ConfigID  uint64   `json:"config_id"`
	Models    []string `json:"models"`
}
type MappingReport struct {
	Revision  uint64            `json:"revision"`
	Scanned   int               `json:"scanned"`
	NextAfter uint64            `json:"next_after"`
	Conflicts []MappingConflict `json:"conflicts"`
}

// One page is bounded by inspected channels, not by conflicts. Sorting
// pointers leaves the immutable priority index intact for concurrent calls.
func (r *Relay) MappingReport(ctx context.Context, after uint64, limit int) (MappingReport, error) {
	view, err := r.requestRoute(ctx)
	if err != nil {
		return MappingReport{}, err
	}
	out := MappingReport{Revision: view.revision, Conflicts: []MappingConflict{}}
	var channels []*Channel
	for i := range view.channels {
		ch := &view.channels[i]
		if ch.OwnerOrgID == 0 && ch.ID > after {
			channels = append(channels, ch)
		}
	}
	slices.SortFunc(channels, func(a, b *Channel) int { return cmp.Compare(a.ID, b.ID) })
	if limit < 1 || limit > 100 {
		return MappingReport{}, errors.New("invalid mapping report limit")
	}
	if len(channels) > limit {
		out.NextAfter = channels[limit-1].ID
		channels = channels[:limit]
	}
	add := func(ch *Channel) {
		if names := ch.MappingConflicts(); len(names) > 0 {
			out.Conflicts = append(out.Conflicts, MappingConflict{ChannelID: ch.ID, ConfigID: finalConfigID(ch), Models: names})
		}
	}
	for _, ch := range channels {
		if err := ctx.Err(); err != nil {
			return MappingReport{}, err
		}
		out.Scanned++
		if !ch.hasSubRelations && len(ch.subTargets) == 0 {
			add(ch)
			continue
		}
		for _, sub := range ch.subTargets {
			add(hydrateSubTarget(ch, sub, &routedCandidate{ch: ch}))
		}
	}
	slices.SortFunc(out.Conflicts, func(a, b MappingConflict) int {
		if a.ChannelID != b.ChannelID {
			return cmp.Compare(a.ChannelID, b.ChannelID)
		}
		return cmp.Compare(a.ConfigID, b.ConfigID)
	})
	return out, nil
}

// publicModel replaces deployment identifiers only for mapped requests.
func publicModel(c *gin.Context, fallback string) string {
	user := c.GetString(respModelKey)
	up := c.GetString(respUpstreamModelKey)
	if user != "" && up != "" && up != user {
		return user
	}
	return fallback
}

func rewriteResponseModel(c *gin.Context, data []byte) ([]byte, bool) {
	name := publicModel(c, "")
	if name == "" {
		return data, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields["model"] == nil {
		return data, false
	}
	fields["model"], _ = json.Marshal(name)
	out, err := json.Marshal(fields)
	if err != nil {
		return data, false
	}
	return out, true
}

func rewriteEventModel(c *gin.Context, ev *protocolEvent) {
	data, changed := rewriteResponseModel(c, ev.data)
	if !changed {
		return
	}
	out := make([]byte, 0, len(ev.raw))
	inserted := false
	for line := range bytes.SplitAfterSeq(ev.raw, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("data:")) {
			if !inserted {
				out = append(out, "data: "...)
				out = append(out, data...)
				out = append(out, '\n')
				inserted = true
			}
		} else {
			out = append(out, line...)
		}
	}
	ev.raw, ev.data, ev.multiline = out, data, false
}
