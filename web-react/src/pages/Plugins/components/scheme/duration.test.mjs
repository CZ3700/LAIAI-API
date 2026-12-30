import test from 'node:test';
import assert from 'node:assert/strict';
import { durationStops, isDurationParam, snapDuration } from './duration.ts';

test('a provider list is discrete, including automatic duration and range metadata', () => {
  const stops = durationStops({ key: 'duration', options: [-1, 5, '10', 12, 12], min: 1, max: 30 });
  assert.deepEqual(stops, [-1, 5, 10, 12]);
  assert.equal(snapDuration(9, stops), 10);
  assert.equal(snapDuration(-1, stops), -1);
  assert.deepEqual(durationStops({ key: 'duration', options: [5, 10] }), [5, 10]);
  assert.deepEqual(durationStops({ key: 'duration', options: ['adaptive'] }), []);
});

test('bounded sliders follow the provider step and do not imply support for zero seconds', () => {
  assert.deepEqual(durationStops({ key: 'duration', min: 4, max: 10, step: 2 }), [4, 6, 8, 10]);
  assert.deepEqual(durationStops({ key: 'duration', min: -1, max: 3 }), [-1, 1, 2, 3]);
  assert.equal(durationStops({ key: 'duration', min: 4, max: 30 }).length, 27);
  assert.equal(isDurationParam({ key: 'timestamp' }), false);
  assert.deepEqual(durationStops({ key: 'seed', options: [3, 4, 7] }), []);
});
