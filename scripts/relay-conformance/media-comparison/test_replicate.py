from copy import deepcopy
from pathlib import Path
from unittest import TestCase

import replicate_compare as rep
import run
import workload as w


class ReplicateControls(TestCase):
    def test_registration(self):
        self.assertEqual(
            run.gateway_env(Path("/tmp"), "http://127.0.0.1:55550", "replicate", 4)["G2_PROFILE"], "replicate"
        )
        self.assertEqual(len(rep.CASES), len(set(rep.CASES)))
        self.assertNotEqual(rep.request("flat"), rep.request("nested"))
        self.assertEqual(rep.expected("flat"), rep.expected("nested"))
        self.assertEqual(rep.expected("flat"), rep.expected("extra"))
        self.assertEqual(rep.expected("flat"), rep.expected("mixed"))
        self.assertEqual(rep.expected("flat"), rep.expected("repeated"))
        self.assertEqual(len({rep.digest(case) for case in rep.CASES}), len(rep.CASES))

    def test_submission(self):
        native = rep.expected("flat")
        for obj in (native, dict(native, num_outputs=1)):
            self.assertTrue(rep.matches("flat", w.encode(dict(input=obj))))
        for obj in (
            dict(input=native),
            dict(native, seed=4),
            dict(native, num_outputs=2),
            dict(native, num_images=2),
            dict(native, extra_fields=native),
            dict(native, output_quality=0),
        ):
            self.assertFalse(rep.matches("flat", w.encode(dict(input=obj))))
        for case in rep.INVALID:
            self.assertFalse(rep.matches(case, w.encode(dict(input=native))))

    def test_direct(self):
        with rep.origin() as origin:
            control = rep.direct(origin)
        rep.check_direct(control)
        self.assertNotIn(w.UPSTREAM, str(control))
        self.assertEqual([c["op"] for c in control["pending"]], ["submit", "poll"])
        for key in control:
            broken = deepcopy(control)
            broken[key] = []
            with self.assertRaises(ValueError):
                rep.check_direct(broken)

    def test_rejects_a_substituted_url_or_failure(self):
        valid = w.encode(dict(created=123, data=[dict(url=rep.DELIVERY)]))
        headers = {"content-type": "application/json"}
        self.assertTrue(rep.client(200, headers, valid)["delivered"])
        self.assertFalse(rep.client(502, headers, valid)["delivered"])
        self.assertFalse(rep.client(200, dict(headers, location="/elsewhere"), valid)["delivered"])
        for body in (
            dict(data=[dict(url="https://other.invalid/out.png")]),
            dict(data=[dict(url=rep.DELIVERY), dict(url=rep.DELIVERY)]),
            dict(error="no", data=[dict(url=rep.DELIVERY)]),
            dict(data=[]),
            {},
        ):
            self.assertFalse(rep.client(200, headers, w.encode(body))["delivered"])
