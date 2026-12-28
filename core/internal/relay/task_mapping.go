package relay

// MatchUpstreamModel distinguishes an explicit identity mapping from the
// absence of a route override. Media creation snapshots this decision once.
func (c *Channel) MatchUpstreamModel(model string) (string, bool) {
	return c.mappedModel(model)
}

type taskDeployment struct{ public, actual string }

// ForTaskContinuation restores a committed alias on a freshly loaded
// channel. Never modify the shared route snapshot or remap the wire name.
func (c *Channel) ForTaskContinuation(public, actual string) *Channel {
	if c == nil || c.routeView != nil || public == "" || actual == "" {
		return c
	}
	clone := *c
	clone.taskDeployment = &taskDeployment{public: public, actual: actual}
	return &clone
}
