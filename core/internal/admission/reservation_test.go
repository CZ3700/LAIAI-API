package admission

import (
	"encoding/json"
	"errors"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"testing"
)

func TestR10RecoverTokenWindow(t *testing.T) {
	for _, shared := range []bool{false, true} {
		name := "local"
		if shared {
			name = "redis"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			source := &Windows{}
			recovery := &Windows{}
			if shared {
				source.Redis = testredis.Start(t)
				recovery.Redis = source.Redis
			}
			limits := []Limit{{"tenant", 100, 60}, {"model", 110, 60}}
			rec, code := source.Reserve(ctx, "hold", limits, 80, true)
			if code != 0 {
				t.Fatal(code)
			}
			b, err := json.Marshal(rec.TokenReservation())
			if err != nil {
				t.Fatal(err)
			}
			var receipt TokenReservation
			if err = json.Unmarshal(b, &receipt); err != nil {
				t.Fatal(err)
			}
			if !shared {
				if !errors.Is(recovery.ReconcileReservation(ctx, &receipt, 0), ErrSettlement) {
					t.Fatal("local receipt reconciled on a different owner")
				}
				recovery = source
			}
			bad := receipt
			bad.Keys = append([]string(nil), receipt.Keys...)
			bad.Keys[len(bad.Keys)-1] = "other:counter"
			if !errors.Is(recovery.ReconcileReservation(ctx, &bad, 0), ErrSettlement) {
				t.Fatal("foreign key accepted")
			}
			if err := recovery.ReconcileReservation(ctx, &receipt, 30); err != nil {
				t.Fatal(err)
			}
			if err := recovery.ReconcileReservation(ctx, &receipt, 0); err != nil {
				t.Fatal(err)
			}
			if _, code := source.Reserve(ctx, "overflow", limits, 71, true); code != 429 {
				t.Fatalf("duplicate refund %v", code)
			}
			extra, code := source.Reserve(ctx, "fill", limits, 70, true)
			if code != 0 {
				t.Fatal(code)
			}
			if err := recovery.ReconcileReservation(ctx, extra.TokenReservation(), 0); err != nil {
				t.Fatal(err)
			}
			if _, code := source.Reserve(ctx, "final", limits, 70, true); code != 0 {
				t.Fatal(code)
			}
		})
	}
}
