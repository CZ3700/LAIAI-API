import { strict as assert } from 'node:assert';
import test from 'node:test';
import { rangeLines } from './logRangeLabel.ts';

test('same date and region keeps seconds while sharing date and UTC offset', () => {
  assert.deepEqual(rangeLines('2026-12-29 00:00:00 (UTC+8)', '2026-12-29 23:59:59 (UTC+8)'), [
    '2026-12-29 (UTC+8)', '00:00:00 – 23:59:59',
  ]);
  assert.deepEqual(rangeLines('2026-12-29 04:03:02', '2026-12-29 05:04:03'), ['2026-12-29', '04:03:02 – 05:04:03']);
});
test('crossing midnight or DST keeps both full local timestamps', () => {
  for (const pair of [
    ['2026-12-29 23:59:59', '2026-12-30 00:00:00'],
    ['2025-11-02 01:15:00 (UTC-4)', '2025-11-02 01:15:00 (UTC-5)'],
  ]) assert.deepEqual(rangeLines(...pair), pair);
});
