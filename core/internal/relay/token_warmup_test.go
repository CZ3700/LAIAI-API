package relay

import (
	"strings"
	"sync"
	"testing"
)

func TestE10WarmTokenizer(t *testing.T) {
	// The cold-start check runs this test alone in a new process. Do not
	// reset sync.Once or replace vocabulary shared with other tests.
	var group sync.WaitGroup
	for range 32 {
		group.Go(WarmTokenizer)
	}
	group.Wait()
	first := enc
	if first == nil || len(cl100kRanks) != 100256 {
		t.Fatal("warmup did not prepare the offline vocabulary")
	}

	for _, text := range []string{
		strings.Repeat("a quick brown fox ", 32),
		strings.Repeat("高并发，首批请求 123 中文", 30),
		strings.Repeat("It's e\u0301 ✂️ 42!\n", 10),
	} {
		req := chatReq(map[string]any{"role": "user", "content": text})
		want := int64(7 + len(first.Encode("user", nil, nil)) + len(first.Encode(text, nil, nil)))
		if got := CountChatTokensFast(req, []byte(text)); got != want {
			t.Errorf("warm count = %d, want %d", got, want)
		}
	}
	raw := []byte(strings.Repeat("x", hybridTokenFastThreshold+1))
	if got := CountChatTokensFast(nil, raw); got != estimateLargeJSONTokens(raw) {
		t.Fatalf("large input changed path: %d", got)
	}
	WarmTokenizer()
	if encoder() != first {
		t.Fatal("warmup replaced the process encoder")
	}
}
