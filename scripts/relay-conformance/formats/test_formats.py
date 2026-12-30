import copy
import unittest

from run import check, matrix, expected, definitions


class FormatsTest(unittest.TestCase):
    def setUp(self):
        self.cases = matrix(definitions())
        self.facts = expected(self.cases)

    def test_whole_registry(self):
        self.assertEqual(len(self.cases), 67)
        self.assertEqual(len(self.facts), 67 * 4)
        check(self.cases, self.facts[::-1])

    def test_refuse_lost_or_duplicated_positions(self):
        for rows in (
            self.facts[:1],
            self.facts[:-1],
            self.facts + [self.facts[0]],
            self.facts[:-1] + [self.facts[0]],
        ):
            with self.assertRaises(ValueError):
                check(self.cases, rows)

    def test_refuse_wrong_observation(self):
        for field in self.facts[0]:
            current = copy.deepcopy(self.facts)
            current[0][field] = "unexpected"
            with self.assertRaises(ValueError):
                check(self.cases, current)

    def test_refuse_undocumented_variant_or_route(self):
        for j in (0, 1, -1):
            copied = copy.deepcopy(definitions())
            copied[j][2] += "-v2"
            with self.assertRaises(ValueError):
                matrix(copied)
