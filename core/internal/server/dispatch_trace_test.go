package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

func TestE06MappingDispatchMetrics(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"result":{"text":%q,"stop":"stop"}}`, req.URL.Path)
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	v1 := f.publish(t, f.pkg(t, "1.0.0", "mapping", "", false), "")
	f.switchVersion(t, v1, "activate", 0, 200)
	v2 := f.publish(t, f.pkg(t, "2.0.0", "mapping", "", false), v1)
	for i, session := range []string{"pinned", "fresh", "pinned"} {
		if i == 1 {
			f.switchVersion(t, v2, "activate", 1, 200)
		}
		w := f.chat(t, session, textInput())
		if w.Code != 200 || !strings.Contains(w.Body.String(), []string{"/v1/", "/v2/", "/v1/"}[i]) {
			t.Fatalf("unexpected dispatch %d status %d", i, w.Code)
		}
	}
	var series []struct {
		Driver string
		Count  int
	}
	b, err := json.Marshal(f.srv.srv.relay.Metrics()["series"])
	if err != nil || json.Unmarshal(b, &series) != nil || len(series) != 1 || series[0].Driver != "mapping" || series[0].Count != 3 {
		t.Fatalf("unexpected adapter series %+v err=%v", series, err)
	}
}

func TestE06RealtimeUpgradeID(t *testing.T) {
	var hits atomic.Int32
	up := newMockRealtimeUpstream(t, func([]byte) (string, bool) {
		n := hits.Add(1)
		return strings.Replace(rtDoneFixture, `"usage"`, fmt.Sprintf(`"id":"resp_%d","usage"`, n), 1), n == 2
	})
	rig := newMediaRig(t, up.URL, 10)
	setupRealtimeChannel(t, rig.app, up.URL, "gpt-realtime")
	gw := newRealtimeTestServer(t, rig.app.engine)
	headers := http.Header{"Authorization": {"Bearer " + rig.key}, "X-Request-Id": {"external"}, "X-Trace-Id": {"trace"}}
	conn, res, err := websocket.DefaultDialer.Dial(wsURL(gw.URL, "/v1/realtime?model=gpt-realtime"), headers)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := conn.WriteJSON(map[string]string{"type": "response.create"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatal(err)
		}
	}
	_, _, _ = conn.ReadMessage()
	inv := waitInvocation(t, rig.peer, "org_id=? AND modality=?", rig.org, invocation.ModalityRealtime)
	rig.app.srv.relay.Rec.Close()
	id := res.Header.Get("X-Request-Id")
	if id != inv.RequestID || !strings.HasPrefix(id, "log_") || res.Header.Get("Authorization") != "" || inv.Attempts != 2 || hits.Load() != 2 {
		t.Fatalf("upgrade correlation=%t turns=%d calls=%d", id == inv.RequestID, inv.Attempts, hits.Load())
	}
	rows, err := invocation.LoadAttempts(t.Context(), rig.peer, rig.org, id)
	if err != nil || len(rows) != 2 || rows[0].Attempt != 1 || rows[1].Attempt != 2 {
		t.Fatalf("turns=%d err=%v", len(rows), err)
	}
}
