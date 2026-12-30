import type { PlaygroundModel } from '../../components/scheme/types';
import type { applyImageSpecialRequestPack } from '../../components/scheme/imageSpecialParams';
import type { storeImage } from '../services/studioWorks';
import type { UserNavModuleId } from '../../components/scheme/userNavModules';
import type { pgApi, PGAsset, PGSkill, WFCanvasData, WFNode } from '../services/pg2026Api';
import { buildEnhancePayload, enhanceVariant, buildImagePayload, buildVideoPayload, imageOptions, imageTool, schemeValues } from '../services/mediaPayload.ts';
import { isRelayContentUrl, mediaError, readImageResults, readMediaTask, wasCanceled } from '../services/mediaResults.ts';
import { saveVideoReceipt, videoReceipt, type PendingVideo } from '../services/taskSettlement.ts';
import { usableSkill } from '../library/libraryModel.ts';
import { collectAncestors, portsMatch, topologicalSort } from './workflowGraph.ts';

export type Catalog = { models: PlaygroundModel[]; skills: PGSkill[]; enabled: (id: UserNavModuleId) => boolean };
type Step = { node: WFNode; model?: PlaygroundModel; skill?: PGSkill; inputs: Map<string, string[]> };
export type StepOutput = { modality: 'text' | 'image' | 'video' | 'audio'; text?: string; url?: string; asset?: PGAsset; temporary?: string[] };
export type StepStatus = 'running' | 'done' | 'error';

export class WorkflowProblem extends Error {
  nodeId: string;
  constructor(node: WFNode, code: string) {
    super(code);
    this.nodeId = node.id;
  }
}

type Enabled = Catalog['enabled'];

export function enhanceModes(enabled: Enabled) {
  return [
    ...(enabled('image_edit') ? ['enhance_image', 'remove_bg'] : []),
    ...(enabled('video_enhance') ? ['enhance_video'] : []),
  ];
}

export function canAddNode(type: WFNode['type'], enabled: Enabled) {
  if (type === 'director') return enabled('chat');
  if (type === 'ai_image') return enabled('image');
  if (type === 'ai_video') return enabled('video');
  if (type === 'volc_enhance') return enhanceModes(enabled).length > 0;
  return true;
}

export function templateEnabled(template: Pick<WFCanvasData, 'nodes'>, enabled: Enabled) {
  return template.nodes.every(node => node.type === 'volc_enhance'
    ? enhanceModes(enabled).includes(node.data.mode) : canAddNode(node.type, enabled));
}

export function availableModels(node: WFNode, catalog: Catalog) {
  const { models, enabled } = catalog;
  if (!canAddNode(node.type, enabled)) return [];
  switch (node.type) {
    case 'director':
      return models.filter(m => m.scheme_type === 'chat');
    case 'ai_image':
      return models.filter(m => m.scheme_type === 'image' && imageTool(m) === 'generate'
        && (enabled('image_edit') || !m.endpoint?.endsWith('/edits')));
    case 'ai_video':
      return models.filter(m => m.scheme_type === 'video');
    case 'volc_enhance':
      if (!enhanceModes(enabled).includes(node.data.mode)) return [];
      if (node.data.mode === 'enhance_video') return models.filter(m => m.scheme_type === 'video_enhance');
      return models.filter(m => m.scheme_type === 'image'
        && imageTool(m) === (node.data.mode === 'remove_bg' ? 'remove_bg' : 'enhance'));
    default:
      return [];
  }
}

export function modelFor(node: WFNode, catalog: Catalog) {
  const models = availableModels(node, catalog);
  if (node.data.model_mid) return models.find(m => m.mid === node.data.model_mid);
  const defaults = node.type === 'ai_image' ? models.filter(m => !m.endpoint?.endsWith('/edits')) : models;
  return defaults.find(m => m.is_default) || defaults[0] || models[0];
}

export function nodeValues(node: WFNode, model: PlaygroundModel) {
  const data = { ...node.data };
  if (node.type === 'volc_enhance' && data.mode === 'enhance_video') {
    data.frame_interpolation ??= data.frame_interp;
    if (data.resolution) data.resolution = String(data.resolution).toLowerCase();
  }
  const values = schemeValues(model, data);
  if (model.image_special_params?.enabled) {
    Object.assign(values, imageOptions(model, data));
    const config = model.image_special_params;
    const keys = [config.aspect_ratio?.key || 'ratio', config.resolution?.key || 'resolution',
      config.image_size?.key || 'size', 'customWidth', 'customHeight'];
    for (const key of keys) if (Object.hasOwn(data, key)) values[key] = data[key];
  }
  return values;
}

