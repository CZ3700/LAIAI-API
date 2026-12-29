import { textModelAliases } from '../../../utils/language.ts';
import { parseFeatureAttrList } from '../components/scheme/modelFeatures.ts';

const order = ['text', 'image', 'video', 'audio', 'file', 'vector'] as const;
export type Modality = (typeof order)[number];

interface Model {
  type_name?: string;
  type_name_en?: string;
  feature_keys?: string[];
  feature_attributes?: string | string[];
  billing?: any;
}

// An omitted side can inherit a category default. An empty side is deliberately
// unknown, e.g. a reference video mode can accept several different port types.
type IO = { inputs?: Modality[]; outputs?: Modality[] };
const chat: IO = { inputs: ['text'], outputs: ['text'] };
const image: IO = { inputs: ['text'], outputs: ['image'] };
const video: IO = { inputs: [], outputs: ['video'] };
const audio: IO = { inputs: [], outputs: ['audio'] };
const speech: IO = { inputs: ['text'], outputs: ['audio'] };
const embedding: IO = { inputs: ['text'], outputs: ['vector'] };

function token(value?: string) {
  return typeof value === 'string' ? value.trim().toLowerCase().replace(/[ _·]+/g, '-') : '';
}

function index(rows: [IO, ...string[]][]) {
  const entries = new Map<string, IO>();
  for (const [io, ...names] of rows) {
    for (const name of names) entries.set(token(name), io);
  }
  return entries;
}

// Both fields can carry Chinese catalog labels or the scheme's machine keys.
const features = index([
  [image, 'create-image', 'text-to-image', '文生图', '创建图片'],
  [{ inputs: ['text', 'image'], outputs: ['image'] }, 'edit-image', 'text-image-to-image', 'multi-image-to-image',
    '图文生图', '多图文生图', '编辑图片', '图生图'],
  [{ inputs: ['image'], outputs: ['image'] }, 'upscale-image', 'edit-mask', 'edit-bbox', 'image-to-image',
    'inpainting', 'upscale', 'mask', 'bbox', 'image-enhance', 'image-bg-remove', '蒙版', '坐标框', '放大图片', '局部重绘',
    '图像画质增强', '图像背景移除', '图层拆解', '高清放大'],
  [{ inputs: ['text'], outputs: ['video'] }, 'text-to-video', '文生视频'],
  [{ inputs: ['image'], outputs: ['video'] }, 'image-to-video', 'starting-frame', 'start-end-frame', 'start-end-frame-video',
    '首尾帧', '首尾帧生视频', '首帧生视频', '图生视频', '图生视频（首帧）', '图生视频(首帧)'],
  [{ inputs: ['video'], outputs: ['video'] }, 'edit-video', 'video-edit', 'extend', 'video-extend',
    'video-to-video', 'video-enhance', 'video-subtitle-erase', '视频生视频', '视频编辑', '编辑视频',
    '视频延长', '延长视频', '视频画质增强', '视频字幕擦除'],
  [video, 'reference-i2v', 'reference-video', 'omni-reference-video', 'reference-to-video', 'audio-video',
    '全能参考生视频', '参考生视频', '有声视频'],
  [{ inputs: ['video', 'audio'], outputs: ['video'] }, 'lipsync', '对口型'],
  [{ inputs: ['image'] }, 'multi-image-ref', '多图参考', '垫图'],
  [{ inputs: ['video'] }, 'video-ref', '视频参考'],
  [{ inputs: ['audio'] }, 'audio-driven', '音频驱动', 'voice-clone', '声音克隆'],
  [speech, 'speech', 'tts', 'text-to-speech', 'speech-synthesis', '语音合成', '文本转语音'],
  [{ inputs: ['audio'], outputs: ['text'] }, 'stt', 'asr', 'speech-to-text', 'speech-recognition', '语音识别', '語音識別', '语音转文字', '語音轉文字', '语音转写', '語音轉寫'],
  [{ inputs: ['audio'], outputs: ['audio'] }, 'realtime-audio', '实时语音'],
  [audio, 'audio-gen', 'audio-generation', 'music-gen', 'sfx-gen', '音频生成', '音乐生成', '音效生成'],
  [embedding, 'text-embedding', '文本向量'],
  [{ inputs: [], outputs: ['vector'] }, 'multimodal-embedding', '多模态向量'],
  [{ inputs: ['text'], outputs: [] }, 'text-rerank', '文本重排'],
]);

