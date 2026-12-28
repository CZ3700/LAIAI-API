package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/migrate"
)

func newPGWorkerGateway(t *testing.T, upstream string) *extensionFixture {
	t.Helper()
	db := openIsolatedPGTestDB(t)
	priv := testAdapterSigningKey(t, true)
	if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	mediaSQL(t, db, `INSERT INTO ext_settings(name,value) VALUES('email_verification_enabled','false') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	return configureExtensionFixture(t, upstream, priv, mediaServer(t, db, "all"), db)
}

func TestE02WorkerFailureDiagnostics(t *testing.T) {
	cases := []struct{ stimulus, code, terminal, family string }{
		{"runawayEvent", "adapter_transform_timeout", "timeout", "timeout"},
		{"fault", "adapter_transform_failed", "failed", "invalid"},
		{"invalid", "adapter_output_invalid", "failed", "invalid"},
	}
	var sent atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(sent.Add(1)) - 1
		if i >= len(cases) {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"result\":{\"text\":\"prefix\",\"stop\":\"\"}}\n\n")
		fmt.Fprintf(w, "data: {\"result\":{\"text\":%q,\"stop\":\"stop\"}}\n\ndata: [DONE]\n\n", cases[i].stimulus)
	}))
	defer up.Close()
	f := newPGWorkerGateway(t, up.URL)
	id := f.publish(t, f.pkg(t, "1.0.0", "js", extensionScript, true), "")
	f.switchVersion(t, id, "activate", 0, 200)
	body := textInput()
	body["stream"] = true
	ids := make([]string, len(cases))
	for i, c := range cases {
		w := f.chat(t, "", body)
		ids[i] = w.Header().Get("X-Request-ID")
		s := w.Body.String()
		if w.Code != 200 || !strings.Contains(s, "prefix-1") || !strings.Contains(s, "upstream stream ended abnormally") ||
			strings.Contains(s, "[DONE]") || strings.Contains(s, c.code) || strings.Contains(s, "do-not-echo") || strings.Contains(s, "hidden") {
			t.Errorf("sample %d: public stream contract changed, status %d", i, w.Code)
		}
	}
	f.srv.srv.relay.Rec.Close()
	if int(sent.Load()) != len(cases) {
		t.Fatalf("unexpected dispatch count %d", sent.Load())
	}
	for i, c := range cases {
		var got struct {
			Code, Terminal, Family, Delivery string
			Count                            int
			Committed                        bool
		}
		err := f.db.Raw(`SELECT l.upstream_error_code AS code, a.terminal, a.error_family AS family, a.delivery,
            a.committed, count(*) OVER () AS count FROM logs l JOIN invocation_attempts a
            ON a.request_id=l.request_id AND a.org_id=l.org_id WHERE l.request_id=? AND l.status='upstream_error'`, ids[i]).Scan(&got).Error
		if err != nil {
			t.Fatal(err)
		}
		if got.Count != 1 || got.Code != c.code || got.Terminal != c.terminal || got.Family != c.family || got.Delivery != "partial" || !got.Committed {
			t.Errorf("sample %d: rows=%d valid code=%t terminal=%s family=%s delivery=%s committed=%t", i, got.Count, got.Code == c.code, got.Terminal, got.Family, got.Delivery, got.Committed)
		}
	}
}
