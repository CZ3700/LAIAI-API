import copy
import unittest

import check


class KernelPackage(unittest.TestCase):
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
