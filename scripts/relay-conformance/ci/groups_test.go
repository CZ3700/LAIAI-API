package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestPackageBatches(t *testing.T) {
	const other = "example.org/service"
	const nested = "github.com/laiai/laiai-next/core/internal/adapterhost/wire"
	for _, tc := range []struct {
		label  string
		pkgs   []string
		want   [][]string
		server bool
	}{
		{"all", []string{adapterHost, other, server, nested}, [][]string{{other, nested}, {adapterHost}}, true},
		{"worker", []string{adapterHost}, [][]string{{adapterHost}}, false},
		{"server", []string{server}, nil, true},
		{"ordinary", []string{other, nested}, [][]string{{other, nested}}, false},
		{"worker-and-server", []string{server, adapterHost}, [][]string{{adapterHost}}, true},
		{"empty", nil, nil, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			batches, hasServer := packageBatches(tc.pkgs)
			if hasServer != tc.server || !slices.EqualFunc(batches, tc.want, slices.Equal[[]string]) {
				t.Fatalf("package selection %v, server=%t", batches, hasServer)
			}
		})
	}
}

func TestGroupInventory(t *testing.T) {
	g, err := testGroups("TestD\nExampleFoo\nTestC\nBenchmarkIgnored\nTestB\nFuzzSeed\nTestA\n", 3)
	if err != nil || fmt.Sprint(g) != "[[ExampleFoo TestB] [FuzzSeed TestC] [TestA TestD]]" {
		t.Fatalf("unexpected groups %v err=%v", g, err)
	}
	large, err := testGroups("TestB\nTestA\n", 24)
	if err != nil || len(large) != 2 || !slices.Equal(large[0], []string{"TestA"}) {
		t.Fatalf("extra groups %v err=%v", large, err)
	}
	for _, list := range []string{"", "TestX\nTestX", "TestA\nunexpected", "BenchmarkX", "TestA|TestB", "TestX/child", "TestA\nskipped TestB"} {
		if _, err := testGroups(list, 4); err == nil {
			t.Fatal("accepted invalid inventory")
		}
	}
	if _, err := testGroups("TestA", 0); err == nil {
		t.Fatal("invalid group count")
	}
}

func TestGroupReceipts(t *testing.T) {
	run := `{"Action":"run","Test":"TestA"}`
	pass := `{"Action":"pass","Test":"TestA"}`
	skip := `{"Action":"skip","Test":"TestA"}`
	other := `{"Action":"run","Test":"TestExtra"}`
	failed := `{"Action":"fail","Test":"TestA/case"}`
	ok := `{"Action":"pass"}`
	child := `{"Action":"pass","Test":"TestA/sub"}`
	noise := `{"Action":"output","Test":"TestA","Output":"PRIVATE-CONTENT"}`
	var summary strings.Builder
	check := func(events ...string) (int, error) {
		t.Helper()
		summary.Reset()
		return receipts(strings.NewReader(strings.Join(events, "\n")), []string{"TestA"}, &summary, ".")
	}
	if n, err := check(run, noise, child, pass, ok); err != nil || n != 0 || summary.Len() != 0 {
		t.Fatalf("pass %d %v", n, err)
	}
	privateChild := `{"Action":"skip","Test":"TestA/PRIVATE-CONTENT"}`
	if n, err := check(run, noise, privateChild, skip, ok); err != nil || n != 1 || summary.String() != "server skipped: TestA\n" {
		t.Fatalf("skip %d %v", n, err)
	}
	for _, stream := range [][]string{
		{run, pass}, {run, ok}, {pass, ok}, {pass, run, ok}, {run, run, pass, ok},
		{run, pass, skip, ok}, {run, pass, other, ok}, {run, failed, pass, ok},
		{run, noise, `{"Action":"fail"}`}, {run, pass, ok, ok}, {ok, run, pass},
		{run, pass, ok, "bad-event"}, {run, pass, ok, noise},
		{run, `{"Action":"run","Test":"TestExtra/case"}`, pass, ok},
		{run, skip}, {run, skip, ok, noise},
	} {
		if _, err := check(stream...); err == nil || strings.Contains(err.Error(), "PRIVATE-CONTENT") || summary.Len() != 0 {
			t.Fatal("invalid run accepted or raw output disclosed")
		}
	}
}

