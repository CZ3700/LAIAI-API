package forward

import (
	"context"

	"gorm.io/gorm"
)

// Snapshot is compiled once inside the caller's routing transaction. It has
// no invalidator or TTL: a retained channel can never observe newer rules.
type Snapshot struct{ resolver *Resolver }

func LoadSnapshot(ctx context.Context, tx *gorm.DB) (*Snapshot, error) {
	r := NewResolver(0)
	r.strict = true
	if err := r.ensureLoaded(ctx, tx); err != nil {
		return nil, err
	}
	return &Snapshot{r}, nil
}

func (s *Snapshot) Resolve(q RouteRequest) (*ResolvedForward, error) {
	if s == nil || s.resolver == nil {
		return nil, ErrInactiveRule
	}
	return s.resolver.resolveLoaded(q)
}
