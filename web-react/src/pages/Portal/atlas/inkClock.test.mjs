import assert from 'node:assert/strict';
import test from 'node:test';
import { createInkLoop } from './useInk.ts';
import { globeRotation } from './globe.ts';
import { createRoute } from './swim.ts';

function frames() {
  const callbacks = new Map(), deltas = [];
  let id = 0;
  const loop = createInkLoop(dt => deltas.push(dt), {
    requestAnimationFrame(fn) { callbacks.set(++id, fn); return id; },
    cancelAnimationFrame(id) { callbacks.delete(id); },
  });
  return {
    loop, deltas,
    get pending() { return callbacks.size; },
    tick(now) {
      const pending = [...callbacks.values()];
      callbacks.clear();
      for (const cb of pending) cb(now);
    },
  };
}

test('Leaving the viewport or hiding the tab cancels work and resumes at exactly the previous pose', () => {
  const clock = frames();
  clock.loop.setActivity(true, true);
  clock.tick(850);
  clock.tick(866);
  clock.tick(883);
  assert.deepEqual(clock.deltas, [0, .033]);
  clock.loop.setActivity(false, true);
  clock.loop.refresh();
  assert.equal(clock.pending, 0);
  clock.loop.setActivity(true, true);
  clock.tick(90100);
  clock.tick(90134);
  assert.deepEqual(clock.deltas, [0, .033, 0, .034]);
});

test('Paused and reduced-motion renders are demand-driven, including a drag or theme switch', () => {
  const clock = frames();
  clock.loop.setActivity(true, false);
  clock.tick(250);
  assert.equal(clock.pending, 0);
  clock.loop.refresh();
  clock.loop.refresh();
  assert.equal(clock.pending, 1);
  clock.tick(800);
  assert.equal(clock.pending, 0);
  clock.loop.setActivity(true, true);
  clock.tick(5000);
  clock.tick(5034);
  clock.loop.setActivity(true, false);
  clock.tick(7000);
  assert.deepEqual(clock.deltas, [0, 0, 0, .034, 0]);
  assert.equal(clock.pending, 0);
});

test('Fast refresh screens do not do redundant raster work and long tasks do not cause a time jump', () => {
  const clock = frames();
  clock.loop.setActivity(true, true);
  for (let i = 0; i <= 120; i++) clock.tick(i * 1000 / 120);
  assert.equal(clock.deltas.length, 31);
  assert.ok(Math.abs(clock.deltas.reduce((a, b) => a + b) - 1) < 1e-6);
  clock.tick(2000);
  assert.ok(clock.deltas.at(-1) <= .064);
});

test('A new theme or list of model IDs keeps the angle chosen on this globe only', () => {
  const route = createRoute(42);
  const rotation = globeRotation(route);
  assert.equal(rotation.at(10), 85.5);
  rotation.begin(300, 100);
  rotation.move(210, 130, 600);
  rotation.end(350);
  assert.equal(rotation.at(10), 115.5);
  assert.equal(globeRotation(route).at(10), 115.5);
  assert.equal(globeRotation(createRoute(42)).at(10), 85.5);
  assert.equal(globeRotation(route).at(20), 130);
});

test('Momentum decays by elapsed animation time independent of redraws', () => {
  const start = () => {
    const rotation = globeRotation(createRoute(42));
    rotation.begin(300, 100);
    rotation.move(210, 130, 600);
    rotation.end(150);
    return rotation;
  };
  const a = start(), b = start();
  for (let i = 0; i < 60; i++) {
    const angle = a.at(i / 60);
    assert.equal(a.at(i / 60), angle);
  }
  assert.ok(Math.abs(a.at(1) - b.at(1)) < 1e-9);
});
