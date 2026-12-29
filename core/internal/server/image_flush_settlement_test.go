package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

type checkFirstImageWrite struct {
	closeOnFinalFlush
	before func()
}

func (w checkFirstImageWrite) Write(body []byte) (int, error) {
	if w.Body.Len() == 0 {
		w.before()
	}
	return w.ResponseRecorder.Write(body)
}

// A media charge is for the actual upstream images. A failed client flush
// neither retries generation nor changes the number of images captured.
func TestM11ImageFlushSettlement(t *testing.T) {
	cases := []struct {
		count    int
		fail     bool
		delivery string
	}{{2, false, "delivered"}, {2, true, "failed"}, {1, false, "partial"}, {1, true, "failed"}}
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if i >= len(cases) || r.URL.Path != "/images/generations" {
			t.Error("unexpected image dispatch")
			w.WriteHeader(500)
			return
		}
		data := `{"url":"https://assets.invalid/a.png"}`
		if cases[i].count == 2 {
			data += `,{"url":"https://assets.invalid/b.png"}`
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"data":[`+data+`],"metadata":"`+strings.Repeat("m", 16384)+`"}`)
	}))
	defer up.Close()
	f := newMediaRig(t, up.URL, 60)
	setupImagesChannel(t, f.app, up.URL)
	key := issueControlledKey(t, f.app, f.token, map[string]any{"quota_limit": "1"})
	seen := map[string]bool{"": true}
	ids := make([]string, len(cases))
	actualImages := 0
	for i, tc := range cases {
		actualImages += tc.count
		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequestWithContext(ctx, "POST", "/v1/images/generations", strings.NewReader(`{"model":"img-test","prompt":"two lighthouses","n":2}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		started := false
		before := func() {
			started = true
			id := rec.Header().Get("X-Request-Id")
			var settled bool
			err := f.peer.Raw(`SELECT count(*)=1 AND bool_and(h.status=1 AND h.captured_amount=0.04*?
                AND a.held_amount=0 AND a.posted_balance=5000-0.04*?
                AND k.used_amount=0.04*? AND k.daily_quota_used=k.used_amount
                AND k.weekly_quota_used=k.used_amount AND k.monthly_quota_used=k.used_amount)
                FROM ledger_holds h JOIN ledger_accounts a ON a.id=h.account_id
                JOIN api_keys k ON k.org_id=a.org_id AND k.quota_limit=1
                WHERE h.idempotency_key=? AND a.org_id=?`, tc.count, actualImages, actualImages, "img:"+id, f.org).Scan(&settled).Error
			if err != nil || !settled {
				t.Errorf("case %d body started before settlement, err=%v", i, err)
			}
		}
		f.app.engine.ServeHTTP(checkFirstImageWrite{closeOnFinalFlush{rec, cancel, tc.fail}, before}, req)
		flushed := ctx.Err() != nil && rec.Flushed
		cancel()
		ids[i] = rec.Header().Get("X-Request-Id")
		if !started || seen[ids[i]] || rec.Code != 200 || strings.Count(rec.Body.String(), "assets.invalid/") != tc.count ||
			rec.Header().Get("Content-Length") != strconv.Itoa(rec.Body.Len()) || !flushed {
			t.Errorf("case %d status=%d flushed=%v length=%d", i, rec.Code, flushed, rec.Body.Len())
		}
		seen[ids[i]] = true
	}
	f.app.srv.relay.Rec.Close()
	if calls.Load() != int32(len(cases)) {
		t.Fatalf("dispatch count %d", calls.Load())
	}
	var correctQuota bool
	if err := f.peer.Raw(`SELECT count(*)=1 AND bool_and(used_amount=0.24 AND daily_quota_used=0.24
        AND weekly_quota_used=0.24 AND monthly_quota_used=0.24)
        FROM api_keys WHERE org_id=? AND quota_limit=1`, f.org).Scan(&correctQuota).Error; err != nil || !correctQuota {
		t.Errorf("expected one charge per generated image after release, err=%v", err)
	}
	for i, tc := range cases {
		var rows []struct {
			Terminal, Delivery, ErrorFamily string
			CanceledUs                      int64
		}
		if err := f.peer.Table("invocation_attempts").Where("request_id=?", ids[i]).Find(&rows).Error; err != nil || len(rows) != 1 ||
			rows[0].Terminal != "completed" || rows[0].Delivery != tc.delivery || (rows[0].ErrorFamily == "client") != tc.fail || (!tc.fail && rows[0].CanceledUs != 0) {
			t.Errorf("case %d trace=%+v err=%v", i, rows, err)
		}
		var balanced bool
		err := f.peer.Raw(`SELECT count(*)=1 AND bool_and(l.attempts=1 AND l.completion_tokens=?
            AND l.cost_usd=0.04*l.completion_tokens AND h.status=1 AND h.amount=0.08
            AND h.captured_amount=l.cost_usd AND j.delta=-l.cost_usd
            AND a.held_amount=0 AND a.posted_balance=4999.76)
            FROM logs l JOIN ledger_holds h ON h.idempotency_key='img:'||l.request_id
            JOIN ledger_accounts a ON a.id=h.account_id AND a.org_id=l.org_id
            JOIN ledger_journal j ON j.hold_id=h.id AND j.account_id=a.id AND j.kind='capture'
            WHERE l.request_id=? AND l.org_id=?`, tc.count, ids[i], f.org).Scan(&balanced).Error
		if err != nil || !balanced {
			t.Errorf("case %d expected single itemized charge, err=%v", i, err)
		}
	}
}
