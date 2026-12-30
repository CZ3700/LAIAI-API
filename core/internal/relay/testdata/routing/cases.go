// Package routing supplies synthetic, request-addressed fixtures. It lives
// under testdata so none of the generators ship with the gateway.
package routing

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
)

//go:embed cases.jsonl
var source []byte

var Seeds = [...]int{17, 23, 41, 73, 101}

type Case struct {
	ID           string   `json:"id"`
	Operation    string   `json:"operation"`
	Bind         string   `json:"bind,omitempty"`
	A            string   `json:"A"`
	B            string   `json:"B,omitempty"`
	Calls        []string `json:"expected_upstream_calls"`
	Completed    *bool    `json:"completed"`
	UsagePresent bool     `json:"usage_present,omitempty"`
}

type Input struct {
	Case
	Seed      int    `json:"seed"`
	Ordinal   int    `json:"ordinal"`
	Reference string `json:"reference"`
}

func Reference(seed, ordinal int, scene string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("r14/%d/%s/%d", seed, scene, ordinal)))
	return fmt.Sprintf("r14_%x", sum[:12])
}

// Matrix is shared by the server test and the portable black-box exporter.
// A retry never advances a cursor or changes another request's fault.
func Matrix() ([]Input, error) {
	var cases []Case
	dec := json.NewDecoder(bytes.NewReader(source))
	dec.DisallowUnknownFields()
	for {
		var c Case
		if err := dec.Decode(&c); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		if c.ID != fmt.Sprintf("D%02d", len(cases)+1) || c.Calls == nil || c.Completed == nil {
			return nil, fmt.Errorf("invalid R14 case %q", c.ID)
		}
		cases = append(cases, c)
	}
	if len(cases) != 6 {
		return nil, fmt.Errorf("expected six R14 cases, got %d", len(cases))
	}
	var results []Input
	for _, seed := range Seeds {
		for n, c := range cases {
			results = append(results, Input{Case: c, Seed: seed, Ordinal: n + 1, Reference: Reference(seed, n+1, c.ID)})
		}
	}
	return results, nil
}

func (i Input) Fault(target string) string {
	switch target {
	case "A":
		return i.A
	case "B":
		if i.B != "" {
			return i.B
		}
	}
	return "complete"
}
