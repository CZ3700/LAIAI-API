// Package wire is shared by the trusted host and its isolated worker. The
// process never receives a URL, authentication material or a caller identity.
package wire

import "encoding/json"

const (
	MaxFrame      = 2 << 20
	MaxInput      = 1 << 20
	MaxScript     = 256 << 10
	MaxState      = 64 << 10
	ResidentLimit = 96 << 20
)

type Request struct {
	Digest   string          `json:"digest"`
	Stream   string          `json:"stream"`
	Sequence uint64          `json:"sequence"`
	Method   string          `json:"method"`
	Input    json.RawMessage `json:"input"`
	State    json.RawMessage `json:"state"`
	Script   string          `json:"script,omitempty"`
}

type Reply struct {
	Digest   string          `json:"digest"`
	Stream   string          `json:"stream"`
	Sequence uint64          `json:"sequence"`
	Output   json.RawMessage `json:"output,omitempty"`
	Failure  string          `json:"failure,omitempty"`
}
