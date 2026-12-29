import test from 'node:test';
import assert from 'node:assert/strict';
import { createRoute } from './swim.ts';
import { createSharkRaster } from './whaleShark.ts';

// Use a controlled grayscale plate to isolate shading and sampling from the
// operating system's font rasterizer. No browser or canvas polyfill is needed.
function fixture() {
  const texture = new Uint8ClampedArray(1024 * 512 * 4);
  const pixels = new Uint8ClampedArray(416 * 416 * 4);
  const paint = createSharkRaster(true, createRoute(813), texture, pixels);
  return { texture, pixels, paint };
}

test('Dark skin holds midtone detail and preserves the pale markings through a bank', t => {
  const { texture, pixels, paint } = fixture();
  function distribution(tone) {
    texture.fill(tone);
    const levels = [];
    for (const time of [0, 2.5, 4, 9, 12.5, 27]) {
      paint(time);
      for (let i = 0; i < pixels.length; i += 4) {
        if (pixels[i + 3]) levels.push(pixels[i]);
      }
    }
    levels.sort((a, b) => a - b);
    const percentile = value => levels[Math.floor(levels.length * value)];
    return {
      spread: percentile(.9) - percentile(.1),
      mid: percentile(.5),
      clipped: levels.filter(value => value === 243).length / levels.length,
    };
  }
  const mantle = distribution(54), spots = distribution(245);
  t.diagnostic(`Mantle 10–90% spread: ${mantle.spread}, clipped spots: ${(spots.clipped * 100).toFixed(1)}%`);
  assert.ok(mantle.spread >= 47);
  assert.ok(spots.mid - mantle.mid > 105);
  assert.ok(spots.clipped < .15);
});

test('A subpixel change of pose does not make individual spots blink', t => {
  const { texture, pixels, paint } = fixture();
  for (let y = 0; y < 512; y++) {
    for (let x = 0; x < 1024; x++) {
      const spot = (x % 26 - 13) ** 2 + (y % 24 - 12) ** 2 < 45;
      texture[(y * 1024 + x) * 4] = spot ? 250 : 60;
    }
  }
  let jumps = 0, samples = 0;
  const previous = pixels.slice();
  for (let i = 0; i < 24; i++) {
    paint(i / 900);
    for (let j = 0; j < pixels.length; j += 4) {
      if (!previous[j + 3] || !pixels[j + 3]) continue;
      samples++;
      if (Math.abs(pixels[j] - previous[j]) > 100) jumps++;
    }
    previous.set(pixels);
  }
  t.diagnostic(`Large changes on visible skin: ${jumps}/${samples}`);
  assert.ok(samples > 200000);
  assert.ok(jumps / samples < .0002);
});
