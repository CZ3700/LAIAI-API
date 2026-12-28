package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/task"
)

func deliverHostedTask(t *testing.T, r *mediaRig, ark *mockArk, failed bool) string {
	t.Helper()
	var public string
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		err := r.peer.Raw("SELECT task_id FROM tasks WHERE upstream_task_id='cgt-1'").Scan(&public).Error
		if err != nil {
			t.Fatal(err)
		}
		if public != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if public == "" {
		t.Fatal("no accepted media task")
	}
	state := task.StatusSucceeded
	if failed {
		state = task.StatusFailed
		ark.queryState.Store(`{"id":"cgt-1","status":"failed","error":{"code":"error","message":"private-rejection-marker"}}`)
	} else {
		ark.queryState.Store(`{"id":"cgt-1","status":"succeeded","content":{"video_url":"https://private.example/final.mp4"},"usage":{"completion_tokens":1234}}`)
	}
	mediaSQL(t, r.peer, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", public)
	r.other.srv.taskService.PollOnce(t.Context())
	assertTerminal(t, r, public, state)
	return public
}

func TestE05HostedResponseDelivery(t *testing.T) {
	for _, mode := range []string{"sync", "stream", "failed", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 10)
			enableHostMedia(t, r.app, hostMediaMap)
			srv := httptest.NewServer(r.app.engine)
			defer srv.Close()
			ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			body := fmt.Sprintf(`{"model":"seedance-test","input":[{"role":"user","content":[{"type":"input_text","text":"a sunset"}]}],"stream":%v}`, mode != "sync")
			req, err := http.NewRequestWithContext(ctx, "POST", srv.URL+"/v1/responses", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+r.key)
			req.Header.Set("Content-Type", "application/json")
			type reply struct {
				resp *http.Response
				err  error
			}
			got := make(chan reply, 1)
			go func() { resp, err := srv.Client().Do(req); got <- reply{resp, err} }()
			get := func() *http.Response {
				result := <-got
				if result.err != nil {
					t.Fatal(result.err)
				}
				if result.resp.StatusCode != 200 {
					result.resp.Body.Close()
					t.Fatalf("http %d", result.resp.StatusCode)
				}
				return result.resp
			}
			if mode == "sync" {
				public := deliverHostedTask(t, r, ark, false)
				resp := get()
				defer resp.Body.Close()
				raw, err := io.ReadAll(resp.Body)
				if err != nil || !bytes.Contains(raw, []byte("completed")) || !bytes.Contains(raw, []byte(public)) || bytes.Contains(raw, []byte("private.")) || ark.submits.Load() != 1 {
					t.Fatalf("sync %s err=%v", raw, err)
				}
				return
			}
			resp := get()
			defer resp.Body.Close()
			if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
				t.Fatal("wrong MIME")
			}
			reference := resp.Header.Get("X-LAIAI-Response-Id")
			lines := bufio.NewReader(resp.Body)
			count := 0
			event := func(want string) map[string]any {
				t.Helper()
				name, err := lines.ReadString('\n')
				data, bodyErr := lines.ReadString('\n')
				end, endErr := lines.ReadString('\n')
				var obj map[string]any
				if err != nil || bodyErr != nil || endErr != nil || name != "event: "+want+"\n" || end != "\n" || !strings.HasPrefix(data, "data: ") || json.Unmarshal([]byte(data[6:]), &obj) != nil || obj["type"] != want || obj["sequence_number"] != float64(count) || strings.Contains(data, "private") {
					t.Fatalf("invalid frame %q at %d expected %q", name, count, want)
				}
				count++
				return obj
			}
			first := event("response.created")
			if first["response"].(map[string]any)["id"] != reference {
				t.Fatal("unstable identity")
			}
			event("response.in_progress")
			if mode == "disconnect" {
				stop()
				resp.Body.Close()
			}
			public := deliverHostedTask(t, r, ark, mode == "failed")
			switch mode {
			case "disconnect":
				w, out := mediaReq(r.other, "GET", "/v1/responses/"+reference, r.key, "", nil)
				if w.Code != 200 || out["status"] != "completed" {
					t.Fatalf("late result %d %s", w.Code, w.Body.String())
				}
			case "failed":
				if event("response.failed")["response"].(map[string]any)["status"] != "failed" {
					t.Fatal("failure became success")
				}
			default:
				event("response.output_item.added")
				event("response.content_part.added")
				delta := event("response.output_text.delta")["delta"].(string)
				if !strings.Contains(delta, public) || event("response.output_text.done")["text"] != delta {
					t.Fatal("stream changed artifact")
				}
				done := event("response.content_part.done")["part"].(map[string]any)
				if fields, ok := done["logprobs"].([]any); !ok || len(fields) != 0 {
					t.Fatal("missing empty output logprobs")
				}
				event("response.output_item.done")
				final := event("response.completed")["response"].(map[string]any)
				if final["status"] != "completed" || final["id"] != reference || final["metadata"].(map[string]any)["vendor"] != "doubao" {
					t.Fatal("missing final metadata")
				}
			}
			if ark.submits.Load() != 1 {
				t.Fatal("duplicate submission")
			}
			if mode != "disconnect" {
				if _, err := lines.ReadByte(); err != io.EOF {
					t.Fatalf("extra event %v", err)
				}
			}
		})
	}
}
