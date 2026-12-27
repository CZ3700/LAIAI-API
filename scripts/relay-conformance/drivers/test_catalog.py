import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import catalog
import run
import retrieval


class DriverCoverage(unittest.TestCase):
    def setUp(self):
        self.samples = {}
        for suite, spec in catalog.SUITES.items():
            for p in spec.profiles():
                operation = p.get("operation", suite)
                cases = {}
                for arm in catalog.ARMS:
                    n = len(retrieval.cases(p, arm == "direct")) if spec is retrieval else (3 if arm == "direct" else 5)
                    cases[arm] = (n, n)
                self.samples[p["id"], operation] = (p["provider"], cases)
        ids = {k for k, _ in self.samples} | set(catalog.OUTSIDE)
        self.names = {k: f"label{k}" for k in ids}

    def test_distinguishes_operation_and_channel(self):
        text, summary = catalog.render(self.names, self.samples)
        self.assertEqual(60, summary["labels"])
        self.assertEqual(44, summary["observed_labels"])
        self.assertEqual(48, summary["operations"])
        self.assertEqual(16, len(summary["outside"]))
        self.assertEqual(44, summary["fully_met_for_tested_operations"]["candidate"])
        self.assertIn("spark_ws", text)
        self.assertIn("coze_chat", text)
        self.assertIn("scoped/coze_chat", text)
        self.assertIn("scoped/dify_chat", text)
        self.assertIn("dify_chat", text)
        self.assertIn("bedrock_bearer", text)
        self.assertIn("vertex_express", text)
        self.assertEqual(61, len(text.splitlines()))
        self.assertIn("ollama", text)
        self.assertIn("rerank", text)

    def test_failure_in_second_dialect_is_retained(self):
        self.samples[4, "ollama"][1]["candidate"] = (4, 5)
        self.samples[38, "rerank"][1]["new_api"] = (3, 8)
        text, summary = catalog.render(self.names, self.samples)
        self.assertEqual(43, summary["fully_met_for_tested_operations"]["candidate"])
        self.assertEqual(43, summary["fully_met_for_tested_operations"]["new_api"])
        self.assertIn("4/5", text)
        self.assertIn("3/8", text)
        self.assertNotIn(4, summary["outside"])

    def test_missing_registration_or_bad_control(self):
        dropped = self.samples.copy()
        del dropped[49,"scoped"]
        self.assertRaises(ValueError, catalog.render, self.names, dropped)
        self.assertRaises(ValueError, catalog.render, self.names, dict(list(self.samples.items())[1:]))
        self.samples[4, "ollama"][1]["direct"] = (2, 3)
        self.assertRaises(ValueError, catalog.render, self.names, self.samples)

    def test_no_revision_mixing(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            with patch.object(run, "verify", side_effect=ValueError("evidence differs")) as check:
                self.assertRaises(ValueError, catalog.collect, dict.fromkeys(catalog.SUITES, root), "a" * 40)
                check.assert_called_once_with(root, "a" * 40, run)
