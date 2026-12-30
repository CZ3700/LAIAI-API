import { durationStops, isDurationParam, snapDuration } from '../../components/scheme/duration.ts';
import type { PlaygroundModel, SchemeParam } from '../../components/scheme/types';

type Values = Record<string, any>;
export type AudioMode = 'tts' | 'generate' | 'transcribe';

export function audioMode(model: PlaygroundModel): AudioMode {
  if (model.endpoint?.endsWith('/transcriptions') || model.scheme_id === 'audio_transcription') return 'transcribe';
  if (model.endpoint?.endsWith('/generations')) return 'generate';
  return 'tts';
}

export function imageTool(model: PlaygroundModel) {
  if (model.endpoint?.endsWith('/enhance-image') || model.scheme_id === 'image_enhance') return 'enhance';
  if (model.endpoint?.endsWith('/remove-image-background') || model.scheme_id === 'image_remove_background') return 'remove_bg';
  return 'generate';
}

export function modelTool(model: PlaygroundModel) {
  const type = model.scheme_type;
  if (type === 'image' && (imageTool(model) !== 'generate' || model.endpoint?.endsWith('/edits'))) return 'image_edit';
  if (type === 'image' || type === 'video' || type === 'video_enhance' || type === 'audio' || type === 'chat') return type;
}

function paramValue(p: SchemeParam, raw: unknown) {
  if (raw === null && p.required === false) return undefined;
  const value = raw ?? p.default;
  if (isDurationParam(p)) {
    const stops = durationStops(p);
    if (stops.length) return snapDuration(Number(value), stops);
  }
  if (p.options?.length) {
    return p.options.find(v => String(v) === String(value))
      ?? p.options.find(v => String(v) === String(p.default)) ?? p.options[0];
  }
  if (p.type === 'switch') return value === true || value === 'true' || value === 1;
  if (p.type === 'slider' || p.type === 'number') {
    const n = Number(value);
    if (!Number.isFinite(n)) return p.default;
    return Math.max(p.min ?? -Infinity, Math.min(p.max ?? Infinity, n));
  }
  return value;
}

// The server has already applied overrides. Do not forward stale controls or
// other models' options from presets and workflow nodes.
export function schemeValues(model: PlaygroundModel, values: Values = {}): Values {
  const result: Values = {};
  for (const p of model.params || []) {
    if (!p.key || ['model', 'prompt', 'input', 'image', 'images', 'videos', 'audios'].includes(p.key)) continue;
    const value = paramValue(p, values[p.key]);
    if (value != null && value !== '') result[p.key] = value;
  }
  return result;
}

export function imageOptions(model: PlaygroundModel, values: Values) {
  const config = model.image_special_params;
  const ratios = config?.aspect_ratio;
  const resolutions = config?.resolution;
  const r = values[ratios?.key || 'ratio'];
  const tier = values[resolutions?.key || 'resolution'];
  const ratio = ratios?.options?.includes(r) ? r : ratios?.default || ratios?.options?.[0];
  const resolution = resolutions?.options?.includes(tier)
    ? tier : resolutions?.default || resolutions?.options?.[0];
  return { ratio, resolution };
}

export function buildImagePayload(model: PlaygroundModel, values: Values): Values {
  const output = { ...schemeValues(model, values), model: model.model_id, prompt: values.prompt } as Values;
  const config = model.image_special_params;
  if (config?.enabled && !(config.required === false && values[config.image_size?.key || 'size'] === null)) {
    const { aspect_ratio: ar, resolution: res, image_size: size } = config;
    const { ratio, resolution } = imageOptions(model, values);
    const pixels = values[size?.key || 'size'];
    const explicitSize = size?.custom?.enabled && /^\d+x\d+$/i.test(pixels);
    if (ar?.enabled && ar.in_request !== false && ratio && ratio !== 'smart' && ratio !== 'auto' && !explicitSize) output[ar.key || 'ratio'] = ratio;
    if (res?.enabled && res.in_request !== false && resolution && !explicitSize) output[res.key || 'resolution'] = resolution;
    if (size?.enabled && size.in_request !== false) {
      const map = size.size_map || {};
      const row = map[resolution || Object.keys(map)[0]];
      const smart = !ratio || ratio === 'smart' || ratio === 'auto';
      const mapped = smart ? config.smart_size || resolution : row?.[ratio];
      const selected = explicitSize ? pixels : mapped;
      if (selected) output[size.key || 'size'] = selected;
    }
  }
  const urls = values.image || values.reference_urls;
  if (Array.isArray(urls) && urls.length) output.image = urls.length === 1 ? urls[0] : urls;
  if (typeof urls === 'string' && urls) output.image = urls;
  return output;
}

