package server

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
)

func TestE08CaptureOff(t *testing.T) {
	f, db, _, session, key := setupStage2Server(t)
	var events bytes.Buffer
	f.srv.relay.Log = slog.New(slog.NewJSONHandler(&events, nil))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"code":"bad_request","message":"capture-canary-error","param":"https://example.invalid/file?sig=capture-canary-url"},"usage":{"opaque":"capture-canary-usage"}}`)
	}))
	defer upstream.Close()
	setupChannelAndPrice(t, f, upstream.URL)
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"test-model","messages":[{"role":"user","content":"capture-canary-prompt"},{"role":"assistant","tool_calls":[{"id":"t1","type":"function","function":{"name":"x","arguments":"{\"x\":\"capture-canary-arg\"}"}}]}]}`))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Referer", "https://app.invalid/path?token=capture-canary-ref#capture-canary-fragment")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.engine.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	f.srv.relay.Rec.Close()
	check := func(part, text string) {
		t.Helper()
		if strings.Contains(text, "capture-canary") {
			t.Errorf("unexpected cleartext in %s", part)
		}
	}
	var hot invocation.Invocation
	if err := db.Where("request_id = ?", w.Header().Get("X-Request-Id")).First(&hot).Error; err != nil {
		t.Fatal(err)
	}
	if hot.UpstreamErrorCode != "bad_request" {
		t.Errorf("missing error class %q", hot.UpstreamErrorCode)
	}
	check("logs", fmt.Sprintf("%+v", hot))
	check("logger", events.String())
	if c := buildProbeInvocationContent(false, nil, nil, []byte(`{"error":{"message":"capture-canary-probe"}}`), pricing.UsageTokens{}, false, ""); c != nil {
		check("probe", fmt.Sprint(c))
	}
	csv, _ := f.do(t, "GET", "/api/v1/logs/export", session, nil)
	if csv.Code != 200 || !strings.Contains(csv.Body.String(), hot.RequestID) {
		t.Fatalf("export %d %s", csv.Code, csv.Body)
	}
	check("export", csv.Body.String())
	now := time.Now().UTC()
	if err := db.Model(&invocation.Invocation{}).Where("id = ?", hot.ID).Update("created_at", now.AddDate(0, 0, -90)).Error; err != nil {
		t.Fatal(err)
	}
	if n, err := invocation.ArchiveOldInvocations(t.Context(), db, time.UTC, now, 30, 10); err != nil || n != 1 {
		t.Fatalf("archive %d, %v", n, err)
	}
	var cold invocation.InvocationArchive
	if err := db.First(&cold, hot.ID).Error; err != nil {
		t.Fatal(err)
	}
	check("archive", fmt.Sprintf("%+v", cold))
}

