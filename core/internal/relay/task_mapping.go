package relay

// MatchUpstreamModel distinguishes an explicit identity mapping from the
// absence of a route override. Media creation snapshots this decision once.
func (c *Channel) MatchUpstreamModel(model string) (string, bool) {
	return c.mappedModel(model)
}
