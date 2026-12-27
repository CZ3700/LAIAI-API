//go:build unix && g4restart

package server

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestG4SoakSettings(t *testing.T) {
	for _, p := range []struct {
		mode, minutes string
		duration      time.Duration
	}{
		{"", "", 0}, {"smoke", "", 90 * time.Second}, {"smoke", "15", 0},
		{"drill", "14", 0}, {"drill", "15", 15 * time.Minute}, {"drill", "60", time.Hour}, {"drill", "61", 0},
		{"24h", "", 24 * time.Hour}, {"72h", "", 72 * time.Hour}, {"24h", "15", 0}, {"72h", "1", 0},
	} {
		if got := soakDuration(p.mode, p.minutes); got != p.duration {
			t.Errorf("%s %s: got %v, want %v", p.mode, p.minutes, got, p.duration)
		}
	}
}

func TestG4SoakStream(t *testing.T) {
	var body strings.Builder
	for i := 0; i < 3; i++ {
		fmt.Fprintf(&body, `data: {"id":"stream-a","choices":[{"index":0,"delta":{"content":"a/%d"}}]}`+"\n\n", i)
	}
	body.WriteString(`data: {"id":"stream-a","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n")
	s := body.String()
	if !soakCheckStream([]byte(s), "a") {
		t.Fatal("complete stream rejected")
	}
	for _, bad := range []string{
		strings.Replace(s, `"index":0,`, "", 1),
		strings.Replace(s, "a/1", "b/1", 1),
		strings.Replace(s, "a/2", "a/1", 1),
		strings.Replace(s, "stop", "length", 1),
		strings.Replace(s, "data: [DONE]", "", 1),
		s + "data: [DONE]\n",
	} {
		if soakCheckStream([]byte(bad), "a") {
			t.Fatal("accepted an incomplete or misassociated frame")
		}
	}
}
