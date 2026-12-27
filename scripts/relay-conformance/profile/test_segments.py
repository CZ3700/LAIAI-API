from copy import deepcopy
import unittest

from segments import breakdown


def sample():
    return (
        [dict(ref="t", written=1, valid=True, in_window=True, status=200, first_ns=9000000)],
        [[dict(kind="ingress", ref="t", at_ns=1000000, committed_ns=8000000, end_ns=11000000, status=200),
          dict(kind="transport", ref="t", at_ns=2000000, end_ns=7000000, status=200, error=False, writes=1)]],
    )


class Segments(unittest.TestCase):
    def test_uses_only_timestamps_on_the_same_process(self):
        clients, nodes = sample()
        warm = dict(nodes[0][1], ref="warm", writes=1)
        nodes.append([warm])
        result = breakdown(clients, nodes)
        self.assertEqual(result["offers"], 1)
        self.assertEqual(result["population"], {"one_dispatch": 1})
        self.assertEqual({k: s["95"] for k, s in result["ms"].items()}, {
            "before_transport": 1, "until_headers": 5, "headers_to_commit": 1, "after_commit": 3,
            "handler": 10, "client_first": 9,
        })

    def test_retains_misses_late_results_and_nonmatching_dispatches(self):
        for state in ("client_failure", "ingress", "not_dispatched", "multiple_dispatches",
                      "cross_node", "clock", "transport"):
            with self.subTest(state=state):
                clients, nodes = sample()
                if state == "client_failure":
                    clients[0]["in_window"] = False
                elif state == "ingress":
                    nodes[0].append(deepcopy(nodes[0][0]))
                elif state == "not_dispatched":
                    nodes[0].pop()
                elif state == "multiple_dispatches":
                    nodes[0].append(deepcopy(nodes[0][1]))
                elif state == "cross_node":
                    nodes.append([nodes[0].pop()])
                elif state == "clock":
                    nodes[0][0]["committed_ns"] = 12_000_000
                else:
                    nodes[0][1]["writes"] = 2
                result = breakdown(clients, nodes)
                self.assertEqual(result["population"], {state: 1})
                self.assertIsNone(result["ms"]["handler"])

    def test_no_duplicate_client_can_enter_a_quantile(self):
        clients, nodes = sample()
        with self.assertRaises(ValueError):
            breakdown(clients * 2, nodes)
        nodes[0][1]["end_ns"] = True
        self.assertEqual(breakdown(clients, nodes)["population"], {"clock": 1})
