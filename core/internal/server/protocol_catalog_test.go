package server

import (
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestP01EvidenceAndRoutePriority(t *testing.T) {
	s, db := setupRelayServer(t)
	chat, a := captureUpstream(t, protocolChatOK)
	setupChannelAndPrice(t, s, chat.URL)
	key, _ := seedUserWithCredit(t, s, "catalog-evidence@example.com", "10")
	directory := func(query string) wireMap {
		t.Helper()
		w, out := s.do(t, "GET", "/v1/capabilities?model=test-model&"+query, key, nil)
		if w.Code != 200 || strings.Contains(w.Body.String(), "fixture-1") || strings.Contains(w.Body.String(), chat.URL) {
			t.Fatalf("invalid capability directory %d %v", w.Code, out)
		}
		return out
	}
	for _, q := range []string{"operation=chat&requires=stream", "operation=chat&requires=arbitrary", "operation=responses&requires=tools", "operation=responses&requires=text"} {
		d := directory(q)
		if (d["support"] != "unknown" && d["support"] != "unsupported") || d["verified"] != false || d["evidence_date"] != "" {
			t.Errorf("unverified %s: %v", q, d)
		}
	}
	if err := db.Exec("UPDATE channels SET priority=100 WHERE base_url=?", chat.URL).Error; err != nil {
		t.Fatal(err)
	}
	native, b := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, s, native.URL)
	p := responsesProfile("responses", "tools", "tools.web_search_preview")
	testProfile(t, s, native.URL, p)
	q := "operation=responses&requires=text"
	if d := directory(q); d["support"] != "native" || d["verified"] != true {
		t.Fatalf("missing evidence: %v", d)
	}
	w, out := s.do(t, "POST", "/v1/responses", key, wireMap{"model": "test-model", "input": "hello"})
	if w.Code != 200 || out["id"] != "resp_a" || len(a.Load().(wireMap)) != 0 || b.Load().(wireMap)["input"] != "hello" {
		t.Errorf("priority overrode verified transport: status=%d sent=%v / %v", w.Code, a.Load(), b.Load())
	}
	// Change a child credential while keeping the legacy channel mirror
	// intact and leaving the ordinary hot route cache populated.
	rotated, err := testKeyring(t).Encrypt("test-replacement-account")
	if err != nil {
		t.Fatal(err)
	}
	if result := db.Exec("UPDATE channel_credentials SET credential_enc=?,fingerprint=? WHERE channel_id IN (SELECT id FROM channels WHERE base_url=?)", rotated, relay.CredentialFingerprint("test-replacement-account"), native.URL); result.Error != nil || result.RowsAffected != 1 {
		t.Fatalf("rotation failed %v rows=%d", result.Error, result.RowsAffected)
	}
	for _, drop := range []bool{false, true} {
		if drop {
			s.srv.relay.InvalidateCache(relay.KindChannel, "")
		}
		a.Store(wireMap{})
		b.Store(wireMap{})
		d := directory("operation=responses&requires=tools.web_search_preview")
		w, _ := s.do(t, "POST", "/v1/responses", key, managedSearch())
		if d["verified"] != false || d["support"] == "native" || w.Code < 400 || len(a.Load().(wireMap))+len(b.Load().(wireMap)) != 0 {
			t.Errorf("stale credential was trusted (after invalidation=%t) directory=%v status=%d", drop, d, w.Code)
		}
	}
	// The catalog must not continue using a cached key after its model grant
	// is revoked, even before a distributed invalidation arrives.
	if err := db.Exec("UPDATE api_keys SET model_limits='elsewhere'").Error; err != nil {
		t.Fatal(err)
	}
	w, _ = s.do(t, "GET", "/v1/capabilities?model=test-model&"+q, key, nil)
	if w.Code != 403 {
		t.Errorf("stale key authority %d", w.Code)
	}
}

func TestP01EndpointChangeBeforeCacheRefresh(t *testing.T) {
	s, db := setupRelayServer(t)
	up, sent := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, s, up.URL)
	p := responsesProfile("responses", "tools", "tools.web_search_preview")
	testProfile(t, s, up.URL, p)
	key, _ := seedUserWithCredit(t, s, "endpoint-change@example.com", "10")
	w, _ := s.do(t, "POST", "/v1/responses", key, managedSearch())
	if w.Code != 200 {
		t.Fatal("could not populate route cache")
	}
	sent.Store(wireMap{})
	if err := db.Exec(`UPDATE channels SET header_override='{"x-project":"rotated"}'`).Error; err != nil {
		t.Fatal(err)
	}
	w, _ = s.do(t, "POST", "/v1/responses", key, managedSearch())
	if w.Code < 400 || len(sent.Load().(wireMap)) != 0 {
		t.Errorf("stale target used before invalidation: %d", w.Code)
	}
}
