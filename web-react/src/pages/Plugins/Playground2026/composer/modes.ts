import type { PlaygroundModel } from '../../components/scheme/types';
import type { UserNavModule } from '../../components/scheme/userNavModules';
import type { HandoffPayload } from '../context/Playground2026Context';
import type { PGAsset } from '../services/pg2026Api';
import { seedAudioMode } from '../services/audioGeneration.ts';
import { audioMode, imageTool } from '../services/mediaPayload.ts';
import { isRelayContentUrl } from '../services/mediaResults.ts';

const groups = {
  image: ['image', 'edit_image'],
  video: ['video', 'video_extend', 'edit_video'],
  audio: ['tts', 'audio_gen'],
} as const;
export type Tool = keyof typeof groups;
export type HomeModality = (typeof groups)[Tool][number];

export function filterModelsForHomeMode(models: PlaygroundModel[], mode: HomeModality) {
  return models.filter(m => {
    if (mode === 'image' || mode === 'edit_image') {
      if (m.scheme_type !== 'image' || imageTool(m) !== 'generate') return false;
      const editOnly = m.endpoint?.endsWith('/edits');
      return mode === 'edit_image'
        ? editOnly || /gpt-image|image_edit/.test(m.model_id + ' ' + m.scheme_id)
          || (m.feature_keys || []).some(k => /图片编辑|图像编辑|image.edit/i.test(k))
        : !editOnly;
    }
    if (mode === 'tts' || mode === 'audio_gen') {
      return m.scheme_type === 'audio' && audioMode(m) === (mode === 'tts' ? 'tts' : 'generate');
    }
    if (m.scheme_type !== 'video') return false;
    if (mode === 'video') return true;
    const feature = mode === 'video_extend' ? /延长视频|视频延长|extend/i : /编辑视频|视频编辑|edit/i;
    return /seedance2|dashscope_video/.test(m.scheme_id || '') || /seedance|artsdance|wan/i.test(m.model_id)
      || (m.feature_keys || []).some(k => feature.test(k) || k === '全能参考');
  });
}

export function availableTools(models: PlaygroundModel[], modules: UserNavModule[]) {
  const enabled = new Set(modules.filter(m => m.enabled).map(m => m.id));
  return (Object.keys(groups) as Tool[]).flatMap(id => {
    if (!enabled.has(id)) return [];
    const modes = groups[id].filter(mode =>
      (mode !== 'edit_image' || enabled.has('image_edit')) && filterModelsForHomeMode(models, mode).length);
    return modes.length ? [{ id, modes }] : [];
  });
}

export const slotTypes = {
  refs: 'all', first_frame: 'image', last_frame: 'image', source_video: 'video',
  source_image: 'image', ref_audio: 'audio', ref_image: 'image',
} as const;
export type Slot = keyof typeof slotTypes;
export type Slots = Partial<Record<Slot, PGAsset[]>>;

export function referenceSlots(mode: HomeModality, model: PlaygroundModel): Slot[] {
  switch (mode) {
    case 'tts': return [];
    case 'image': return model.max_reference_images === 0 ? [] : ['refs'];
    case 'edit_image': return ['source_image'];
    case 'video_extend': return ['source_video'];
    case 'edit_video': return ['source_video', 'refs'];
    case 'audio_gen': {
      const family = seedAudioMode(model);
      if (family === 'legacy') return [];
      return family === 'reference' ? ['ref_image', 'ref_audio'] : ['ref_audio'];
    }
    case 'video': {
      const last = model.inputs?.find(p => p.key === 'last_frame' || p.key === 'end_frame');
      return last?.enabled === false || /viduq4/i.test(model.model_id)
        ? ['refs', 'first_frame'] : ['refs', 'first_frame', 'last_frame'];
    }
  }
}

export function setSlotAssets(slots: Slots, key: Slot, assets: PGAsset[]): Slots {
  const next = { ...slots, [key]: assets };
  if (assets.length && key === 'refs') {
    delete next.first_frame;
    delete next.last_frame;
  }
  if (assets.length && (key === 'first_frame' || key === 'last_frame')) delete next.refs;
  if (assets.length && key === 'ref_image') delete next.ref_audio;
  if (assets.length && key === 'ref_audio') delete next.ref_image;
  return next;
}

type Creation = { error: 'sourceRequired' | 'frameRequired' | 'needPrompt' | 'invalidReference' | 'privateReference' }
  | { view: 'images' | 'videos' | 'audios'; payload: Omit<HandoffPayload, 'nonce'> };

export function composerVideoMode(mode: HomeModality, slots: Slots) {
  if (mode === 'video_extend') return 'extend';
  if (mode === 'edit_video') return 'edit';
  if (slots.last_frame?.length) return 'first_last_frame';
  if (slots.first_frame?.length) return 'image2video';
  return slots.refs?.length ? 'reference' : 'text2video';
}

export function prepareCreation(
  mode: HomeModality, model: PlaygroundModel, text: string, slots: Slots,
  paramValues: Record<string, unknown>, voiceId?: string,
): Creation {
  const prompt = text.trim();
  const base = { homeMode: mode, modelMid: model.mid, prompt, paramValues, autoSubmit: true };
  const assets = Object.values(slots).flat();
  if (assets.some(a => isRelayContentUrl(a.file_url))) return { error: 'privateReference' };
  const allowed = referenceSlots(mode, model);
  for (const key of Object.keys(slots) as Slot[]) {
    const type = mode === 'image' ? 'image' : slotTypes[key];
    if (slots[key]?.some(a => !a.file_url || !allowed.includes(key) || (type !== 'all' && a.media_type !== type))) {
      return { error: 'invalidReference' };
    }
  }
  if (mode === 'image' || mode === 'edit_image') {
    const refs = mode === 'edit_image' ? slots.source_image || [] : slots.refs || [];
    if (mode === 'edit_image' && !refs.length) return { error: 'sourceRequired' };
    if (!prompt && !(paramValues.auto_split_layers && refs.length)) return { error: 'needPrompt' };
    return { view: 'images', payload: { ...base, referenceAssets: refs, referenceUrls: refs.map(a => a.file_url) } };
  }
  if (mode === 'tts' || mode === 'audio_gen') {
    if (!prompt) return { error: 'needPrompt' };
    return { view: 'audios', payload: { ...base, voiceId, audioSubMode: mode === 'tts' ? 'tts' : 'generate',
      referenceAssets: [...slots.ref_image || [], ...slots.ref_audio || []] } };
  }
  const firstFrame = slots.first_frame?.[0];
  const lastFrame = slots.last_frame?.[0];
  const sourceAsset = slots.source_video?.[0];
  const refs = slots.refs || [];
  if (!sourceAsset && mode !== 'video') return { error: 'sourceRequired' };
  if (lastFrame && !firstFrame) return { error: 'frameRequired' };
  if (!prompt && !assets.length) return { error: 'needPrompt' };
  const videoMode = composerVideoMode(mode, slots);
  return { view: 'videos', payload: { ...base, firstFrame, lastFrame, sourceAsset, videoMode, referenceAssets: refs } };
}
