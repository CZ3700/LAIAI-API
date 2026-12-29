package config

import (
	"testing"
	"time"
)

func TestConfigLoadRolesAndRuntimeKnobs(t *testing.T) {
	t.Setenv("LAIAI_DSN", "postgres://u:p@127.0.0.1:5432/db?sslmode=disable")
	t.Setenv("LAIAI_AUTH_SECRET", "0123456789abcdef0123456789abcdef")

	t.Run("default role all uses gateway pool and 600s stream limit", func(t *testing.T) {
		t.Setenv("LAIAI_ADAPTIVE_MODE", "")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.AdaptiveMode != "off" {
			t.Fatalf("unexpected adaptive work by default: %s", cfg.AdaptiveMode)
		}
		if cfg.Role != "all" || !cfg.ServesGateway() || !cfg.ServesAdmin() || !cfg.RunsWorker() {
			t.Fatalf("unexpected role flags: %+v", cfg.Role)
		}
		if cfg.DBMaxOpenConns != 128 || cfg.DBMaxIdleConns != 64 {
			t.Fatalf("pool = %d/%d, want 128/64", cfg.DBMaxOpenConns, cfg.DBMaxIdleConns)
		}
		if cfg.StreamMaxDuration != 600*time.Second || cfg.UpstreamFirstByteTimeout != 120*time.Second || cfg.StreamChunkIdleTimeout != 120*time.Second {
			t.Fatalf("timeouts = %s/%s/%s", cfg.StreamMaxDuration, cfg.UpstreamFirstByteTimeout, cfg.StreamChunkIdleTimeout)
		}
	})

	t.Run("worker role isolates pool defaults", func(t *testing.T) {
		t.Setenv("LAIAI_ROLE", "worker")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load worker: %v", err)
		}
		if cfg.ServesGateway() || cfg.ServesAdmin() || !cfg.RunsWorker() {
			t.Fatalf("unexpected worker role routing flags")
		}
		if cfg.DBMaxOpenConns != 32 || cfg.DBMaxIdleConns != 16 {
			t.Fatalf("worker pool = %d/%d, want 32/16", cfg.DBMaxOpenConns, cfg.DBMaxIdleConns)
		}
	})

	t.Run("invalid role fails", func(t *testing.T) {
		t.Setenv("LAIAI_ROLE", "invalid_role")
		if _, err := Load(); err == nil {
			t.Fatal("expected invalid role error")
		}
	})

	t.Run("gomemlimit and durations parse cleanly", func(t *testing.T) {
		t.Setenv("LAIAI_ROLE", "gateway")
		t.Setenv("LAIAI_STREAM_MAX_DURATION", "900")
		t.Setenv("LAIAI_UPSTREAM_FIRST_BYTE_TIMEOUT", "90s")
		t.Setenv("LAIAI_GOMEMLIMIT", "4GiB")
		t.Setenv("LAIAI_MAX_INFLIGHT_REQUESTS", "15000")
		t.Setenv("LAIAI_CHANNEL_MAX_CONCURRENT", "256")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load gateway: %v", err)
		}
		if cfg.StreamMaxDuration != 900*time.Second || cfg.UpstreamFirstByteTimeout != 90*time.Second {
			t.Fatalf("durations = %s/%s", cfg.StreamMaxDuration, cfg.UpstreamFirstByteTimeout)
		}
		if cfg.GoMemLimit != 4<<30 || cfg.GoGC != 200 {
			t.Fatalf("mem/gc = %d/%d, want %d/200", cfg.GoMemLimit, cfg.GoGC, int64(4)<<30)
		}
		if cfg.MaxInflightRequests != 15000 || cfg.ChannelMaxConcurrent != 256 {
			t.Fatalf("limits = %d/%d", cfg.MaxInflightRequests, cfg.ChannelMaxConcurrent)
		}
	})
}

func TestR06Config(t *testing.T) {
	t.Setenv("LAIAI_DSN", "postgres://localhost/unused")
	t.Setenv("LAIAI_AUTH_SECRET", "0123456789abcdef0123456789abcdef")
	for _, v := range []string{"1", "0", "4"} {
		t.Setenv("LAIAI_RELAY_MAX_DISPATCHES", v)
		cfg, err := Load()
		if v == "1" {
			if err != nil || cfg.DispatchLimit != 1 {
				t.Fatal("single dispatch switch broken")
			}
		} else if err == nil {
			t.Errorf("accepted %s", v)
		}
	}
}
