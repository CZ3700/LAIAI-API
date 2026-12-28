package invocation

import "github.com/shopspring/decimal"

// A migrated 0011 row only identifies a date, organization and model.
// Detailed rows must retain all seven dimensions, including the key and user.
func (s *UsageDailyStat) dimensions() dailyStatKey {
	return dailyStatKey{
		date: s.StatDate, orgID: s.OrgID, userID: s.UserID, model: s.Model,
		apiKeyID: s.APIKeyID, channelID: s.ChannelID, actionType: s.ActionType,
	}
}

func (k dailyStatKey) legacyKey() dailyStatKey {
	return dailyStatKey{date: k.date, orgID: k.orgID, model: k.model}
}

// Reconciliation can reconstruct missing counters but cannot infer deleted
// failures from newer successes. Keep the existing amount if evidence shrank.
type dailyCoverage struct {
	requests, successes, failures         int64
	prompt, completion, cached, reasoning int64
	cost                                  decimal.Decimal
}

func coverageOf(row *UsageDailyStat) dailyCoverage {
	if row == nil {
		return dailyCoverage{}
	}
	return dailyCoverage{
		requests: row.RequestCount, successes: row.SuccessCount,
		failures: max(row.FailCount, row.RequestCount-row.SuccessCount),
		prompt:   row.PromptTokens, completion: row.CompletionTokens,
		cached: row.CachedTokens, reasoning: row.ReasoningTokens, cost: row.CostUSD,
	}
}

func (c *dailyCoverage) add(other dailyCoverage) {
	c.requests += other.requests
	c.successes += other.successes
	c.failures += other.failures
	c.prompt += other.prompt
	c.completion += other.completion
	c.cached += other.cached
	c.reasoning += other.reasoning
	c.cost = c.cost.Add(other.cost)
}

func (c dailyCoverage) covers(prior dailyCoverage) bool {
	return c.requests > 0 && c.requests >= prior.requests && c.successes >= prior.successes &&
		c.failures >= prior.failures && c.prompt >= prior.prompt && c.completion >= prior.completion &&
		c.cached >= prior.cached && c.reasoning >= prior.reasoning && !c.cost.Round(8).LessThan(prior.cost.Round(8))
}

// retainIncomplete removes incomplete replacements from fresh and returns
// only the IDs of rows that can be replaced. A legacy group must be replaced
// as a unit, since its old summary cannot be attributed to particular keys.
func retainIncomplete(prior []UsageDailyStat, fresh map[dailyStatKey]*UsageDailyStat) []uint64 {
	type group struct {
		before, after dailyCoverage
		missing       bool
	}
	legacy := make(map[dailyStatKey]*group)
	for i := range prior {
		row := &prior[i]
		k := row.dimensions()
		if k == k.legacyKey() {
			legacy[k] = &group{}
		}
	}

	ids := make([]uint64, 0, len(prior))
	for i := range prior {
		row := &prior[i]
		k := row.dimensions()
		old := coverageOf(row)
		if g := legacy[k.legacyKey()]; g != nil {
			g.before.add(old)
			if k != k.legacyKey() && !coverageOf(fresh[k]).covers(old) {
				g.missing = true
			}
			continue
		}
		if coverageOf(fresh[k]).covers(old) {
			ids = append(ids, row.ID)
		} else {
			delete(fresh, k)
		}
	}
	if len(legacy) > 0 {
		for k, row := range fresh {
			if g := legacy[k.legacyKey()]; g != nil {
				g.after.add(coverageOf(row))
			}
		}
		for _, g := range legacy {
			g.missing = g.missing || !g.after.covers(g.before)
		}
		for k := range fresh {
			if g := legacy[k.legacyKey()]; g != nil && g.missing {
				delete(fresh, k)
			}
		}
		for i := range prior {
			row := &prior[i]
			if g := legacy[row.dimensions().legacyKey()]; g != nil && !g.missing {
				ids = append(ids, row.ID)
			}
		}
	}
	return ids
}
