import { test } from 'node:test';
import assert from 'node:assert/strict';
import { prepareWorkflow, executeWorkflow } from './workflowRuntime.ts';
import { WORKFLOW_TEMPLATES } from './workflowGraph.ts';

const model = (type, id) => ({ scheme_type: type, scheme_id: id, mid: id, model_id: id, name: id, params: [] });
const catalog = {
  skills: [], enabled: () => true, models: [
    model('image', 'image_enhance'), model('chat', 'llm'), model('image', 'image'),
    model('video', 'video'), model('video_enhance', 'vve-ft'),
  ],
};
const template = i => structuredClone(WORKFLOW_TEMPLATES[i]);
const harness = (overrides = {}) => {
  const writes = [], attachments = [], output = new Map(), pending = [];
  return {
    api: {
      createAssetRecord: async payload => {
        writes.push(payload);
        return { ...payload, id: writes.length };
      },
      patchAssetRecord: async (id, patch) => ({...writes[id-1], id, ...patch}),
      attachWorkflowAssets: async (id, ids) => { attachments.push(...ids); return {attached:ids.length}; },
      ...overrides,
    },
    controller: new AbortController(), workflowId: 7, storageConfigured:false, writes, attachments, output, pending,
    onAsset: () => {}, onPending: value => pending.push(value), wait: async () => {},
    onState: (id, state, data) => { if (state === 'done') output.set(id, data); },
  };
};

test('preflights the full billable graph and never substitutes unavailable models or skills', () => {
  const workflow = template(1);
  workflow.nodes[3].data.model_mid = 'retired';
  assert.throws(() => prepareWorkflow(workflow, catalog), /noModel/);
  assert.equal(prepareWorkflow(workflow, catalog, 'n_prompt_1').length, 1);
  workflow.nodes[3].data.model_mid = '';
  workflow.nodes[1].data.skill_id = 'disabled';
  assert.throws(() => prepareWorkflow(workflow, catalog), /noSkill/);
  assert.throws(() => prepareWorkflow(template(0), {...catalog, enabled: () => false}), /noModel/);
});

test('all generated images are linked and the first image reaches downstream preview', async () => {
  const h = harness({generateImages: async body => {
    assert.equal(body.model, 'image');
    return { data: [{url:'https://a.invalid/1'}, {url:'https://a.invalid/2'}] };
  }});
  await executeWorkflow(prepareWorkflow(template(0), catalog), h);
  assert.deepEqual(h.attachments, [1,2]);
  assert.equal(h.output.get('n_preview_1').url, 'https://a.invalid/1');
});

test('empty director stream cannot trigger a billable generation', async () => {
  const h = harness({streamChat: async () => {}});
  await assert.rejects(executeWorkflow(prepareWorkflow(template(1), catalog), h), /noResult/);
  assert.equal(h.writes.length, 0);
});

function enhancement() {
  const workflow = template(2);
  workflow.nodes[0].data = { media_type:'video', asset_id:10, url:'https://a.invalid/input' };
  workflow.nodes[1].data.mode = 'enhance_video';
  return prepareWorkflow(workflow, catalog);
}

test('video enhancement waits for actual result and never returns source as output', async () => {
  const h = harness({
    createVideoEnhanceTask: async (body, variant) => {
      assert.equal(variant, 'fast');
      assert.equal(body.model, 'vve-ft');
      return { task_id:'abc' };
    },
    getTaskStatus: async () => ({status:'done', video_url:'https://a.invalid/result'}),
  });
  await executeWorkflow(enhancement(), h);
  assert.equal(h.writes[0].status, 'pending');
  assert.equal(h.output.get('n_prev_1').url, 'https://a.invalid/result');
  assert.equal(h.pending.length, 0);
});

test('immediate workflow video results retain their task id and secondary outputs after a reload', async () => {
  const writes = [];
  const h = harness({
    createVideoEnhanceTask: async () => ({
      id: 'v2', status: 'done', artifacts: [
        { ordinal: 1, kind: 'video', url: '/v1/tasks/v2/artifacts/1/content' },
        { ordinal: 2, kind: 'last_frame', url: '/v1/tasks/v2/artifacts/2/content' },
      ],
    }),
    patchAssetRecord: async (id, patch) => {
      writes.push(patch);
      return { ...h.writes[0], id, ...patch };
    },
  });
  await executeWorkflow(enhancement(), h);
  assert.deepEqual(writes, [{ upstream_task_id: 'v2', status: 'done', file_url: '/v1/tasks/v2/artifacts/1/content' }]);
  assert.equal(h.pending.length, 0);
});

