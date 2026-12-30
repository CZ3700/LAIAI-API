package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestP04GrantRevocation(t *testing.T) {
	a, b, _ := protocolNodes(t)
	key, org := seedUserWithCredit(t, a, "revoked-store@example.com", "20")
	up, last := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, a, up.URL)
	testProfile(t, a, up.URL, storedProfile(org))
	id := makeStoredResponse(t, a, key)
	b.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{StopNewBindings: true})
	if code, _ := continueResponse(t, b, key, id); code != 200 {
		t.Fatalf("existing binding did not drain: %d", code)
	}
	if w, _ := b.do(t, "POST", "/v1/responses", key, wireMap{"model": "test-model", "input": "new", "store": true}); w.Code != 400 {
		t.Fatalf("new registration during drain: %d", w.Code)
	}
	next := storedProfile(org + 1)
	testProfile(t, a, up.URL, next)
	last.Store(wireMap{})
	if code, reason := continueResponse(t, b, key, id); code != 404 || reason != "previous_response_not_found" {
		t.Errorf("revoked grant: %d %v", code, reason)
	}
	for _, m := range []string{"GET", "POST"} {
		path := "/v1/responses/" + id
		if m == "POST" {
			path += "/cancel"
		}
		if w, _ := b.do(t, m, path, key, nil); w.Code != 404 {
			t.Errorf("revoked %s status=%d", m, w.Code)
		}
	}
	if len(last.Load().(wireMap)) != 0 {
		t.Error("revoked reference dispatched")
	}
}

func TestP04ReferenceOwnerSurvivesEviction(t *testing.T) {
	for _, mode := range []string{"background-first", "sync-first", "other-model"} {
		t.Run(mode, func(t *testing.T) {
			a, b, cli := protocolNodes(t)
			key, org := seedUserWithCredit(t, a, "reference-owner@example.com", "25")
			var submit, get, cancel atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "POST /responses":
					n := submit.Add(1)
					if n == 1 && mode == "background-first" || n == 2 && mode == "sync-first" {
						fmt.Fprint(w, backgroundQueued)
						return
					}
					fmt.Fprint(w, protocolResponseOK)
				case "GET /responses/resp_a":
					get.Add(1)
					fmt.Fprint(w, backgroundQueued)
				case "POST /responses/resp_a/cancel":
					cancel.Add(1)
					fmt.Fprint(w, `{"id":"resp_a","object":"response","status":"cancelled","output":[],"usage":{"input_tokens":2,"output_tokens":0}}`)
				default:
					t.Errorf("unknown reference path %s", r.URL.Path)
				}
			}))
			defer up.Close()
			setupResponsesChannel(t, a, up.URL)
			first := storedProfile(org)
			first["features"].(wireMap)["background"] = wireMap{"level": "native"}
			other := storedProfile(org)
			other["model"] = "test-model-alt"
			if err := a.srv.db.Exec("UPDATE channels SET models='test-model,test-model-alt'").Error; err != nil {
				t.Fatal(err)
			}
			if w, _ := a.doAdmin(t, "POST", "/api/admin/model-prices", wireMap{"model": "test-model-alt", "input_usd_per_1m": "2", "output_usd_per_1m": "6"}); w.Code != 200 {
				t.Fatal("test model pricing")
			}
			testProfile(t, a, up.URL, first, other)
			request := wireMap{"model": "test-model", "input": "create", "store": true, "background": mode == "background-first"}
			w, out := a.do(t, "POST", "/v1/responses", key, request)
			if w.Code != 200 || out["id"] != "resp_a" {
				t.Fatalf("setup status=%d %v", w.Code, out)
			}
			if err := cli.FlushDB(t.Context()).Err(); err != nil {
				t.Fatal(err)
			}
			request["background"] = mode == "sync-first"
			if mode == "other-model" {
				request["model"] = "test-model-alt"
			}
			w, _ = b.do(t, "POST", "/v1/responses", key, request)
			if w.Code < 400 || submit.Load() != 2 {
				t.Errorf("duplicate response id status=%d submissions=%d", w.Code, submit.Load())
			}
			for _, model := range []string{"test-model", "test-model-alt"} {
				w, _ = b.do(t, "POST", "/v1/responses", key, wireMap{"model": model, "input": "child", "previous_response_id": "resp_a"})
				if w.Code != 404 || submit.Load() != 2 {
					t.Errorf("ID transferred ownership to %s, code=%d total submissions=%d", model, w.Code, submit.Load())
				}
			}
			if mode == "background-first" {
				w, out = b.do(t, "GET", "/v1/responses/resp_a", key, nil)
				if w.Code != 200 || out["status"] != "queued" || get.Load() != 1 {
					t.Errorf("original status changed %d %v", w.Code, out)
				}
				for _, node := range []*gin999{a, b} {
					w, out = node.do(t, "POST", "/v1/responses/resp_a/cancel", key, nil)
					if w.Code != 200 || out["status"] != "cancelled" || cancel.Load() != 1 {
						t.Errorf("wrong cancel result %d %v", w.Code, out)
					}
				}
			}
		})
	}
}