func TestCompiledGroup(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"TestGroupInventory", "TestGroupReceipts"}
	if n, err := runGroup(bin, ".", names); err != nil || n != 0 {
		t.Fatalf("real test stream, skipped=%d err=%v", n, err)
	}
	if _, err := runGroup(bin, ".", []string{"TestMissingFromBinary"}); err == nil {
		t.Fatal("zero executed tests accepted")
	}
}

func TestGroupFailureSites(t *testing.T) {
	const name = "TestGroupFailureSites"
	const probe = "LAIAI_GROUP_FAILURE_FIXTURE"
	if os.Getenv(probe) == "1" {
		t.Run("PRIVATE-FIRST", func(t *testing.T) { t.Log("private success") })
		t.Run("PRIVATE-SECOND", func(t *testing.T) { t.Error("PRIVATE-ASSERTION") })
		return
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(probe, "1")
	_, err = runGroup(bin, ".", []string{name})
	if err == nil {
		t.Fatal("failure accepted")
	}
	report := err.Error()
	if !strings.Contains(report, "server test failed: "+name+" child=2 sites=groups_test.go:") ||
		strings.Contains(strings.ToLower(report), "private") {
		t.Fatal("missing assertion location or raw data in failure report")
	}
}

func TestGroupLocationFiltering(t *testing.T) {
	var stream, summary strings.Builder
	stream.WriteString(`{"Action":"run","Test":"TestA"}
{"Action":"run","Test":"TestA/PRIVATE"}
{"Action":"output","Test":"TestA","Output":"groups_test.go:10: parent"}
{"Action":"output","Test":"TestA/PRIVATE","Output":"PRIVATE_test.go:11: no such source"}
{"Action":"output","Test":"TestA/PRIVATE","Output":"/PRIVATE/groups_test.go:12: absolute"}
{"Action":"output","Test":"TestA/PRIVATE","Output":"../groups_test.go:13: parent"}
{"Action":"output","Test":"TestA/PRIVATE","Output":"groups_test.go:12345678: out of range"}
{"Action":"output","Test":"TestA/PRIVATE","Output":"groups.go:14: not a test"}
{"Action":"output","Test":"TestA/PRIVATE","Output":"groups_test.go:0: invalid"}
{"Action":"output","Test":"TestA/PRIVATE","Output":"groups_test.go:20: duplicate"}
`)
	for i := 20; i <= 30; i++ {
		fmt.Fprintf(&stream, `{"Action":"output","Test":"TestA/PRIVATE","Output":"  groups_test.go:%d: PRIVATE"}`+"\n", i)
	}
	stream.WriteString(`{"Action":"fail","Test":"TestA/PRIVATE"}`)
	_, err := receipts(strings.NewReader(stream.String()), []string{"TestA"}, &summary, ".")
	locations := "groups_test.go:20,groups_test.go:21,groups_test.go:22,groups_test.go:23," +
		"groups_test.go:24,groups_test.go:25,groups_test.go:26,groups_test.go:27"
	if err == nil || err.Error() != "server test failed: TestA child=1 sites="+locations || summary.Len() != 0 {
		t.Fatal("unexpected or missing locations in child report")
	}
}

func TestGroupPollTiming(t *testing.T) {
	const top = "TestM03Leases"
	const leaf = top + "/1000_without_wakeups"
	const sample = "   media_m03_test.go:160: POLL_SAMPLE p95_ns=1950000001 max_ns=2200000000\n"
	const want = "m03-poll tasks=1000 slots=16 p95_ns=1950000001 max_ns=2200000000\n"
	run := func(test, action string, lines ...string) string {
		t.Helper()
		var stream, summary strings.Builder
		write := func(kind, label, output string) {
			t.Helper()
			if err := json.NewEncoder(&stream).Encode(map[string]string{"Action": kind, "Test": label, "Output": output}); err != nil {
				t.Fatal(err)
			}
		}
		write("run", top, "")
		write("run", test, "")
		for _, line := range lines {
			write("output", test, line)
		}
		write(action, test, "")
		write("pass", top, "")
		write("pass", "", "")
		_, err := receipts(strings.NewReader(stream.String()), []string{top}, &summary, ".")
		if (err != nil) != (action == "fail") || err != nil && strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal("unexpected poll verdict or unfiltered diagnostic")
		}
		return summary.String()
	}
	for _, action := range []string{"pass", "fail"} {
		if run(leaf, action, sample) != want {
			t.Fatal("missing numeric poll timing")
		}
	}
	for _, malformed := range []string{
		sample + "PRIVATE", "PRIVATE" + sample, strings.Replace(sample, "160:", "0:", 1),
		strings.Replace(sample, "media_m03", "media_m04", 1),
		strings.Replace(sample, "1950000001", "0", 1), strings.Replace(sample, "2200000000", "9999999999999", 1),
		strings.Replace(sample, "2200000000", "42", 1),
	} {
		if run(leaf, "fail", malformed) != "" {
			t.Fatal("unexpected measurement")
		}
	}
	if run(leaf+"/PRIVATE", "fail", sample) != "" || run(leaf, "skip", sample) != "" || run(leaf, "pass", sample, sample) != "" {
		t.Fatal("ambiguous or unrelated measurement")
	}
}