func TestE06AttemptTrace(t *testing.T) {
	var good atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		good.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"ok","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
	}))
	defer up.Close()
	down := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("closed upstream ran") }))
	down.Close()
	r := newMediaRig(t, up.URL, 30)
	setupTwoChannels(t, r.app, down.URL, up.URL)
	other, _ := seedUserSession(t, r.app, "trace-b@example.com")
	var ids []string
	for range 2 {
		w, _ := mediaReq(r.app, "POST", "/v1/chat/completions", r.key, `{"model":"test-model","messages":[{"role":"user","content":"secret-customer-prompt"}],"max_tokens":8}`, map[string]string{"X-Request-ID": "log_external", "X-Trace-ID": "trace-42", "X-User-ID": strings.Repeat("x", 512)})
		id := w.Header().Get("X-Request-ID")
		if w.Code != 200 || id == "log_external" || !strings.HasPrefix(id, "log_") || w.Header().Get("X-Trace-ID") != "trace-42" {
			t.Fatalf("wrong request identity %q status=%d %.128s", id, w.Code, w.Body.String())
		}
		if w.Header().Get("X-User-ID") != "" {
			t.Error("unbounded external value was reflected")
		}
		ids = append(ids, id)
	}
	if ids[0] == ids[1] || good.Load() != 2 {
		t.Fatalf("ids=%v calls=%d", ids, good.Load())
	}
	r.app.srv.relay.Rec.Close()
	for _, id := range ids {
		inv := waitInvocation(t, r.db, "request_id=?", id)
		if inv.Attempts != 2 || inv.OrgID != r.org || inv.Status != "success" {
			t.Fatalf("unexpected completion %d %d %s", inv.Attempts, inv.OrgID, inv.Status)
		}
		var n int
		if err := r.db.Raw("SELECT count(*) FROM logs WHERE request_id=?", id).Scan(&n).Error; err != nil || n != 1 {
			t.Fatalf("logical calls=%d %v", n, err)
		}
		var events []struct {
			RequestID, Terminal, Delivery, Effect, RetryReason, Operation, AdapterVersion string
			Attempt, EventSeq, RouteRevision, ReleasedUs, FirstContentUs, FirstWriteUs    int64
		}
		if err := r.db.Raw("SELECT * FROM invocation_attempts WHERE request_id=? ORDER BY attempt,event_seq", id).Scan(&events).Error; err != nil || len(events) != 2 {
			t.Fatalf("events=%+v err=%v", events, err)
		}
		a, b := events[0], events[1]
		if a.Attempt != 1 || b.Attempt != 2 || a.EventSeq != 1 || b.EventSeq != 1 || a.Effect != "not_sent" || a.RetryReason != "connect" || a.Terminal != "failed" || a.Delivery != "none" || a.Operation != "chat" || a.AdapterVersion == "" || a.RouteRevision == 0 || b.RouteRevision != a.RouteRevision || b.Terminal != "completed" || b.Delivery != "delivered" || b.FirstContentUs <= 0 || b.FirstWriteUs < b.FirstContentUs || b.ReleasedUs < b.FirstWriteUs {
			t.Fatalf("invalid chain %+v", events)
		}
		path := fmt.Sprintf("/api/v1/logs/%d/attempts", inv.ID)
		w, _ := r.app.do(t, "GET", path, r.token, nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "completed") || strings.Contains(w.Body.String(), "secret-") || strings.Contains(w.Body.String(), "127.0.0.1") || strings.Contains(w.Body.String(), "trace-42") {
			t.Fatalf("trace read %d %.110s", w.Code, w.Body.String())
		}
		w, _ = r.app.do(t, "GET", path, other, nil)
		if w.Code != 404 || strings.Contains(w.Body.String(), id) {
			t.Fatalf("cross-tenant read %d", w.Code)
		}
	}
}

func TestE06PartitionBoundaries(t *testing.T) {
	r := newMediaRig(t, "http://127.0.0.1:1", 1)
	db := r.db.WithContext(t.Context())
	if err := invocation.MaintainAttempts(t.Context(), r.db); err != nil {
		t.Fatal(err)
	}
	first := time.Now().UTC().Truncate(24 * time.Hour)
	for _, prefix := range []string{"log_", "tsk_"} {
		for _, stamp := range []time.Time{first.Add(-time.Millisecond), first, first.Add(24 * time.Hour)} {
			// The production ULID generator is monotonic even if a clock
			// rolls back. Build fixtures without modifying its process state.
			var encoded [10]byte
			ms := stamp.UnixMilli()
			for i := 9; i >= 0; i-- {
				encoded[i] = "0123456789abcdefghjkmnpqrstvwxyz"[ms&31]
				ms >>= 5
			}
			id := prefix + string(encoded[:]) + strings.Repeat("0", 16)
			a := invocation.Attempt{OrgID: r.org, RequestID: id, Attempt: 1, EventSeq: 1, ReleasedUs: 1, Terminal: "unknown"}
			if err := db.Create(&a).Error; err != nil {
				t.Fatalf("%s: %v", stamp, err)
			}
			if db.Create(&a).Error == nil {
				t.Fatal("duplicate event identity accepted")
			}
			var name string
			if err := db.Raw("SELECT tableoid::regclass::text FROM invocation_attempts WHERE request_id=?", id).Scan(&name).Error; err != nil || !strings.HasSuffix(name, stamp.Format("20060102")) {
				t.Fatalf("day %s -> %q (%v)", stamp, name, err)
			}
			if rows, e := invocation.LoadAttempts(t.Context(), db, r.org+1, id); e != nil || len(rows) > 0 {
				t.Fatalf("tenant filter failed %v", e)
			}
		}
	}
	rec := r.app.srv.relay.Rec
	rec.PauseAttempts(true)
	rec.RecordAttempt(invocation.Attempt{OrgID: r.org, RequestID: idgen.NewLogID(), Attempt: 1, EventSeq: 1})
	rec.PauseAttempts(false)
	rec.RecordAttempt(invocation.Attempt{OrgID: r.org, RequestID: "caller_supplied", Attempt: 1, EventSeq: 1})
	rec.Close()
	var n int64
	if err := db.Table("invocation_attempts").Count(&n).Error; err != nil || n != 6 || rec.AttemptDrops() != 1 {
		t.Fatalf("rows=%d dropped=%d %v", n, rec.AttemptDrops(), err)
	}
}