func TestP04ConcurrentBranches(t *testing.T) {
	a, b, _ := protocolNodes(t)
	key, org := seedUserWithCredit(t, a, "fork@example.com", "25")
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, strings.ReplaceAll(protocolResponseOK, "resp_a", fmt.Sprintf("resp_%d", n)))
	}))
	defer up.Close()
	setupResponsesChannel(t, a, up.URL)
	testProfile(t, a, up.URL, storedProfile(org))
	id := makeStoredResponse(t, a, key)
	var wg sync.WaitGroup
	for i := range 6 {
		node := []*gin999{a, b}[i%2]
		wg.Go(func() {
			status, child := continueResponse(t, node, key, id)
			if status != 200 || child == id {
				t.Errorf("branch=%d id=%v", status, child)
			}
		})
	}
	wg.Wait()
	if hits.Load() != 7 {
		t.Fatalf("parent consumed or replayed: %d", hits.Load())
	}
}

func TestP04SQLRegistrationRace(t *testing.T) {
	for _, pg := range []bool{false, true} {
		if pg && os.Getenv("LAIAI_PG_TEST_DSN") == "" {
			continue
		}
		t.Run(map[bool]string{false: "sqlite", true: "postgres"}[pg], func(t *testing.T) {
			var joined atomic.Int32
			start := make(chan struct{})
			f := setupBackground(t, pg, func(w http.ResponseWriter, r *http.Request) {
				var m wireMap
				if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
					t.Error(err)
					return
				}
				if joined.Add(1) == 2 {
					close(start)
				}
				select {
				case <-start:
				case <-time.After(4 * time.Second):
					t.Error("second claimant did not start")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if m["background"] == true {
					fmt.Fprint(w, backgroundQueued)
					return
				}
				fmt.Fprint(w, protocolResponseOK)
			})
			type reply struct {
				id         string
				background bool
				status     int
			}
			results := make(chan reply, 2)
			for idx, node := range []*gin999{f.a, f.b} {
				go func() {
					w, _ := node.do(t, "POST", "/v1/responses", f.key, wireMap{"model": "test-model", "input": "race", "store": true, "background": idx == 1})
					results <- reply{w.Header().Get("X-Request-Id"), idx == 1, w.Code}
				}()
			}
			a, b := <-results, <-results
			if b.status == 200 {
				a, b = b, a
			}
			if a.status != 200 || b.status != 502 || joined.Load() != 2 {
				t.Fatalf("conflicting claims %d and %d, sends %d", a.status, b.status, joined.Load())
			}
			var rows []struct {
				Registration string
				Background   bool
			}
			if err := f.db.Table("relay_response_references").Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].Registration != a.id || rows[0].Background != a.background {
				t.Fatalf("wrong registration count=%d err=%v", len(rows), err)
			}
		})
	}
}