func TestGroupProviderWindow(t *testing.T) {
	const top = "TestSpecR10SharedRates"
	const sample = "    media_review_test.go:299: PROVIDER_SAMPLE statuses=202,202,429,503 minutes=1 used=2 before=2 after=2\n"
	const want = "r10-provider statuses=202,202,429,503 minutes=1 used=2 before=2 after=2\n"
	run := func(name, action string, samples ...string) string {
		t.Helper()
		var stream, summary strings.Builder
		enc := json.NewEncoder(&stream)
		write := func(test, kind, output string) {
			t.Helper()
			if err := enc.Encode(map[string]string{"Action": kind, "Test": test, "Output": output}); err != nil {
				t.Fatal(err)
			}
		}
		base, _, child := strings.Cut(name, "/")
		write(base, "run", "")
		if child {
			write(name, "run", "")
		}
		for _, line := range samples {
			write(name, "output", line)
		}
		write(name, action, "")
		if child {
			write(base, "pass", "")
		}
		write("", "pass", "")
		_, err := receipts(strings.NewReader(stream.String()), []string{base}, &summary, ".")
		if (err != nil) != (action == "fail") || err != nil && strings.Contains(err.Error(), "PRIVATE") ||
			strings.Contains(summary.String(), "PRIVATE") {
			t.Fatal("unexpected verdict or raw provider detail")
		}
		return summary.String()
	}
	if run(top, "pass", sample) != want {
		t.Fatal("missing dispatch outcome")
	}
	bad := "media_review_test.go:275: PROVIDER_SAMPLE statuses=202,202,202,503 minutes=2 used=3 before=3 after=3"
	if run(top, "fail", "PRIVATE", bad) != "r10-provider statuses=202,202,202,503 minutes=2 used=3 before=3 after=3\n" {
		t.Fatal("lost pre-disconnect evidence")
	}
	for _, line := range []string{
		sample + "PRIVATE", "PRIVATE" + sample, strings.Replace(sample, "299:", "0:", 1),
		strings.Replace(sample, "media_review", "other", 1), strings.Replace(sample, "429", "999", 1),
		strings.Replace(sample, "2 after", "2 PRIVATE after", 1), strings.Replace(sample, "used=2", "used=20", 1),
		strings.Replace(sample, "503", "PRIVATE", 1), strings.Replace(sample, "1 used", "-1 used", 1),
	} {
		if run(top, "fail", line) != "" {
			t.Fatal("unexpected provider diagnostics")
		}
	}
	if run(top+"/PRIVATE", "fail", sample) != "" || run("TestAnother", "pass", sample) != "" ||
		run(top, "pass", sample, sample) != "" || strings.Contains(run(top, "skip", sample), "r10-provider") {
		t.Fatal("sample outside its single completed fixture")
	}
}
