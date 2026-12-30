//go:build unix

package migrate

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Use the actual image entrypoint with inert tools. No connection string
// or parent process environment is supplied to these shell processes.
func TestEntrypointMigrationMode(t *testing.T) {
	script, err := os.ReadFile("../../../infra/entrypoint.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("start", strings.ReplaceAll(string(script), "/app/", "./"))
	write("schema-doctor", "#!/bin/sh\necho check \"$@\"\nexit \"$CHECK_EXIT\"\n")
	write("migrate", "#!/bin/sh\necho migrate \"$@\"\n")
	write("core", "#!/bin/sh\necho start \"$@\"\n")
	const check = "check -read-only -dir ./migrations\n"
	const auto = "migrate -dir ./migrations\nstart\n"
	for _, tc := range []struct {
		name, setting, checkExit string
		wantExit                 int
		want                     string
	}{
		{"unset", "", "1", 0, auto},
		{"explicit", "auto", "1", 0, auto},
		{"matched", "verify", "0", 0, check + "start\n"},
		{"rejected", "verify", "1", 1, check},
		{"unavailable", "verify", "2", 2, check},
		{"unknown", "verfy", "0", 2, ""},
		{"empty", "", "0", 2, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "./start")
			cmd.Dir = dir
			cmd.Env = []string{"PATH=/usr/bin:/bin", "CHECK_EXIT=" + tc.checkExit}
			if tc.name != "unset" {
				cmd.Env = append(cmd.Env, "LAIAI_MIGRATION_MODE="+tc.setting)
			}
			var out, errout bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &errout
			err := cmd.Run()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.wantExit || out.String() != tc.want {
				t.Fatalf("state=%v err=%v stdout=%q stderr=%q", cmd.ProcessState, err, out.String(), errout.String())
			}
		})
	}
}
