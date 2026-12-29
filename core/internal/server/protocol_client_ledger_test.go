package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

// Use only a synthetic, connection-local marker in this test listener.
// No relay middleware, capacity hooks, or upstream payloads are replaced.
// The Codex fixture is single-lane, so its invocation order is the turn order.
func fixtureGateway(t *testing.T, s *gin999, stub *protocolStub, key string) http.Handler {
	t.Helper()
	w, proof := s.do(t, "GET", "/v1/capabilities?model=gpt-4o-mini&operation=responses.ws&requires=prewarm,previous_response_id", key, nil)
	verified := w.Code == 200 && proof["support"] == "native" && proof["verified"] == true
	if !verified {
		t.Fatalf("missing WS enrollment status=%d result=%v", w.Code, proof)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket := websocket.IsWebSocketUpgrade(r)
		event := wireMap{"side": "gateway", "path": r.URL.Path, "ws": socket}
		if socket && r.URL.Path == "/v1/responses" {
			connection := fmt.Sprintf("https://fixture-ws-%d.invalid", stub.gatewaySockets.Add(1))
			r.Header.Set("Referer", connection)
			event["connection"] = connection
			event["prewarm_declared"] = verified
		}
		stub.record(event)
		s.engine.ServeHTTP(w, r)
	})
}

func clientLedger(s *gin999) ([]wireMap, error) {
	var rows []invocation.Invocation
	err := s.srv.db.Select("request_id,referer,model,status,usage_source,prompt_tokens,completion_tokens,cost_usd").Where("referer LIKE ?", "https://fixture-ws-%.invalid").Order("id ASC").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]wireMap, 0, len(rows))
	for _, r := range rows {
		out = append(out, wireMap{"request_id": r.RequestID, "connection": r.Referer, "model": r.Model, "status": r.Status, "usage_source": r.UsageSource,
			"input_tokens": r.PromptTokens, "output_tokens": r.CompletionTokens, "cost_usd": r.CostUSD.String()})
	}
	return out, nil
}

// The recorder flushes asynchronously. Publish only complete snapshots to a
// separate file so that asynchronous writes cannot shift client trace offsets.
func publishClientLedger(dir string, s *gin999, count int) (int, error) {
	rows, err := clientLedger(s)
	if err != nil || len(rows) == count {
		return count, err
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return count, err
	}
	path := filepath.Join(dir, "ledger.json")
	if err := os.WriteFile(path+".tmp", data, 0600); err != nil {
		return count, err
	}
	return len(rows), os.Rename(path+".tmp", path)
}