// Resolve every dependency before issuing the first chargeable request.
// An explicitly chosen model/skill that disappears must never be substituted.
export function prepareWorkflow(graph: Pick<WFCanvasData, 'nodes' | 'edges'>, catalog: Catalog, target?: string): Step[] {
  const { nodes, edges } = graph;
  const byId = new Map(nodes.map(node => [node.id, node]));
  const order = topologicalSort(nodes, edges, target ? collectAncestors(target, edges) : undefined);
  return order.map(id => {
    const node = byId.get(id)!;
    const { data, type } = node;
    const inputs = new Map<string, string[]>();
    for (const edge of edges.filter(e => e.target === id)) {
      const src = byId.get(edge.source);
      if (!src || !portsMatch(src, edge.sourceHandle, node, edge.targetHandle)) throw new WorkflowProblem(node, 'mismatch');
      const refs = inputs.get(edge.targetHandle) || [];
      refs.push(edge.source);
      inputs.set(edge.targetHandle, refs);
      if (src.type === 'asset' && isRelayContentUrl(src.data.url) && type !== 'preview') {
        throw new WorkflowProblem(src, 'privateInput');
      }
    }
    if (type === 'prompt' && !String(data.text || '').trim()) throw new WorkflowProblem(node, 'needPrompt');
    if (type === 'asset' && (!data.asset_id || !data.url)) throw new WorkflowProblem(node, 'needAsset');
    if (['preview', 'volc_enhance'].includes(type) && !inputs.has('Input')) throw new WorkflowProblem(node, 'needInput');
    const model = modelFor(node, catalog);
    if (!['prompt', 'asset', 'preview'].includes(type) && !model?.model_id) throw new WorkflowProblem(node, 'noModel');
    const skill = type === 'director' && data.skill_id && catalog.enabled('skills')
      ? catalog.skills.find(s => s.id === data.skill_id && usableSkill(s)) : undefined;
    if (type === 'director' && data.skill_id && !skill) throw new WorkflowProblem(node, 'noSkill');
    const text = inputs.has('Prompt') || String(data.prompt || '').trim();
    if (['director', 'ai_image'].includes(type) && !text) throw new WorkflowProblem(node, 'needPrompt');
    if (type === 'ai_video') {
      if (data.mode === 'text2video') {
        if (!text) throw new WorkflowProblem(node, 'needPrompt');
        if (inputs.has('Start Frame')) throw new WorkflowProblem(node, 'mismatch');
      } else if (!inputs.has('Start Frame')) throw new WorkflowProblem(node, 'needInput');
    }
    const references = (inputs.get('Reference Image') || inputs.get('Start Frame'))?.length || 0;
    if (!references && type === 'ai_image' && model?.endpoint?.endsWith('/edits')) {
      throw new WorkflowProblem(node, 'needInput');
    }
    const port = model?.inputs?.find(p => p.key === 'reference_images');
    const max = port?.enabled === false ? 0 : port?.max ?? model?.max_reference_images ?? (type === 'ai_image' ? 1 : undefined);
    if (references && max != null && references > max) throw new WorkflowProblem(node, 'tooMany');
    return { node, model, skill, inputs };
  });
}

type WorkflowApi = Pick<typeof pgApi, 'createAssetRecord' | 'patchAssetRecord' | 'attachWorkflowAssets' | 'persistAsset' |
  'generateImages' | 'editImages' | 'enhanceImage' | 'removeImageBackground' | 'createVideoTask' | 'createVideoEnhanceTask' | 'getTaskStatus' | 'streamChat'>;

interface RunOptions {
  api: WorkflowApi;
  controller: AbortController;
  session?: AbortSignal;
  packImage?: typeof applyImageSpecialRequestPack;
  storeInline?: typeof storeImage;
  workflowId: number;
  storageConfigured: boolean;
  onAsset: (asset: PGAsset) => void;
  onPending: (asset: PendingVideo) => void;
  onState: (id: string, state: StepStatus, output?: StepOutput) => void;
  onWarning?: (code: string) => void;
  wait?: (signal: AbortSignal) => Promise<void>;
}

function waitForPoll(signal: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    signal.throwIfAborted();
    const stop = () => { clearTimeout(timer); reject(signal.reason); };
    const timer = setTimeout(() => { signal.removeEventListener('abort', stop); resolve(); }, 4000);
    signal.addEventListener('abort', stop, { once: true });
  });
}

