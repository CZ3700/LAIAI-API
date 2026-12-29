import assert from 'node:assert/strict';
import test from 'node:test';
import { getAntdThemeTokens } from './tokens.ts';

function luminance(hex) {
  assert.match(hex, /^#[0-9a-f]{6}$/i);
  const [r, g, b] = hex.slice(1).match(/../g).map(part => {
    const c = parseInt(part, 16) / 255;
    return c <= .04045 ? c / 12.92 : ((c + .055) / 1.055) ** 2.4;
  });
  return .2126 * r + .7152 * g + .0722 * b;
}

function contrast(a, b) {
  const x = luminance(a);
  const y = luminance(b);
  return (Math.max(x, y) + .05) / (Math.min(x, y) + .05);
}

for (const mode of ['light', 'dark']) {
  test(mode + ' status surfaces keep the text readable and close to the surrounding panel', () => {
    const tokens = getAntdThemeTokens(mode);
    for (const status of ['Info', 'Success', 'Warning', 'Error']) {
      const bg = tokens['color' + status + 'Bg'];
      assert.ok(contrast(bg, tokens.colorBgContainer) < 1.3, status);
      assert.ok(contrast(bg, tokens.colorText) > 7, status);
      assert.ok(contrast(bg, tokens['color' + status + 'Text']) >= 4.5, status);
    }
  });
}