// Derive the visible controls and the submitted values together. Keep the
// original draft intact so switching back to text restores the user's ratio.
export function videoSettings(model: PlaygroundModel, mode: string, draft: Values) {
  if (!mode || mode === 'text2video') return { model, values: draft };
  const seedance = /^seedance2/i.test(model.scheme_id || '')
    || (!model.scheme_id && /seedance|artsdance/i.test(model.model_id));
  const frameBound = seedance && ['image2video', 'first_last_frame', 'edit', 'extend'].includes(mode);
  const values = { ...draft };
  delete values.web_search;
  if (seedance && mode === 'edit') delete values.duration;
  const params = (model.params || [])
    .filter(p => p.key !== 'web_search' && !(seedance && mode === 'edit' && p.key === 'duration'))
    .map(p => {
      if (frameBound && (p.key === 'ratio' || p.key === 'aspect_ratio')) {
        values[p.key] = 'adaptive';
        return { ...p, options: ['adaptive'], default: 'adaptive', required: true };
      }
      if (seedance && mode === 'extend' && p.key === 'duration') {
        return { ...p, label: '成片时长', hint: '这是生成结果的总秒数，不是在原片上再加的秒数。要比原视频更长，才会看出延长。' };
      }
      if (seedance && (mode === 'edit' || mode === 'extend') && p.key === 'generate_audio') {
        return { ...p, default: true, hint: '编辑或延长时会打开，以保留原视频声音' };
      }
      return p;
    });
  return { model: { ...model, params }, values };
}

export function buildVideoPayload(model: PlaygroundModel, values: Values): Values {
  const settings = videoSettings(model, values.mode, values);
  const result: Values = { ...schemeValues(settings.model, settings.values), model: model.model_id };
  if (values.prompt) result.prompt = values.prompt;
  const { images = [], videos = [], audios = [], mode } = values;
  if (mode === 'text2video') return result;
  if (mode === 'first_last_frame') {
    const first = values.first_frame_image || images[0];
    const last = values.last_frame_image || images[1];
    if (first) result.first_frame_image = first;
    if (last) result.last_frame_image = last;
    return result;
  }
  if (images.length) result.images = images;
  if (videos.length) result.videos = videos;
  if (audios.length) result.audios = audios;
  if (['reference', 'edit', 'extend'].includes(mode)) result.omni_reference_task_type = mode;
  return result;
}

export function enhanceVariant(model: PlaygroundModel) {
  if (model.model_id === 'vve-ft' || model.endpoint?.endsWith('/enhance-video-fast')) return 'fast';
  if (model.model_id === 'vve-gt' || model.endpoint?.endsWith('/enhance-video-generative')) return 'generative';
  return 'default';
}

export function buildEnhancePayload(model: PlaygroundModel, values: Values) {
  const variant = enhanceVariant(model);
  const defaultMode = model.model_id === 'vve-pf' ? 'professional' : 'standard';
  const mode = variant === 'default' ? defaultMode : variant;
  return {
    model: model.model_id, video_url: values.video_url, mode, scene: 'aigc',
    resolution: String(values.resolution || '1080p').toLowerCase(),
    ...(values.frame_interpolation ? { fps: 60 } : {}),
  };
}

// An explicit action on the home composer is scoped to that model and mode.
// Discard obsolete requests instead of replaying them after a later selection.
export function handoffAction(
  incoming: { autoSubmit?: boolean; modelMid?: string; homeMode?: string },
  selection: { model?: { mid: string }; mode: string; ready: boolean; failed?: boolean; overridden?: boolean },
) {
  if (!incoming.autoSubmit || selection.failed || selection.overridden || !selection.model) return 'skip';
  if (incoming.modelMid && incoming.modelMid !== selection.model.mid) return 'skip';
  const requested = incoming.homeMode === 'edit_image' ? 'image' : incoming.homeMode;
  if (requested && requested !== selection.mode) return 'skip';
  return selection.ready ? 'submit' : 'wait';
}
