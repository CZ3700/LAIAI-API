import test from 'node:test';
import assert from 'node:assert/strict';
import * as graph from './workflowGraph.ts';

const node = (id, type, data = {}) => ({ id, type, x: 0, y: 0, data });
const from = node('from', 'prompt', { text: 'test' });
const to = node('to', 'director');
const nodes = [from, to];
const edge = { id: 'e', source: 'from', sourceHandle: 'Prompt', target: 'to', targetHandle: 'Prompt' };

test('rejects broken imports instead of replacing the canvas with an empty workflow', () => {
  for (const invalid of [
    '{', '{}', 'null', { nodes: [], edges: {} }, { nodes: [from, from], edges: [] },
    { nodes: [node('a', 'constructor')], edges: [] }, { nodes: [{ ...from, x: null }], edges: [] },
    { nodes: [{ ...from, data: null }], edges: [] }, { nodes: [from], edges: [edge] },
    { nodes, edges: [edge, edge] }, { nodes, edges: [{ ...edge, sourceHandle: 'wrong' }] },
    { nodes: [to], edges: [{ ...edge, source: 'to' }] },
    { nodes: [node('a', 'prompt', { text: '本'.repeat(800000) })], edges: [] },
  ]) assert.throws(() => graph.parseCanvasData(invalid));
});

test('built-in templates and saved canvases can be imported losslessly', () => {
  for (const template of graph.WORKFLOW_TEMPLATES) {
    const value = { nodes: template.nodes, edges: template.edges, viewport: { x: 15, y: -30, zoom: .2 } };
    assert.deepEqual(graph.parseCanvasData(JSON.stringify(value)), value);
    assert.equal(graph.topologicalSort(value.nodes, value.edges).length, value.nodes.length);
  }
});

test('validates handles, input capacity and actual media types before linking', () => {
  const audio = node('audio', 'asset', { media_type: 'audio' });
  const img = node('img', 'asset', { media_type: 'image' });
  const enh = node('enh', 'volc_enhance', { mode: 'enhance_video' });
  const preview = node('prev', 'preview');
  const all = [...nodes, audio, img, enh, preview];
  const check = (src, sh, dst, dh, edges = []) => graph.canConnect(all, edges, src, sh, dst, dh).ok;
  assert(!check('from', 'missing', 'to', 'Prompt'));
  assert(!check('from', 'Prompt', 'to', 'missing'));
  assert(!check('audio', 'Image', 'enh', 'Input'));
  assert(!check('img', 'Image', 'enh', 'Input'));
  assert(check('audio', 'Image', 'prev', 'Input'));
  assert(!check('img', 'Image', 'prev', 'Input', [{ ...edge, target: 'prev', targetHandle: 'Input' }]));
  assert(check('from', 'Prompt', 'to', 'Prompt'));
});

test('refreshes signed links without including temporary URLs in workflow exports', () => {
  const asset = node('a', 'asset', { asset_id: 11, url: 'https://old.invalid/media', media_type: 'image' });
  const restored = graph.resolveAssetNodes([asset], [{ id: 11, status: 'done', media_type: 'image', file_url: 'https://new.invalid/media' }]);
  assert.equal(restored[0].data.url, 'https://new.invalid/media');
  assert.equal(asset.data.url, 'https://old.invalid/media');
  const saved = graph.canvasForSave({ nodes: restored, edges: [], viewport: { x: 0, y: 0, zoom: 1 } });
  assert(!JSON.stringify(saved).includes('https://new.invalid'));
  assert.equal(graph.resolveAssetNodes(saved.nodes, [])[0].data.url, '');
});

test('fit uses the actual graph bounds even on a narrow mobile canvas', () => {
  const { nodes } = graph.WORKFLOW_TEMPLATES[1];
  const fit = graph.fitGraph(nodes, 340, 480);
  assert(fit.x + Math.min(...nodes.map(n => n.x)) * fit.zoom >= 0);
  assert(fit.x + Math.max(...nodes.map(n => n.x + graph.WF_NODE_WIDTH)) * fit.zoom <= 340);
});

test('the editor does not export its title and resolves only usable linked media', () => {
  const source = node('a', 'asset', { asset_id: 7, media_type: 'image', url: 'https://old.invalid/media' });
  const doc = { title: 'unexported', nodes: [source], edges: [], viewport: { x: 0, y: 0, zoom: 1 } };
  assert(!Object.hasOwn(JSON.parse(graph.serializeCanvasData(doc)), 'title'));
  for (const status of ['pending', 'error']) {
    const file = { id: 7, status, file_url: 'https://not-ready.invalid/media' };
    assert.equal(graph.resolveAssetNodes([source], [file])[0].data.url, '');
  }
});

test('legacy source repair only uses missing positive asset IDs with a previously saved URL', () => {
  const source = (asset_id, url = 'https://expired.invalid/file') => node(String(asset_id), 'asset', { asset_id, url });
  const sources = [source(7), source(7), source(9), source(null), source(10, ''), source(-1), source('abc')];
  assert.deepEqual(graph.legacyAssetIds(sources, [{ id: 9 }]), [7]);
});

test('touch picker and drag-to-connect enforce identical cycle, slot and duplicate rules', () => {
  const workflow = graph.WORKFLOW_TEMPLATES[1];
  for (const target of workflow.nodes) {
    const suggestions = graph.connectionOptions(workflow.nodes, workflow.edges, target);
    const expected = [];
    for (const input of graph.WF_NODE_METAS[target.type].inputs) {
      for (const source of workflow.nodes) {
        for (const output of graph.WF_NODE_METAS[source.type].outputs) {
          if (graph.canConnect(workflow.nodes, workflow.edges, source.id, output.id, target.id, input.id).ok) {
            expected.push([source.id, output.id, input.id]);
          }
        }
      }
    }
    assert.deepEqual(suggestions.map(({ source, output, input }) => [source.id, output.id, input.id]), expected);
  }
});

test('a saved desktop viewport that would hide all nodes on mobile is fitted without changing visible work', () => {
  const graphNodes = [node('a','asset')];
  const visible = {x:20,y:20,zoom:1};
  const offscreen = {x:700,y:500,zoom:1};
  assert.deepEqual(graph.initialViewport(graphNodes, visible, 350, 540), visible);
  assert.deepEqual(graph.initialViewport(graphNodes, offscreen, 350, 540), graph.fitGraph(graphNodes, 350, 540));
});

test('step view inserts new nodes next to the existing graph without moving saved nodes', () => {
  const point = graph.nextStepPosition([]);
  assert.ok(Number.isFinite(point.x) && Number.isFinite(point.y));
  const graphNodes = [{ ...from, x: 200, y: 84 }, { ...to, x: -40, y: 0 }];
  const next = graph.nextStepPosition(graphNodes);
  assert.ok(next.x > 200 + graph.WF_NODE_WIDTH);
  assert.equal(next.y, 84);
  assert.deepEqual(graph.topologicalSort(graphNodes.reverse(), [edge]), ['from', 'to']);
});
