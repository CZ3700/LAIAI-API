// Package admission owns short-lived concurrency permits. It never grants
// authorization, settles a hold, or implies that a provider stopped a job.
package admission

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

type Policy struct {
	Total              int  `json:"total"`
	ReserveInteractive int  `json:"reserve_interactive"`
	Org                int  `json:"org"`
	Target             int  `json:"target"`
	Interactive        int  `json:"interactive"`
	Long               int  `json:"long"`
	Media              int  `json:"media"`
	Poll               int  `json:"poll"`
	WSConnections      int  `json:"ws_connections"`
	WSResponses        int  `json:"ws_responses"`
	QueueMS            int  `json:"queue_ms"`
	Shared             bool `json:"shared"`
	LeaseMS            int  `json:"lease_ms"`
	// Static mode is exclusive with shared mode. Node is 1-based. A partition
	// having zero permits is saturated, not unlimited.
	Nodes int `json:"nodes"`
	Node  int `json:"node"`
}

func Parse(raw string, hasRedis bool) (Policy, error) {
	var p Policy
	if strings.TrimSpace(raw) == "" {
		return p, nil
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") || d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF {
		return Policy{}, errors.New("invalid capacity policy")
	}
	return p, p.Validate(hasRedis)
}

func (p Policy) Validate(hasRedis bool) error {
	for _, n := range []int{p.Total, p.ReserveInteractive, p.Org, p.Target, p.Interactive, p.Long, p.Media, p.Poll, p.WSConnections, p.WSResponses, p.Nodes, p.Node} {
		if n < 0 || n > 10_000_000 {
			return errors.New("capacity outside supported range")
		}
	}
	if p.QueueMS < 0 || p.QueueMS > 100 {
		return errors.New("queue_ms must be in 0..100")
	}
	if p.ReserveInteractive > p.Total {
		return errors.New("reserve_interactive exceeds total")
	}
	if (p.Nodes > 0) != (p.Node > 0) || p.Node > p.Nodes || p.Nodes > 0 && (p.Shared || p.QueueMS != 0 || p.Total == 0) {
		return errors.New("static capacity requires total, nodes and a unique node in 1..nodes, with shared and queue disabled")
	}
	if p.Shared && !hasRedis {
		return errors.New("shared capacity requires Redis")
	}
	if p.LeaseMS != 0 && (!p.Shared || p.LeaseMS < 1000 || p.LeaseMS > 300_000) {
		return errors.New("lease_ms requires shared and 1000..300000")
	}
	return nil
}

func (p Policy) TTL() time.Duration {
	if p.LeaseMS == 0 {
		return 15 * time.Second
	}
	return time.Duration(p.LeaseMS) * time.Millisecond
}

func (p Policy) Share(limit int) int {
	if p.Nodes <= 1 {
		return limit
	}
	quota := limit / p.Nodes
	if p.Node <= limit%p.Nodes {
		quota++
	}
	return quota
}

func (p Policy) ClassLimit(class string) int {
	switch class {
	case "interactive":
		return p.Interactive
	case "long":
		return p.Long
	case "poll":
		return p.Poll
	case "media":
		return p.Media
	case "ws", "ws_socket":
		return p.WSConnections
	case "ws_response", "ws_turn":
		return p.WSResponses
	}
	return -1
}

func Background(class string) bool { return class == "media" || class == "poll" || class == "long" }
