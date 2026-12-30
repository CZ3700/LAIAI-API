package server

import (
	"context"
	"errors"
	"testing"
)

func TestE10GatewayWarmup(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)
	for _, tt := range []struct {
		role  string
		relay bool
		want  int
	}{
		{"all", true, 1},
		{"gateway", true, 1},
		{"admin", true, 0},
		{"worker", true, 0},
		{"gateway", false, 0},
	} {
		name := tt.role
		if !tt.relay {
			name += "-without-relay"
		}
		t.Run(name, func(t *testing.T) {
			s := &Server{db: db, role: tt.role}
			if tt.relay {
				s.relay = f.srv.relay
			}
			calls := 0
			err := s.warmCaches(t.Context(), func() {
				calls++
				if s.settingsCache.values["email_verification_enabled"] != "false" {
					t.Error("tokenizer initialized before settings were available")
				}
			})
			if err != nil || calls != tt.want || !s.settingsCache.enabled {
				t.Fatalf("warmup calls = %d, want %d, settings error = %v", calls, tt.want, err)
			}
		})
	}

	unexpected := func() { t.Error("unexpected tokenizer warmup") }
	for _, s := range []*Server{nil, {role: "gateway", relay: f.srv.relay}} {
		if err := s.warmCaches(t.Context(), unexpected); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.srv.warmCaches(ctx, unexpected); !errors.Is(err, context.Canceled) {
		t.Fatalf("settings cancellation lost: %v", err)
	}
}
