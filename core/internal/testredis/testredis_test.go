package testredis

import (
	"errors"
	"os/exec"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestStart(t *testing.T) {
	for _, mode := range []string{"auto", "embedded"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "embedded" {
				t.Setenv("PATH", t.TempDir())
			}
			_, installed := exec.LookPath("redis-server")
			a, b := Start(t), Start(t)
			if a.Options().Addr == b.Options().Addr {
				t.Fatal("shared Redis address")
			}
			if installed == nil && a.Options().Network != "unix" {
				t.Fatal("external Redis must only listen on a private socket")
			}
			if err := a.Set(t.Context(), "only-a", 1, time.Minute).Err(); err != nil {
				t.Fatal(err)
			}
			if err := b.Get(t.Context(), "only-a").Err(); !errors.Is(err, redis.Nil) {
				t.Fatalf("separate instances required: %v", err)
			}
			n, err := a.Eval(t.Context(), `return redis.call("INCR", KEYS[1])`, []string{"only-a"}).Int()
			if err != nil || n != 2 {
				t.Fatalf("Lua script returned %d: %v", n, err)
			}
			t.Logf("backend %s", a.Options().Network)
		})
	}
}
