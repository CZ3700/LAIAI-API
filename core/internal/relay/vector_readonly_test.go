package relay

import (
	"bytes"
	"testing"
)

func TestM14ReadOnlyBatchEnvelope(t *testing.T) {
	raw := vectorBatch(t)
	before := bytes.Clone(raw)
	p := embeddingPlan{model: "text-embedding-3-small", size: 32, count: 32, encoding: "float", dimensions: 256}
	result := p.parse(raw, 0, 32)
	if result == nil || result.changed || len(result.rows) != 32 {
		t.Fatal("expected passthrough")
	}
	for name, ref := range map[string][]byte{"root": result.root["data"], "row": result.rows[9]["embedding"]} {
		start := bytes.Index(raw, ref)
		if len(ref) == 0 || start < 0 || &raw[start] != &ref[0] || cap(ref) != len(ref) || !bytes.Equal(before, raw) {
			t.Errorf("%s: unbounded or copied view", name)
		}
	}
}
