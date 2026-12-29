import copy
import unittest

import gaps


def sample():
    task = dict(id='local', phase='confirming', remote='', state='queued', artifacts=0,
                events=0, owner=True, version=2)
    return [
        dict(step=op, client=dict(id='local', http=status, phase='confirming', state='queued'),
             origin=[dict(accepted=True, http=0, method='POST', op='video')] if op == 'submit' else [],
             gateway=dict(tasks=[dict(id='unrelated'), task.copy()]))
        for op, status in (('submit', 202), ('repeat', 202), ('read_final', 200))]


class GapTests(unittest.TestCase):
    def test_one_unconfirmed_create(self):
        rows = sample()
        gaps.confirming(rows, repeat=True)
        gaps.confirming(rows[:1], repeat=False)
        for fault in ['double', 'missing', 'other', 'receipt', 'terminal', 'artifact', 'remote', 'owner', 'status']:
            trace = copy.deepcopy(rows)
            end = trace[-1]['gateway']['tasks'][-1]
            if fault == 'double':
                trace[1]['origin'] = trace[0]['origin']
            elif fault == 'missing':
                del trace[1]
            elif fault == 'other':
                end['id'] = 'someone-else'
            elif fault == 'receipt':
                trace[0]['origin'][0]['http'] = 200
            elif fault == 'terminal':
                end['events'] = 1
            elif fault == 'artifact':
                end['artifacts'] = 1
            elif fault == 'remote':
                end['remote'] = 'not-empty'
            elif fault == 'owner':
                end['owner'] = False
            elif fault == 'status':
                trace[1]['client']['http'] = 200
            with self.subTest(fault=fault), self.assertRaises(ValueError):
                gaps.confirming(trace, repeat=True)

    def test_partial_must_be_logged_for_this_request(self):
        step = dict(step='submit', client=dict(http=200, images=['one']), origin=[{}],
                    gateway=dict(ingress=[dict(request='mine')]))
        log = dict(request='mine', delivery='partial')
        data = dict(trace={'image.partial': [step]}, native=dict(logs=[log, dict(request='other')]))
        gaps.partial(data)
        for change in (dict(request='absent'), dict(delivery='delivered')):
            data['native']['logs'][0] = dict(log, **change)
            with self.assertRaises(ValueError):
                gaps.partial(data)
        data['native']['logs'][0] = log
        step['client']['images'].append('two')
        with self.assertRaises(ValueError):
            gaps.partial(data)

    def test_duplicate_or_absent_keys(self):
        for a in ([], [{'op': 'a'}, {'op': 'a'}], [{'op': 'b'}]):
            with self.assertRaises(ValueError):
                gaps.one(a, 'op', 'a')

    def test_no_automatic_credit_for_new_cases(self):
        with self.assertRaisesRegex(ValueError, 'unclassified'):
            gaps.explain('unknown', 'case', 'diff', {}, {})
        with self.assertRaisesRegex(ValueError, 'unclassified'):
            gaps.explain('mj.default.2', 'future', 'diff', {}, {})

    def test_registration_does_not_imply_delivery(self):
        record = dict(local=True, owner=True, posts=1, pending=True, confirmed=False)
        gaps.pending_mj(record)
        for change in (dict(pending=False), dict(posts=2), dict(owner=False), dict(confirmed=True)):
            with self.assertRaises(ValueError):
                gaps.pending_mj(dict(record, **change))

    def test_refusal_is_not_a_response_to_another_attempt(self):
        trace = [dict(step='submit', client={'http': 202}, origin=[{}]),
                 dict(step='remix', client={'http': 422}, origin=[])]
        gaps.disabled_video('video.remix', dict(settings=dict(workflow=1), trace={'video.remix': trace}))
        for code, origin in ((200, []), (422, [{}])):
            trace[1].update(client={'http': code}, origin=origin)
            with self.assertRaises(ValueError):
                gaps.disabled_video('video.remix', dict(settings=dict(workflow=1), trace={'video.remix': trace}))
