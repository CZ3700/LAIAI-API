import assert from 'node:assert/strict';
import test from 'node:test';
import { coast } from './coast.ts';
import { columns, project, terrain } from './projection.ts';
import { bodyLength, createRoute, frameSize, lap, pose, spine, vertices } from './swim.ts';

const mesh = () => vertices.map(() => ({ x: 0, y: 0, z: 0 }));
const distance = (a, b) => Math.hypot(a.x - b.x, a.y - b.y, a.z - b.z);
const seeds = [1, 2, 42, 813, 0x12345678, 0xabcdef, 0xc0ffee, 0xffffffff];
const land = terrain(coast);

function onLand(point, seconds) {
  const { lon, lat } = project(point.x, point.y);
  const x = Math.floor(((lon + 71 + seconds * 1.45) * 2) % columns);
  return land[Math.floor(2 * lat) * columns + x];
}

test('An opening broadside over water is repeatable after a pause, but varies between visits', () => {
  const directions = new Set();
  const depths = new Set();
  const points = mesh();
  for (const seed of seeds) {
    const route = createRoute(seed);
    const start = pose(0, points, route);
    assert.equal(onLand(start, 0), 0);
    const span = points[0].x - spine(0, route).at(-1).x;
    assert.ok(Math.abs(span) > .78 * bodyLength, 'the initial pose should be side-on');
    directions.add(Math.sign(span));
    depths.add(Math.sign(start.z));

    // Neither advancing the animation nor a redraw changes the route state.
    pose(170, points, route);
    assert.deepEqual(pose(0, points, route), start);
    assert.deepEqual(spine(91, createRoute(seed)), spine(91, route));
  }
  assert.equal(directions.size, 2);
  assert.equal(depths.size, 2);
});

test('No two successive passes trace the same course or run at a fixed speed', t => {
  const fps = 5;
  const passes = 12;
  let maxLandShare = 0;
  for (const seed of seeds) {
    const route = createRoute(seed);
    const previousPass = [];
    let slow = Infinity, fast = 0, overLand = 0, previous;
    for (let pass = 0; pass < passes; pass++) {
      let displacement = 0;
      for (let i = 0; i < lap * fps; i++) {
        const time = pass * lap + i / fps;
        const center = spine(time, route)[30];
        overLand += onLand(center, time);
        if (pass) {
          const p = previousPass[i];
          displacement += Math.hypot(center.x - p.x, center.y - p.y);
        }
        if (previous) {
          const speed = distance(center, previous) * fps;
          slow = Math.min(slow, speed);
          fast = Math.max(fast, speed);
        }
        previous = previousPass[i] = center;
      }
      if (pass) assert.ok(displacement / (lap * fps) > .055, 'consecutive passes must differ visibly');
    }
    assert.ok(slow > .05 && fast < .35 && fast / slow > 1.4, 'a variable pace without stalling');
    maxLandShare = Math.max(maxLandShare, overLand / (lap * passes * fps));
  }
  assert.ok(maxLandShare < .4, 'the shark should mostly cross lightly printed ocean');
  t.diagnostic(`Max share of time above land: ${(100 * maxLandShare).toFixed(1)}%`);
});

test('The entire mesh stays in frame across long swims, including tight banks', t => {
  assert.equal(bodyLength / 2, .315);
  const points = mesh();
  let radius = 0, extent = 0, shortest = Infinity, frames = 0;
  function checkPose(route, time) {
    const center = pose(time, points, route);
    let left = Infinity, right = -Infinity, top = Infinity, bottom = -Infinity;
    for (const p of points) {
      radius = Math.max(radius, p.x * p.x + p.y * p.y);
      extent = Math.max(extent, Math.abs(p.x - center.x), Math.abs(p.y - center.y));
      left = Math.min(left, p.x);
      right = Math.max(right, p.x);
      top = Math.min(top, p.y);
      bottom = Math.max(bottom, p.y);
    }
    shortest = Math.min(shortest, Math.max(right - left, bottom - top));
    frames++;
  }
  for (const seed of seeds) {
    const route = createRoute(seed);
    for (let i = 0; i < lap * 8 * 10; i++) checkPose(route, i / 10);
  }
  // Extreme fin and tail poses from a longer sweep of the same trajectory.
  checkPose(createRoute(1988249659), 22302.3015);
  checkPose(createRoute(665 * 2803691277), 11460.0665);
  t.diagnostic(`${frames} frames, ${points.length} vertices, max radius ${Math.sqrt(radius).toFixed(4)}, max extent ${extent.toFixed(4)}`);
  assert.ok(Math.sqrt(radius) < .99, 'fins need clearance from the globe boundary');
  assert.ok(extent < frameSize / 2 - .005, 'the local raster must fit the entire animal');
  assert.ok(shortest > bodyLength * .4, 'a head-on turn should retain a visible silhouette');
});

test('Every joint retains its length and every mesh vertex turns continuously across nominal laps', t => {
  const fps = 60;
  let prev = mesh(), next = mesh(), step = 0;
  for (const seed of seeds.slice(0, 4)) {
    const route = createRoute(seed);
    pose(0, prev, route);
    for (let frame = 1; frame <= fps * lap * 2; frame++) {
      const time = frame / fps;
      const joints = spine(time, route);
      for (let j = 1; j < joints.length; j++) {
        assert.ok(Math.abs(distance(joints[j], joints[j-1]) - bodyLength / (joints.length - 1)) < 1e-10);
      }
      pose(time, next, route);
      for (let i = 0; i < next.length; i++) step = Math.max(step, distance(next[i], prev[i]));
      [prev, next] = [next, prev];
    }
  }
  t.diagnostic(`Max step at ${fps} fps: ${step.toFixed(4)}`);
  assert.ok(step < .01, 'no point should jump more than 1% of a radius per sample');
});
