package task

import (
	"context"
	"net/url"
	"strings"
)

// The provider may reorder a batch when renewing expired links. Reconcile
// the entire original batch, including relationships to covers and frames,
// before replacing any one encrypted reference.
func (s *Service) matchRefreshedArtifact(ctx context.Context, t *Task, ordinal int, prior Artifact, fresh []Artifact) (Artifact, error) {
	if ordinal < 1 || ordinal > len(fresh) {
		return Artifact{}, errUnavailable
	}
	originals := []Artifact{prior}
	if len(fresh) > 1 {
		var rows []taskArtifact
		if err := s.customerArtifacts(ctx, t).Order("ordinal").Find(&rows).Error; err != nil || len(rows) != len(fresh) {
			return Artifact{}, errUnavailable
		}
		originals = make([]Artifact, len(rows))
		for i, row := range rows {
			a, err := s.decodeArtifact(row)
			if err != nil || row.Ordinal != i+1 {
				return Artifact{}, errUnavailable
			}
			originals[i] = a
		}
	}
	mapping, ok := artifactOrdinals(originals, fresh, expectedKind(t))
	if !ok {
		return Artifact{}, errUnavailable
	}
	return fresh[mapping[ordinal]-1], nil
}

// The map is 1-indexed like public ordinals. A zero entry means either a
// missing or an ambiguous identity, never "use the first item".
func artifactOrdinals(originals, fresh []Artifact, primary string) ([]int, bool) {
	if len(originals) != len(fresh) {
		return nil, false
	}
	main := 0
	for _, a := range originals {
		if a.Kind == primary {
			main++
		}
	}
	type key struct{ kind, id, locator string }
	positions := make(map[key]int, len(fresh))
	add := func(k key, pos int) {
		if _, exists := positions[k]; exists {
			pos = 0
		}
		positions[k] = pos
	}
	for i, a := range fresh {
		if a.ItemID != "" {
			add(key{kind: a.Kind, id: a.ItemID}, i+1)
		}
		if main == 1 {
			add(key{kind: a.Kind}, i+1)
		} else if locator := artifactLocator(a); locator != "" {
			add(key{kind: a.Kind, locator: locator}, i+1)
		}
	}
	mapping := make([]int, len(originals)+1)
	used := make([]bool, len(mapping))
	for i, a := range originals {
		k := key{kind: a.Kind, id: a.ItemID}
		if k.id == "" && main != 1 {
			k.locator = artifactLocator(a)
		}
		pos := positions[k]
		if pos == 0 || used[pos] {
			return nil, false
		}
		candidate := fresh[pos-1]
		if a.DurationMS > 0 && candidate.DurationMS > 0 && a.DurationMS != candidate.DurationMS ||
			a.Resolution != "" && candidate.Resolution != "" && !strings.EqualFold(a.Resolution, candidate.Resolution) ||
			a.MediaType != "" && candidate.MediaType != "" && !strings.EqualFold(a.MediaType, candidate.MediaType) {
			return nil, false
		}
		mapping[i+1], used[pos] = pos, true
	}
	for i, a := range originals {
		if a.PrimaryOrdinal < 0 || a.PrimaryOrdinal > i || mapping[a.PrimaryOrdinal] != fresh[mapping[i+1]-1].PrimaryOrdinal {
			return nil, false
		}
	}
	return mapping, true
}

// Old multi-output receipts can lack item IDs. In that case only a unique
// matching file reference or URL with a renewed signature is sufficient.
// Other query parameters may identify the file and must remain intact.
func artifactLocator(a Artifact) string {
	if a.Ref != "" {
		return "ref:" + a.Ref
	}
	u, err := url.Parse(a.URL)
	if err != nil || u.Host == "" {
		return ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	for name := range q {
		switch strings.ToLower(name) {
		case "sig", "signature", "expires", "x-amz-signature", "x-amz-date", "x-amz-expires", "x-goog-signature", "x-goog-date", "x-goog-expires":
			q.Del(name)
		}
	}
	u.RawQuery = q.Encode()
	return "url:" + u.String()
}
