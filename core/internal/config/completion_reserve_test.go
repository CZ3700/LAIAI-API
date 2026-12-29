package config

import "testing"

func TestR14CompletionReserveConfig(t *testing.T) {
	t.Setenv("LAIAI_DSN", "postgres://local@localhost/relay")
	t.Setenv("LAIAI_AUTH_SECRET", "0123456789abcdef0123456789abcdef")
	for _, tc := range []struct {
		role, value, limit string
		enabled, invalid   bool
	}{
		{"all", "", "128", false, false},
		{"gateway", "0", "1", false, false},
		{"gateway", "1", "4", true, false},
		{"all", "1", "128", true, false},
		{"admin", "1", "3", false, false},
		{"worker", "1", "2", false, false},
		{"gateway", "1", "3", false, true},
		{"all", "2", "128", false, true},
		{"all", "invalid", "128", false, true},
	} {
		t.Run(tc.role+"_"+tc.value+"_"+tc.limit, func(t *testing.T) {
			t.Setenv("LAIAI_ROLE", tc.role)
			t.Setenv("LAIAI_DB_MAX_OPEN_CONNS", tc.limit)
			t.Setenv("LAIAI_DB_COMPLETION_RESERVE", tc.value)
			c, err := Load()
			if tc.invalid {
				if err == nil {
					t.Fatal("invalid completion reserve accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.DBCompletionReserve != tc.enabled {
				t.Fatal("unexpected reserve mode")
			}
		})
	}
}