test('a workflow links an accepted video again after a failed write without repeating the model call', async () => {
  const { saveVideoReceipt } = await import('../services/taskSettlement.ts');
  let submissions = 0;
  let attempts = 0;
  const h = harness({
    createVideoEnhanceTask: async () => { submissions++; return { task_id: 'v3' }; },
    patchAssetRecord: async (id, patch) => {
      if (!attempts++) throw new Error('offline');
      return { ...h.writes[0], id, ...patch };
    },
  });
  await assert.rejects(executeWorkflow(enhancement(), h));
  assert.equal(h.pending.length, 1);
  const linked = await saveVideoReceipt(h.api, h.pending[0], false);
  assert.equal(linked.upstream_task_id, 'v3');
  assert.equal(linked.status, 'pending');
  assert.equal(attempts, 2);
  assert.equal(submissions, 1);
});

test('stopping skips later nodes and hands off the pending record for recovery', async () => {
  const h = harness({createVideoEnhanceTask: async () => ({ task_id:'abc' })});
  h.wait = async () => h.controller.abort();
  await assert.rejects(executeWorkflow(enhancement(), h), { name:'AbortError' });
  assert.equal(h.pending[0].upstream_task_id, 'abc');
  assert(!h.output.has('n_prev_1'));
});

test('attachment failures are visible and do not turn into successful previews', async () => {
  const h = harness({
    generateImages: async () => ({ data:[{url:'https://a.invalid/1'}] }),
    attachWorkflowAssets: async () => ({attached:0}),
  });
  await assert.rejects(executeWorkflow(prepareWorkflow(template(0), catalog), h), /notLinked/);
});

test('private relay results are previewable but cannot silently become a provider input', () => {
  const workflow = template(2);
  workflow.nodes[0].data = { media_type: 'image', asset_id: 3, url: '/v1/tasks/a/artifacts/1/content' };
  assert.throws(() => prepareWorkflow(workflow, catalog), /privateInput/);
  workflow.nodes.splice(1, 1);
  workflow.edges = [{ ...workflow.edges[0], target: workflow.nodes[1].id }];
  assert.equal(prepareWorkflow(workflow, catalog).length, 2);
});

test('disabled storage identifies temporary links without attempting a copy', async () => {
  const h = harness({
    generateImages: async () => ({ data: [{ url: 'https://tmp.invalid/media' }] }),
    persistAsset: assert.fail,
  });
  const warnings = [];
  h.onWarning = code => warnings.push(code);
  await executeWorkflow(prepareWorkflow(template(0), catalog), h);
  assert.deepEqual(warnings, ['temporary']);
  assert.equal(h.output.get('n_preview_1').url, 'https://tmp.invalid/media');
});

test('temporary storage failures keep the upstream result and surface a warning', async () => {
  const h = harness({
    generateImages: async () => ({ data: [{ url: 'https://tmp.invalid/media' }] }),
    persistAsset: async () => ({ persisted: false }),
  });
  h.storageConfigured = true;
  const messages = [];
  h.onWarning = code => messages.push(code);
  await executeWorkflow(prepareWorkflow(template(0), catalog), h);
  assert.deepEqual(messages, ['temporary']);
  assert.equal(h.output.get('n_preview_1').url, 'https://tmp.invalid/media');
  assert.deepEqual(h.attachments, [1]);
});

test('stopping during persistence does not orphan a generated image', async () => {
  const h = harness({
    generateImages: async () => ({ data: [{ url: 'https://tmp.invalid/media' }] }),
    persistAsset: async () => { h.controller.abort(); h.controller.signal.throwIfAborted(); },
  });
  h.storageConfigured = true;
  await assert.rejects(executeWorkflow(prepareWorkflow(template(0), catalog), h), {name:'AbortError'});
  assert.deepEqual(h.attachments, [1]);
});

test('submitted video tasks stay recoverable after local timeout', async () => {
  const h = harness({
    createVideoEnhanceTask: async () => ({ task_id: 'run' }),
    getTaskStatus: async () => ({ status: 'processing' }),
  });
  await assert.rejects(executeWorkflow(enhancement(), h), /stillPending/);
  assert.equal(h.pending[0].upstream_task_id, 'run');
  assert.equal(h.output.has('n_prev_1'), false);
});