type NewAsset = Parameters<typeof pgApi.createAssetRecord>[0];

async function link(record: PGAsset, node: WFNode, options: RunOptions) {
  if (!record?.id) throw new WorkflowProblem(node, 'notLinked');
  options.session?.throwIfAborted();
  const response = await options.api.attachWorkflowAssets(options.workflowId, [record.id], options.session);
  if (response.attached !== 1) throw new WorkflowProblem(node, 'notLinked');
  options.onAsset(record);
}

async function storeOutput(asset: PGAsset, url: string, options: RunOptions): Promise<PGAsset> {
  const { api, storageConfigured, controller: { signal } } = options;
  signal.throwIfAborted();
  if (storageConfigured && (/^https?:\/\//i.test(url) || isRelayContentUrl(url))) {
    try {
      const saved = await api.persistAsset({ asset_id: asset.id, source_url: url, media_type: asset.media_type }, signal);
      if (saved.persisted && saved.file_url) {
        return { ...asset, status: 'done', file_url: saved.file_url, file_size: saved.file_size || 0, object_key: saved.object_key || '' };
      }
    } catch (error) {
      if (wasCanceled(error)) throw error;
    }
    options.onWarning?.('temporary');
  }
  signal.throwIfAborted();
  if (asset.status === 'pending') return api.patchAssetRecord(asset.id, { status: 'done', file_url: url }, signal);
  return asset;
}

async function runVideo(submit: () => Promise<unknown>, record: NewAsset, node: WFNode, options: RunOptions) {
  const { api, controller: { signal }, session, wait = waitForPoll } = options;
  // Reserve the user's record and check workflow ownership before billing.
  // Once submitted, keep the response alive long enough to record the task id.
  session?.throwIfAborted();
  let asset = await api.createAssetRecord({ ...record, status: 'pending' }, session);
  let pending: PendingVideo | undefined;
  let linked = false;
  try {
    await link(asset, node, options);
    linked = true;
    signal.throwIfAborted();
    let task = readMediaTask(await submit());
    if (task.status !== 'error') {
      if (task.status === 'pending' && !task.id) throw new WorkflowProblem(node, 'noResult');
      pending = videoReceipt(asset, task);
      // Keep the task id even when the result is already complete. Workflows
      // handle storage below so they can warn when only a temporary URL exists.
      asset = await saveVideoReceipt(api, pending, false, session);
      pending = task.status === 'pending' ? asset : undefined;
      // A local stop hands off this id. Do not send the provider a second
      // generation request if a later status read fails.
      for (let attempt = 0; task.status === 'pending'; attempt++) {
        if (attempt >= 90) throw new WorkflowProblem(node, 'stillPending');
        signal.throwIfAborted();
        await wait(signal);
        signal.throwIfAborted();
        task = readMediaTask(await api.getTaskStatus(asset.upstream_task_id, signal), asset.upstream_task_id);
      }
    }
    if (task.status === 'error') {
      pending = undefined;
      throw task.error ? new Error(task.error) : new WorkflowProblem(node, 'noResult');
    }
    let output = asset;
    if (!signal.aborted) output = await storeOutput(asset, task.url, options);
    else if (asset.status === 'pending') {
      output = await api.patchAssetRecord(asset.id, { status: 'done', file_url: task.url }, session);
    }
    pending = undefined;
    options.onAsset(output);
    return output;
  } catch (error) {
    if (session?.aborted) throw error;
    if (pending) {
      options.onPending(pending);
      if (pending.pendingLink) throw new WorkflowProblem(node, 'stillPending');
    } else if (asset.status !== 'done') {
      const error_message = error instanceof WorkflowProblem ? '' : mediaError(error, '');
      const failed = await api.patchAssetRecord(asset.id, { status: 'error', error_message }, session);
      if (linked) options.onAsset(failed);
    }
    throw error;
  }
}

async function runStep(step: Step, outputs: Map<string, StepOutput>, options: RunOptions): Promise<StepOutput> {
  const { node, inputs, model, skill } = step;
  const { type, data } = node;
  const { api, controller: { signal } } = options;
  const incoming = (port: string) => (inputs.get(port) || []).map(id => outputs.get(id)!);

  if (type === 'asset') return { modality: data.media_type, url: data.url };
  if (type === 'prompt') return { modality: 'text', text: String(data.text) };
  if (type === 'preview') return incoming('Input')[0];
  if (!model) throw new WorkflowProblem(node, 'noModel');

  const prompt = (incoming('Prompt').map(item => item.text).join('\n') || String(data.prompt || '')).trim();
  const params = nodeValues(node, model);
  if (type === 'director') {
    const system = skill?.body_md || String(data.system_prompt || '');
    const messages = [
      ...(system ? [{role: 'system', content: system}] : []),
      { role: 'user', content: prompt },
    ];
    let text = '';
    await api.streamChat({ ...params, model: model.model_id, messages }, signal, delta => { text += delta.content || ''; });
    if (!text.trim()) throw new WorkflowProblem(node, 'noResult');
    return { modality: 'text', text: text.trim() };
  }

  const references = (port: string) => incoming(port).map(item => {
    if (!item.url || isRelayContentUrl(item.url)) throw new WorkflowProblem(node, 'privateInput');
    return item.url;
  });
  const video = type === 'ai_video' || (type === 'volc_enhance' && data.mode === 'enhance_video');
  const record: NewAsset = {
    source_type: 'work', media_type: video ? 'video' : 'image', model_mid: model.mid, model_name: model.name,
    prompt, aspect_ratio: params.ratio, resolution: params.resolution, duration_seconds: Number(params.duration) || 0,
    file_name: model.model_id + (video ? '-wf.mp4' : '-wf.' + (['webp', 'jpeg', 'jpg'].includes(params.output_format) ? params.output_format : 'png')),
    param_values: { ...params, mode: video && type === 'volc_enhance' ? 'video_enhance' : data.mode },
  };
  if (video) {
    const enhance = type === 'volc_enhance';
    const payload = enhance
      ? buildEnhancePayload(model, { ...params, video_url: references('Input')[0] })
      : buildVideoPayload(model, { ...params, prompt, mode: data.mode, images: references('Start Frame') });
    const submit = () => enhance
      ? api.createVideoEnhanceTask(payload, enhanceVariant(model), options.session)
      : api.createVideoTask(payload, options.session);
    const asset = await runVideo(submit, record, node, options);
    return { modality: 'video', url: asset.file_url, asset };
  }
  let response;
  if (type === 'volc_enhance') {
    const payload = { ...params, model: model.model_id, image: references('Input')[0] };
    response = data.mode === 'remove_bg'
      ? await api.removeImageBackground(payload, signal) : await api.enhanceImage(payload, signal);
  } else {
    const payload = buildImagePayload(model, { ...params, prompt, image: references('Reference Image') });
    options.packImage?.(payload, model.image_special_params, params);
    response = model.endpoint?.endsWith('/edits')
      ? await api.editImages(payload, signal) : await api.generateImages(payload, signal);
  }
  const results = readImageResults(response, params.output_format);
  if (!results.length) throw new WorkflowProblem(node, 'noResult');
  const temporary: string[] = [];
  let first: StepOutput | undefined;
  for (const url of results) {
    signal.throwIfAborted();
    if (url.startsWith('data:')) {
      // Inline images can exceed the metadata API body limit. Upload binary
      // through the ordinary quota path, keeping a download on storage failure.
      let asset: PGAsset | null = null;
      if (options.storageConfigured && options.storeInline) {
        try {
          asset = await options.storeInline(url, record, true, signal);
        } catch (error) {
          if (wasCanceled(error)) throw error;
        }
      }
      if (asset) await link(asset, node, options);
      else {
        options.onWarning?.('temporary');
        temporary.push(url);
      }
      first ??= { modality: 'image', url: asset?.file_url || url, asset: asset ?? undefined };
      continue;
    }
    const asset = await api.createAssetRecord({ ...record, status: 'done', file_url: url }, signal);
    // Link immediately so stopping a slow storage copy doesn't lose the result.
    await link(asset, node, options);
    const saved = await storeOutput(asset, url, options);
    if (saved !== asset) options.onAsset(saved);
    first ??= { modality: 'image', url: saved.file_url, asset: saved };
  }
  if (!first) throw new WorkflowProblem(node, 'noResult');
  return temporary.length ? { ...first, temporary } : first;
}

export async function executeWorkflow(steps: Step[], options: RunOptions) {
  const outputs = new Map<string, StepOutput>();
  const { signal } = options.controller;
  for (const step of steps) {
    signal.throwIfAborted();
    const id = step.node.id;
    options.onState(id, 'running');
    try {
      const output = await runStep(step, outputs, options);
      signal.throwIfAborted();
      outputs.set(id, output);
      options.onState(id, 'done', output);
    } catch (error) {
      if (!signal.aborted) options.onState(id, 'error');
      throw error;
    }
  }
}
