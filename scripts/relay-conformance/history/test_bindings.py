import unittest

import bindings


class BindingsTests(unittest.TestCase):
    def test_only_retains_predefined_attributions(self):
        ev = dict(Action="output", Test="TestComputeAffinityKey/id", Output="key = private, want prefix old")
        self.assertEqual(bindings.attribution(ev), "affinity-prefix")
        self.assertIsNone(bindings.attribution(dict(ev, Action="pass")))
        self.assertIsNone(bindings.attribution(dict(ev, Output="other failure")))
        self.assertEqual(
            bindings.attribution(dict(ev, Output="TPM limiter must fail open on redis error")),
            "token-error-policy",
        )

    def test_disallows_changing_the_failure_expectation(self):
        source = 'func TestA(t *testing.T) {\n\tif !ok {\n\t\tt.Fatal("must pass")\n\t}\n}\n'
        with self.assertRaises(ValueError):
            bindings.check_assertions(source, source.replace("must pass", "expected rejection"))
        with self.assertRaises(ValueError):
            bindings.check_assertions(source, source.replace("if !ok", "if ok"))

    def test_bypass_is_explicitly_retired(self):
        cases = {
            bindings.PACKAGE + ":" + n: "f" for n in [*("TestX%d" % i for i in range(15)), bindings.GONE]
        }
        chosen = bindings.ported(cases)
        self.assertEqual(len(chosen), 15)
        self.assertNotIn(bindings.PACKAGE + ":" + bindings.GONE, chosen)
        cases.pop(bindings.PACKAGE + ":TestX0")
        with self.assertRaises(ValueError):
            bindings.ported(cases)

    def test_differences_never_become_original_results(self):
        old = {"status": "pass", "children": {"sub"}, "failures": [], "skipped": []}
        result = {bindings.PACKAGE + ":TestA": old}
        candidate = {k: {**old, "status": "fail", "failures": ["sub"]} for k in result}
        report = bindings.report(result, candidate, {k: "f" for k in result})
        self.assertFalse(report["matching"])
        self.assertNotIn("unchanged", report)
        self.assertEqual(report["rows"][0]["support"], "adapted-internal-api")
        self.assertEqual(report["rows"][0]["new_exceptions"], ["sub"])
