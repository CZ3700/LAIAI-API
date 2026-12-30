import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { WF_NODE_LIST, WORKFLOW_TEMPLATES } from '../workflows/workflowGraph.ts';

const read = file => readFileSync(new URL(file, import.meta.url), 'utf8');
const locales = ['zh', 'zh-TW', 'en', 'es', 'pt', 'ja', 'ko', 'th', 'vi'];
const files = [
  'hooks.tsx', 'Media.tsx', '../components/AssetPickerModal.tsx', '../components/MediaPreviewModal.tsx',
  '../views/WorkflowsListView.tsx', '../views/WorkflowEditorView.tsx', '../views/SkillsView.tsx', '../views/AssetsView.tsx',
  '../workflows/WorkflowCanvas.tsx', '../workflows/WorkflowInspector.tsx', '../workflows/useWorkflowDocument.ts',
];
const dynamic = [
  'all', 'work', 'upload', 'favorites', 'album', 'user', 'official', 'text', 'image', 'video', 'audio',
  'pending', 'error', 'grid', 'normal', 'list', 'recent', 'oldest', 'dirty', 'saving', 'saved',
  'enhance_image', 'remove_bg', 'enhance_video', 'text2video', 'image2video', 'reference', 'temporary',
  ...WF_NODE_LIST.flatMap(meta => [meta.label, meta.description, ...meta.inputs.map(i => i.label), ...meta.outputs.map(o => o.label)]),
  ...WORKFLOW_TEMPLATES.flatMap(t => [t.name, t.description, ...t.nodes.filter(n => n.type === 'prompt').map(n => n.data.text)]),
  ...Array.from(read('../workflows/workflowRuntime.ts').matchAll(/new WorkflowProblem\(\w+, '(\w+)'/g), m => m[1]),
  ...Array.from(read('../workflows/workflowGraph.ts').matchAll(/(?:reason:|return) '(\w+)'/g), m => m[1]).filter(k => k !== 'any'),
];
const dictionary = lang => JSON.parse(read('./locales/' + lang + '.json'));
const base = dictionary('zh');
const parameters = value => value.match(/\{\{\w+\}\}/g)?.sort() || [];

test('all library and workflow actions, ports, errors and template content have translations', () => {
  const keys = files.flatMap(file => Array.from(read(file).matchAll(/'library\.(\w+)'/g), m => m[1]));
  for (const key of new Set([...keys, ...dynamic])) assert(base[key]?.trim(), key);
});

test('all nine locales have matching keys and interpolation parameters', () => {
  for (const lang of locales) {
    const entries = dictionary(lang);
    assert.deepEqual(Object.keys(entries).sort(), Object.keys(base).sort(), lang);
    for (const [key, value] of Object.entries(base)) {
      assert(entries[key].trim(), lang + '.' + key);
      assert.deepEqual(parameters(entries[key]), parameters(value), lang + '.' + key);
    }
  }
});