test('templates and node palette honor disabled modules even when their models are present', async () => {
  const runtime = await import('./workflowRuntime.ts');
  const enabled = id => !['chat', 'image_edit'].includes(id);
  assert(runtime.canAddNode('ai_image', enabled));
  assert(!runtime.canAddNode('director', enabled));
  assert(runtime.canAddNode('volc_enhance', enabled));
  assert(!runtime.canAddNode('volc_enhance', () => false));
  assert.deepEqual(runtime.enhanceModes(enabled), ['enhance_video']);
  assert.equal(runtime.templateEnabled(template(0), enabled), true);
  assert.equal(runtime.templateEnabled(template(1), enabled), false);
  assert.equal(runtime.templateEnabled(template(2), enabled), false);
});

test('a director, image, and video chain passes the real intermediate outputs downstream', async () => {
  const workflow = template(1);
  const h = harness({
    streamChat: async (body, signal, emit) => {
      assert.equal(body.model, 'llm');
      emit({content: 'moon'});
      emit({content: 'light'});
    },
    generateImages: async body => {
      assert.equal(body.prompt, 'moonlight');
      return { data: [{ url: 'https://tmp.invalid/frame' }] };
    },
    createVideoTask: async body => {
      assert.equal(body.prompt, 'moonlight');
      assert.deepEqual(body.images, ['https://tmp.invalid/frame']);
      return { id: 'vid', status: 'queued' };
    },
    getTaskStatus: async task => {
      assert.equal(task, 'vid');
      return { status: 'succeeded', video_url: 'https://tmp.invalid/finished' };
    },
  });
  await executeWorkflow(prepareWorkflow(workflow, catalog), h);
  assert.deepEqual(h.attachments, [1, 2]);
  assert.equal(h.output.get('n_prev_1').url, 'https://tmp.invalid/finished');
});

test('the video provider is not called until the asset belongs to this workflow', async () => {
  let submitted = false;
  const h = harness({
    attachWorkflowAssets: async () => ({attached:0}),
    createVideoEnhanceTask: async () => { submitted = true; return { task_id:'vid' }; },
  });
  await assert.rejects(executeWorkflow(enhancement(), h), /notLinked/);
  assert.equal(submitted, false);
});

test('asset storage can directly persist protected relay video content', async () => {
  const h = harness({
    createVideoEnhanceTask: async () => ({ status:'done', video_url:'/v1/videos/abc/content' }),
    persistAsset: async input => {
      assert.equal(input.source_url, '/v1/videos/abc/content');
      return { persisted:true, file_url:'https://assets.invalid/stored' };
    },
  });
  h.storageConfigured = true;
  await executeWorkflow(enhancement(), h);
  assert.equal(h.output.get('n_prev_1').url, 'https://assets.invalid/stored');
});

test('editing-only image models cannot run without a source and use the edit endpoint', async () => {
  const wf = template(0);
  wf.nodes[1].data.model_mid = 'image_edit';
  const models = [...catalog.models, { ...model('image', 'image_edit'), endpoint:'/v1/images/edits' }];
  assert.throws(() => prepareWorkflow(wf, {...catalog,models}), /needInput/);
  wf.nodes.push({ id:'src', type:'asset', x:0, y:0, data: { asset_id:25, media_type:'image', url:'https://assets.invalid/input' } });
  wf.edges.push({ id:'srcEdge', source:'src', sourceHandle:'Image', target:'n_image_1', targetHandle:'Reference Image' });
  assert.throws(() => prepareWorkflow(wf, {...catalog,models,enabled:id=>id!=='image_edit'}), /noModel/);
  const h = harness({
    editImages: async body => {
      assert.equal(body.image, 'https://assets.invalid/input');
      return {data:[{url:'https://assets.invalid/edited'}]};
    },
  });
  await executeWorkflow(prepareWorkflow(wf, {...catalog,models}), h);
  assert.equal(h.output.get('n_preview_1').url, 'https://assets.invalid/edited');
});

test('large inline images stay previewable without POSTing base64 to asset metadata', async () => {
  const h = harness({
    generateImages: async () => ({data:[{b64_json:'YQ=='},{b64_json:'Yg=='}]}),
  });
  const warning = new Set();
  h.onWarning = code => warning.add(code);
  await executeWorkflow(prepareWorkflow(template(0), catalog), h);
  assert.equal(h.writes.length, 0);
  assert.deepEqual(h.output.get('n_preview_1').temporary, ['data:image/png;base64,YQ==','data:image/png;base64,Yg==']);
  assert(warning.has('temporary'));
});

test('models that prohibit image inputs cannot be billed in image-to-video mode', () => {
  const wf = template(1);
  const models = catalog.models.map(m => m.scheme_type === 'video' ? {...m,max_reference_images:0} : m);
  assert.throws(() => prepareWorkflow(wf, {...catalog,models}), /tooMany/);
});
