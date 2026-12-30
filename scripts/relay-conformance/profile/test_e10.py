"""Negative controls for the local E10 comparison. All samples here are synthetic."""

import json
import tempfile
import unittest
from pathlib import Path

import e10


class Evidence(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.tests = self.root / "tests.txt"
        self.tests.write_text("".join(f"--- PASS: {name} (0.01s)\n" for name in e10.TESTS) + "PASS\n")
        self.bench = self.root / "bench.txt"
        self.pair = self.root / "paired.txt"

    def fixture(self, current_bytes=80, current_p95=95, smoke=False):
        repeats, n = (1, 64) if smoke else (10, 4096)
        (self.root / "run.json").write_text(json.dumps({"smoke": smoke}))
        rows = []
        for name in e10.BENCHMARKS:
            size = current_bytes if name.endswith("/current") else 100
            rows.append(f"{name}-2 100 80.5 ns/op {size} B/op 10 allocs/op\n" * repeats)
        self.bench.write_text("".join(rows) + "PASS\n")
        for mode in e10.MODES:
            report = "".join(line.splitlines(keepends=True)[0] for line in rows if f"/{mode}/" in line)
            (self.root / f"{mode}.txt").write_text(report + "PASS\n")
            for name in ("cpu", "mem"):
                (self.root / f"{mode}-{name}.pprof").write_bytes(b"synthetic")
            for kind in ("cpu", "inuse_space", "alloc_space", "alloc_objects"):
                (self.root / f"{mode}-{kind}.txt").write_text(f"Type: {kind}\n")
        self.pair.write_text(
            f"BenchmarkE10Paired-2 {n} 198 ns/op 95 copy-p95-ns {current_p95} current-p95-ns 100 B/op 10 allocs/op\n"
            * repeats + "PASS\n"
        )
        for i in range(repeats):
            (self.root / f"pairs-{i}.json").write_text(json.dumps([[95] * n, [current_p95] * n]))

    def test_nearest_rank_on_individual_calls(self):
        self.assertEqual(e10.p95(range(1, 101)), 95)
        self.assertEqual(e10.p95(range(1, 22)), 20)

    def test_inclusive_boundaries_and_independent_gates(self):
        self.fixture()
        self.assertEqual(e10.analyze(self.root)["status"], "PASS")
        self.fixture(current_bytes=81)
        self.assertEqual(e10.analyze(self.root)["status"], "FAIL")
        self.fixture(current_p95=96)
        self.assertEqual(e10.analyze(self.root)["status"], "FAIL")

    def test_wrong_or_incomplete_profile_invalidates_formal_run(self):
        self.fixture()
        (self.root / "observe-alloc_space.txt").write_text("Type: inuse_space\n")
        with self.assertRaises(ValueError):
            e10.analyze(self.root)
        self.fixture()
        (self.root / "plugin-mem.pprof").write_bytes(b"")
        with self.assertRaises(ValueError):
            e10.analyze(self.root)

    def test_smoke_cannot_certify(self):
        self.fixture(smoke=True)
        self.assertEqual(e10.analyze(self.root)["status"], "SMOKE")
        (self.root / "run.json").write_text('{"smoke":false}')
        with self.assertRaises(ValueError):
            e10.analyze(self.root)

    def test_missing_samples_wrong_cpu_and_skips_are_invalid(self):
        self.fixture()
        for path, old, new in [
            (self.bench, "BenchmarkE10Profile/plugin/SSE-2", "BenchmarkE10Profile/convert/SSE-2"),
            (self.bench, "-2 100", "-4 100"),
            (self.bench, "80.5 ns/op", "NaN ns/op"),
            (self.tests, "--- PASS: TestE10RawControl", "--- SKIP: TestE10RawControl"),
            (self.tests, "PASS\n", "FAIL\n"),
            (self.pair, "95 current-p95-ns", "1 current-p95-ns"),
        ]:
            with self.subTest(field=old):
                original = path.read_text()
                self.assertIn(old, original)
                path.write_text(original.replace(old, new, 1))
                with self.assertRaises(ValueError):
                    e10.analyze(self.root)
                path.write_text(original)
        (self.root / "pairs-0.json").write_text("[[1],[2]]")
        with self.assertRaises(ValueError):
            e10.analyze(self.root)


if __name__ == "__main__":
    unittest.main()