const labels: Record<Modality, string[]> = {
  text: ['文字', '文本'], image: ['图片', '图像'], video: ['视频'],
  audio: ['音频', '语音'], file: ['文件'], vector: ['向量'],
};
const understanding = new Map<string, Modality>();
for (const kind of order) {
  for (const label of labels[kind]) {
    features.set('输入-' + label + '输入', { inputs: [kind] });
    features.set('输出-' + label + '输出', { outputs: [kind] });
    understanding.set('理解' + label, kind);
    understanding.set(label + '理解', kind);
  }
  features.set('input-' + kind, { inputs: [kind] });
  features.set('output-' + kind, { outputs: [kind] });
  features.set(kind + '-input', { inputs: [kind] });
  features.set(kind + '-output', { outputs: [kind] });
  understanding.set('understand-' + kind, kind);
  understanding.set(kind + '-understanding', kind);
}

// The format filters and request examples must agree on category aliases.
// A feature or billing hint can refine the filters without identifying an API.
const categories = { chat, embedding, image, video };
const categoryNames = {
  chat: [...textModelAliases, 'reasoning'],
  embedding: ['向量', '嵌入', '文本向量', 'embed', 'embedding', 'embeddings', 'vector'],
  image: ['图像', '图片', '圖片', '圖像', '图片生成', '图像生成', 'image', 'images', 'img', 'picture', 'image-generation'],
  video: ['视频', '影片', '視頻', '视频生成', 'video', 'video-generation'],
};
const categoryIndex = new Map<string, keyof typeof categories>();
for (const kind of Object.keys(categories) as (keyof typeof categories)[]) {
  for (const label of categoryNames[kind]) categoryIndex.set(token(label), kind);
}

export function modelCategory(model: Model) {
  for (const name of [model.type_name, model.type_name_en]) {
    const category = categoryIndex.get(token(name).replace(/-?\[nsfw\]$/, ''));
    if (category) return category;
  }
}

// Rates for tokens, requests and seconds alone say nothing about the media.
const billingRules = index([
  [chat, 'doubao_chat', 'kimi_chat', 'claude', 'glm_5_3'],
  [image, 'per_image', 'image_resolution', 'image_resolution_io', 'image_size_pixel', 'gpt_billing', 'vidu_image', 'volc_seedream_pro'],
  [video, 'video_resolution', 'minimax_h3', 'video_seconds_io', 'video_seconds_ref', 'fal_ref_video',
    'video_quality', 'kling_video', 'kling4_video', 'vidu_video', 'seedance2.0', 'seedance1.5pro', 'seedance1.0'],
  [speech, 'characters'],
  [audio, 'volc_audio_gen'],
]);

export function modelFeatureKeys(model: Model) {
  const raw = model.feature_attributes;
  // Older marketplace entries also use a plain label or comma-separated list.
  const attrs = typeof raw === 'string' && !/^\s*(?:\[|\{|")/.test(raw) ? raw.split(/[,，]/) : raw;
  return [...parseFeatureAttrList(model.feature_keys), ...parseFeatureAttrList(attrs)].map(token);
}

export function modelModalities(model: Model): { inputs: Modality[]; outputs: Modality[] } {
  const keys = modelFeatureKeys(model);
  const types = [model.type_name, model.type_name_en].map(name => token(name).replace(/-?\[nsfw\]$/, ''));
  const category = modelCategory(model);
  const rules = keys.map(key => features.get(key)).filter(io => io !== undefined);
  const extras = keys.map(key => understanding.get(key)).filter(kind => kind !== undefined);
  // "speech" is a synthesis tool key, but it is also a broad audio category.
  const defaults = types.map(key => key !== 'speech' && features.get(key)).find(Boolean)
    || (extras.length ? chat : undefined)
    || (category && categories[category])
    || billingRules.get(token(model.billing?.billing_rule));

  const inputs = new Set(rules.some(rule => rule.inputs) ? [] : defaults?.inputs);
  const outputs = new Set(rules.some(rule => rule.outputs) ? [] : defaults?.outputs);
  for (const rule of rules) {
    rule.inputs?.forEach(kind => inputs.add(kind));
    rule.outputs?.forEach(kind => outputs.add(kind));
  }
  extras.forEach(kind => inputs.add(kind));
  return { inputs: order.filter(kind => inputs.has(kind)), outputs: order.filter(kind => outputs.has(kind)) };
}