func TestE06TaskLink(t *testing.T) {
	a := newMockArk(t)
	r := newMediaRig(t, a.srv.URL, 20)
	w, o := createMedia(r, "origin", mediaBody)
	again, _ := createMedia(r, "origin", mediaBody)
	var initial string
	if err := r.db.Raw("SELECT initial_request_id FROM task_runs WHERE task_id=?", o["id"]).Scan(&initial).Error; err != nil || initial == "" || initial != w.Header().Get("X-Request-Id") || initial == again.Header().Get("X-Request-Id") {
		t.Fatalf("task link status=%d/%d origin=%q %v", w.Code, again.Code, initial, err)
	}
	r.other.srv.taskService.PollOnce(t.Context())
	r.other.srv.taskService.PollOnce(t.Context())
	var n int64
	if err := r.db.Table("logs").Where("org_id=?", r.org).Count(&n).Error; err != nil || n > 1 {
		t.Fatalf("poll generated calls %d, %v", n, err)
	}
}

type slowClientWriter struct{ http.ResponseWriter }

func (w slowClientWriter) Flush()                      { w.ResponseWriter.(http.Flusher).Flush() }
func (w slowClientWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w slowClientWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("visible-token")) {
		time.Sleep(40 * time.Millisecond)
	}
	return w.ResponseWriter.Write(p)
}

func TestE07RealStream(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		time.Sleep(10 * time.Millisecond)
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		time.Sleep(10 * time.Millisecond)
		io.WriteString(w, ": heartbeat\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\"}}]}\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(70 * time.Millisecond)
		io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"visible-token\"}}]}\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	rig := newMediaRig(t, up.URL, 20)
	setupTwoChannels(t, rig.app, up.URL, up.URL)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { rig.app.engine.ServeHTTP(slowClientWriter{w}, r) }))
	defer server.Close()
	req, err := http.NewRequestWithContext(t.Context(), "POST", server.URL+"/v1/chat/completions", strings.NewReader(`{"model":"test-model","messages":[{"role":"user","content":"question"}],"max_tokens":12,"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+rig.key)
	start := time.Now()
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var first time.Duration
	scan := bufio.NewScanner(resp.Body)
	for scan.Scan() {
		if strings.Contains(scan.Text(), "visible-token") {
			first = time.Since(start)
		}
	}
	resp.Body.Close()
	if scan.Err() != nil || resp.StatusCode != 200 || first < 110*time.Millisecond {
		t.Fatalf("client status=%d first=%v err=%v", resp.StatusCode, first, scan.Err())
	}
	rig.app.srv.relay.Rec.Close()
	rows, err := invocation.LoadAttempts(t.Context(), rig.db, rig.org, resp.Header.Get("X-Request-ID"))
	if err != nil || len(rows) != 1 {
		t.Fatalf("events=%d err=%v", len(rows), err)
	}
	a := rows[0]
	if a.FirstByteUs < a.DispatchUs+7000 || a.FirstContentUs < a.FirstByteUs+60000 || a.FirstWriteUs < a.FirstContentUs+35000 || a.ReleasedUs < a.LastWriteUs || a.Terminal != "completed" || a.Delivery != "delivered" {
		t.Fatalf("bad phases %+v", a)
	}
	t.Logf("client first content %v, server first byte/valid/written us %d/%d/%d", first, a.FirstByteUs, a.FirstContentUs, a.FirstWriteUs)
	w, _ := rig.app.do(t, "GET", "/internal/relay/metrics", rig.token, nil)
	if w.Code == 200 {
		t.Fatal("ordinary member read private diagnostics")
	}
	w, _ = rig.app.doAdmin(t, "GET", "/internal/relay/metrics", nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "test-model") || strings.Contains(w.Body.String(), a.RequestID) || !strings.Contains(w.Body.String(), "delivery_lag") {
		t.Fatalf("invalid diagnostics %d %.140s", w.Code, w.Body.String())
	}
	rig.app.srv.relay.CountersOnly(true)
	w, _ = rig.app.doAdmin(t, "GET", "/internal/relay/metrics", nil)
	if strings.Contains(w.Body.String(), "histograms") {
		t.Fatal("histograms enabled during rollback")
	}
}
