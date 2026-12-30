import copy
import unittest
from unittest.mock import patch

import check


class KernelPackage(unittest.TestCase):
    def test_isolated_image_fixture_excludes_other_settings(self):
        settings = {**check.VALUES, "LAIAI_ADAPTER_WORKER_SHA256": "b" * 64}
        services = {name: {"environment": {**settings, "LAIAI_DSN": "unused"}}
                    for name in ("core", "core-admin", "core-worker")}
        with patch.object(check, "expand", return_value={"services": services}):
            for invalid in ("", "a" * 63, "a" * 64 + "\nX=1"):
                with self.assertRaises(ValueError):
                    check.fixture(invalid)
            out = check.fixture("b" * 64)
            self.assertEqual(dict(line.split("=", 1) for line in out.splitlines()), settings)
            services["core-worker"]["environment"]["LAIAI_VENDOR_INGRESS"] = ""
            with self.assertRaises(ValueError):
                check.fixture("b" * 64)

    def test_migration_mode_requires_every_role_only(self):
        key = "LAIAI_MIGRATION_MODE"
        targets = ("core", "core-admin", "core-worker")
        for mode in ("auto", "verify", "", "verfy"):
            services = {name: {"environment": {key: mode}} for name in targets}
            services["postgres"] = {}
            stack = {"services": services}
            check.migration_mode(stack, True, mode)
            for name in targets:
                for change in (None, {}, {"environment": {key: "wrong"}}):
                    wrong = copy.deepcopy(stack)
                    if change is None:
                        del wrong["services"][name]
                    else:
                        wrong["services"][name] = change
                    with self.assertRaises(ValueError):
                        check.migration_mode(wrong, True, mode)
            services["postgres"] = {"environment": {key: mode}}
            with self.assertRaises(ValueError):
                check.migration_mode(stack, True, mode)

    def test_worker_must_be_delivered_without_granting_trust(self):
        source = (check.INFRA / "core.Dockerfile").read_text()
        check.image(source)
        for wrong in (source.replace(" /out/adapter-worker /out/migrate", " /out/migrate"),
                      source.replace("./cmd/adapter-worker", "./cmd/core"),
                      source.replace("0555", "0777"), source.replace("USER laiai", "USER root"),
                      source + "\nENV LAIAI_ADAPTER_WORKER=/app/adapter-worker\n"):
            with self.assertRaises(ValueError):
                check.image(wrong)

    def test_reject_missing_settings_or_changed_runtime(self):
        base = {"services": {"core": {"image": "pinned", "environment": {"LAIAI_ROLE": "all"}}}}
        merged = copy.deepcopy(base)
        merged["services"]["core"]["environment"].update(check.VALUES)
        check.compare(base, copy.deepcopy(merged), False, check.VALUES)
        for key in check.VALUES:
            wrong = copy.deepcopy(merged)
            del wrong["services"]["core"]["environment"][key]
            with self.assertRaises(ValueError):
                check.compare(base, wrong, False, check.VALUES)
        for change in ({"image": "changed"}, {"privileged": True}):
            wrong = copy.deepcopy(merged)
            wrong["services"]["core"].update(change)
            with self.assertRaises(ValueError):
                check.compare(base, wrong, False, check.VALUES)
