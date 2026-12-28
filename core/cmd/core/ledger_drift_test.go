package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
)

func TestLogAccountDrift(t *testing.T) {
	for _, missing := range []bool{true, false} {
		var buf bytes.Buffer
		log := slog.New(slog.NewJSONHandler(&buf, nil))
		logAccountDrift(log, ledger.AccountDrift{AccountID: 18, OrgID: 231, Type: ledger.AccountUserCredit, MissingAccount: missing, HeldDerived: decimal.NewFromInt(2)})
		var details map[string]any
		if err := json.Unmarshal(buf.Bytes(), &details); err != nil {
			t.Fatal(err)
		}
		if details["account"] != float64(18) || details["held_derived"] != "2" || details["posted_derived"] != "0" || details["level"] != "ERROR" {
			t.Fatalf("amounts: %v", details)
		}
		for _, key := range []string{"org", "type", "held_drift", "posted_drift", "held_stored", "posted_stored"} {
			if _, ok := details[key]; ok == missing {
				t.Fatalf("field %s with missing=%t: %v", key, missing, details)
			}
		}
		if missing && details["msg"] != "LEDGER ACCOUNT MISSING — manual reconcile needed" {
			t.Fatal(details)
		}
		if !missing && (details["msg"] != "LEDGER DRIFT DETECTED — manual reconcile needed" || details["held_drift"] != "-2") {
			t.Fatal(details)
		}
	}
}
