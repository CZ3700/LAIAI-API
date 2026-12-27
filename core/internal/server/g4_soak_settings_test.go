//go:build unix && g4restart

package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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
	if !soakCheckStream([]byte(s), "a") || !soakCheckStream([]byte(strings.ReplaceAll(s, "\n", "\r\n")), "a") {
		t.Fatal("complete stream rejected")
	}
	for i, bad := range []string{
		strings.ReplaceAll(s, "\n\n", "\n"),
		strings.Replace(s, "\n\n", "\n", 1),
		strings.Replace(s, "\n\ndata: [DONE]", "\ndata: [DONE]", 1),
		strings.TrimSuffix(s, "\n"),
		strings.TrimSuffix(s, "\n\n"),
		strings.Replace(s, `"index":0,`, "", 1),
		strings.Replace(s, "a/1", "b/1", 1),
		strings.Replace(s, "a/2", "a/1", 1),
		strings.Replace(s, "stop", "length", 1),
		strings.Replace(s, "data: [DONE]", "", 1),
		s + "data: [DONE]\n",
	} {
		if soakCheckStream([]byte(bad), "a") {
			t.Errorf("accepted an incomplete or misassociated stream in case %d", i)
		}
	}
}

func TestG4SoakMediaResultMismatch(t *testing.T) {
	for _, tc := range []struct{ status, url, want string }{
		{"queued", "", "media terminal with nonterminal status"},
		{"running", "", "media terminal with nonterminal status"},
		{"failed", "", "media terminal without success"},
		{"private-status", "https://example.invalid/private", "media terminal without success"},
		{"succeeded", "", "media terminal missing artifact link"},
		{"succeeded", "https://example.invalid/private", "media terminal unexpected artifact link"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			const task = "tsk_probe"
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Request-Id", "request")
				switch r.URL.Path {
				case mediaPath:
					w.WriteHeader(http.StatusAccepted)
					fmt.Fprintf(w, `{"id":%q}`, task)
				case mediaPath + "/" + task:
					fmt.Fprintf(w, `{"id":%q,"phase":"terminal","status":%q,"result_url":%q}`, task, tc.status, tc.url)
				default:
					t.Error("invalid result fetched")
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer gateway.Close()
			client := soakClient{soakConfig: soakConfig{URL: gateway.URL, Keys: [2]string{"owner", "other"}}, http: gateway.Client()}
			err := client.media(t.Context(), 0, "g4-000000", map[string]any{})
			if err == nil || err.Error() != tc.want {
				t.Errorf("wrong or unbounded diagnostic for %s", tc.want)
			}
		})
	}
}

func TestG4SoakTaskRequestID(t *testing.T) {
	const task = "tsk_01mav64fy5g8q2na6x93ctqy95"
	const request = "tsk_01mav64fy34sd8km89qw8hhbdg"
	const file = "/v1/tasks/" + task + "/artifacts/1/content"
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == mediaPath:
			w.Header().Set("X-Request-Id", request)
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprintf(w, `{"id":%q}`, task)
		case r.URL.Path == mediaPath+"/"+task:
			w.Header().Set("X-Request-Id", "poll")
			fmt.Fprintf(w, `{"id":%q,"status":"succeeded","phase":"terminal","result_url":%q}`, task, file)
		case r.URL.Path == file && r.Header.Get("Authorization") == "Bearer owner":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gateway.Close()
	client := soakClient{soakConfig: soakConfig{URL: gateway.URL, Keys: [2]string{"owner", "other"}}, http: gateway.Client()}
	row := map[string]any{}
	if err := client.media(t.Context(), 0, "g4-000000", row); err != nil {
		t.Fatal(err)
	}
	if row["task"] != task || row["task_request_id"] != request {
		t.Fatal("missing task identifier or original POST request ID")
	}
}
