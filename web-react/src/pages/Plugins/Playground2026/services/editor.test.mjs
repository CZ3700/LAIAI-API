import test from 'node:test';
import assert from 'node:assert/strict';
import { paint, editorModels, appendFrame, exportName } from '../media/editor.ts';

test('mask is inverse alpha and never changes source pixels', () => {
  const calls = [];
  const ctx = new Proxy({}, {
    get: (_, name) => (...args) => calls.push([name, ...args]),
    set: (_, name, value) => { calls.push([name, value]); return true; },
  });
  const canvas = { getContext: () => ctx };
  const frame = { width: 200, height: 200, source: {}, background: 'transparent', marks: [{ points: [[1, 2], [11, 14]], width: 3, color: '#456', shape: 'rect' }] };
  paint(canvas, frame, 'image');
  assert.ok(calls.some(c => c[0] === 'drawImage'));
  assert.ok(!calls.some(c => c[0] === 'strokeRect'));
  calls.length = 0;
  paint(canvas, frame, 'mask');
  assert.ok(!calls.some(c => c[0] === 'drawImage'));
  assert.deepEqual(calls.find(c => c[0] === 'globalCompositeOperation'), ['globalCompositeOperation', 'destination-out']);
  assert.deepEqual(calls.filter(c => c[0] === 'fillRect'), [['fillRect', 0, 0, 200, 200], ['fillRect', 1, 2, 10, 12]]);
});

test('dedicated editor models are not confused with generic image generation', () => {
  const regular = { mid: 'gen', endpoint: '/v1/images/generations', max_reference_images: 1 };
  const edit = { mid: 'edit', endpoint: '/v1/images/edits' };
  const split = { mid: 'split', params: [{ key: 'auto_split_layers' }] };
  const bg = { mid: 'matting', scheme_id: 'image_remove_background' };
  const enhance = { mid: 'enhance', scheme_id: 'image_enhance' };
  const models = [regular, edit, bg, enhance, split];
  assert.deepEqual(editorModels(models, 'upscale'), [enhance]);
  assert.deepEqual(editorModels(models, 'remove_bg'), [bg]);
  assert.deepEqual(editorModels(models, 'split_layers'), [split]);
  assert.equal(editorModels(models, 'fill')[0], edit);
  assert.deepEqual(editorModels([bg, enhance], 'prompt'), []);
  assert.deepEqual(editorModels([regular], 'fill'), [regular]);
});

test('new edits discard redo records and limit canvas history', () => {
  const first = { marks: [] }, second = { marks: [] }, third = { marks: [] };
  let tab = appendFrame({ history: [first, second], index: 0 }, third);
  assert.deepEqual(tab.history, [first, third]);
  assert.equal(tab.index, 1);
  for (let i = 0; i < 30; i++) tab = appendFrame(tab, third);
  assert.equal(tab.history.length, 25);
  assert.equal(tab.index, 24);
});

test('edited downloads and library copies show actual pixel dimensions before truncated titles', () => {
  const frame = { width: 160, height: 240 };
  const name = exportName({ id: 9, title: 'ocean.original.jpg' }, frame);
  assert.equal(name, '160x240-ocean.original.png');
  assert.equal(exportName({ id: 9, title: '' }, frame), '160x240-canvas-9.png');
  assert.notEqual(exportName({ title: name }, frame), name);
  assert.equal(exportName({ title: name }, { width: 200, height: 96 }), '200x96-ocean.original.png');
  const long = exportName({ title: '山与海'.repeat(100) }, frame);
  assert.ok(Buffer.byteLength(long) <= 255);
  assert.match(long, /海|山/);
});
