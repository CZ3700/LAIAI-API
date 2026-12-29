//go:build linux && packagedworker

package adapterhost

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// The release test host supplies the expected digest independently of the
// filesystem under test. No compiler or writable code tree is needed.
func TestPackagedWorker(t *testing.T) {
	config := Config{Worker: os.Getenv("LAIAI_TEST_WORKER"), SHA256: os.Getenv("LAIAI_TEST_WORKER_SHA256")}
	if !config.HasTrustedExecutable() {
		t.Fatal("missing or mismatched release worker")
	}
	checkLinuxWorkerLimits(t, config)
	checkIsolatedWorker(t, config)
	checkInheritedLimit(t, config)
}

func checkInheritedLimit(t *testing.T, config Config) {
	t.Helper()
	// Only the dedicated release test process temporarily reduces its soft
	// limit. Leave the hard limit untouched to detect any attempted raise.
	var old unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_DATA, &old); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setrlimit(unix.RLIMIT_DATA, &unix.Rlimit{Cur: 127 << 20, Max: old.Max}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := unix.Setrlimit(unix.RLIMIT_DATA, &old); err != nil {
			t.Fatal(err)
		}
	}()
	session, err := Open(t.Context(), config, testScript, strings.Repeat("b", 64), "chat.text")
	if session != nil {
		session.Close()
	}
	if !errors.Is(err, ErrIsolation) {
		t.Fatalf("inherited data limit was not respected: %v", err)
	}
}

func checkLinuxWorkerLimits(t *testing.T, config Config) {
	t.Helper()
	session, err := Open(t.Context(), config, testScript, strings.Repeat("b", 64), "chat.text")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	pid := session.cmd.Process.Pid
	info, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	if err != nil {
		t.Fatal(err)
	}
	var pages uint64
	if _, err := fmt.Sscan(string(info), &pages); err != nil {
		t.Fatal(err)
	}
	var as, data unix.Rlimit
	if err := unix.Prlimit(pid, unix.RLIMIT_AS, nil, &as); err != nil {
		t.Fatal(err)
	}
	if err := unix.Prlimit(pid, unix.RLIMIT_DATA, nil, &data); err != nil {
		t.Fatal(err)
	}
	// The Go runtime reserves PROT_NONE mappings before main. At least one
	// additional 64 MiB heap arena must still fit on the release test host.
	size := pages * uint64(os.Getpagesize())
	if size+(64<<20) > as.Cur || as.Max > 1536<<20 || data.Max > 128<<20 {
		t.Fatalf("insufficient headroom or missing cap: mapped=%d AS=%v DATA=%v", size, as, data)
	}
}
