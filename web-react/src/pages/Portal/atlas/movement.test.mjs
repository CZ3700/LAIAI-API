import assert from 'node:assert/strict';
import test from 'node:test';
import { bodyLength, createRoute, lap, pose, spine, vertices } from './swim.ts';

const seeds = [1, 42, 813, 0xabcdef, 0xc0ffee, 0xffffffff];
const fps = 30;

test('The shark banks into successive turns at different distances from the rim', t => {
  let leastVariation = Infinity;
  for (const seed of seeds) {
    const route = createRoute(seed);
    const turns = [];
    let prev = spine(0, route)[0].x, dx = 0;
    for (let i = 1; i < lap * 20 * 5; i++) {
      const x = spine(i / 5, route)[0].x;
      if (dx * (x - prev) < 0) turns.push(Math.abs(prev));
      dx = x - prev;
      prev = x;
    }
    assert.ok(turns.length >= 38 && turns.length <= 42, 'no extra reversals inside a turn');
    leastVariation = Math.min(leastVariation, Math.max(...turns) - Math.min(...turns));
  }
  t.diagnostic(`Smallest range of turning distances in 20 laps: ${leastVariation.toFixed(4)}`);
  assert.ok(leastVariation > .11);
});

test('A fast change of heading does not twist the tail fin with every lateral beat', t => {
  const points = vertices.map(() => ({ x: 0, y: 0, z: 0 }));
  const tip = vertices.findIndex(v => v.along === 1);
  const lower = vertices.findIndex(v => v.along === .968 && v.down > 0);
  let maxTwist = 0, maxAccel = 0;
  // Include the steepest bank from a longer deterministic sweep.
  for (const [seed, start] of [[4214284812, 46963], [0xabcdef, 35], [42, 8]]) {
    const route = createRoute(seed);
    let prev, earlier, previousTilt;
    for (let i = 0; i <= 4 * fps; i++) {
      const time = start + i / fps;
      const bones = spine(time, route);
      const tilt = ['x', 'y', 'z'].map(k => bones[60].down[k] - bones[50].down[k]);
      pose(time, points, route);
      const upper = ['x', 'y', 'z'].map(k => points[tip][k]);
      const span = Math.hypot(...['x', 'y', 'z'].map(k => points[tip][k] - points[lower][k])) / bodyLength;
      assert.ok(span > .32 && span < .325, 'keep the swept fork intact');
      if (previousTilt) {
        maxTwist = Math.max(maxTwist, fps * Math.hypot(...tilt.map((v, j) => v - previousTilt[j])));
      }
      if (earlier) {
        maxAccel = Math.max(maxAccel, fps ** 2 * Math.hypot(...upper.map((v, j) => v - 2 * prev[j] + earlier[j])));
      }
      earlier = prev;
      prev = upper;
      previousTilt = tilt;
    }
  }
  t.diagnostic(`Tail tilt change ${maxTwist.toFixed(3)}/s, peak acceleration ${maxAccel.toFixed(3)} radii/s²`);
  assert.ok(maxTwist < 1.5);
  assert.ok(maxAccel < .8);
});
