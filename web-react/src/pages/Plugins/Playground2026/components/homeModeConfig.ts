import type { PlaygroundModel, SchemeParam } from '../../components/scheme/types';
import {
  composeImageSpecialDefaults,
  formatImageParamsTriggerLabel,
  parseImageSpecialState,
} from '../../components/scheme/imageSpecialParams';
import { initSchemeParamDefaults } from '../../components/scheme/generationParams';
import {
  formatParamOptionLabel,
  formatShortcutSummary,
  getShortcutSummaryParams,
} from '../../components/scheme/schemeQuickBar';

export type HomeModality =
  | 'image'
  | 'video'
  | 'video_extend'
  | 'tts'
  | 'audio_gen'
  | 'edit_image'
  | 'edit_video';

export const PRIMARY_HOME_MODES = ['image', 'video', 'video_extend', 'tts'] as const;
export const OVERFLOW_HOME_MODES = ['audio_gen', 'edit_image', 'edit_video'] as const;

export const HOME_MODE_META: Record<
  HomeModality,
  {
    label: string;
    placeholder: string;
    showPresets: boolean;
    composerCompact: boolean;
    presetModality?: 'image' | 'video' | 'audio';
  }
> = {
  image: {
    label: '图片',
    placeholder: '描述你想象中的画面',
    showPresets: true,
    composerCompact: true,
    presetModality: 'image',
  },
  video: {
    label: '视频',
    placeholder: '描述你想象中的视频',
    showPresets: true,
    composerCompact: false,
    presetModality: 'video',
  },
  video_extend: {
    label: '视频延长',
    placeholder: '例如：向后延长 @video1；续写 @video1 前 5 秒',
    showPresets: false,
    composerCompact: false,
  },
  tts: {
    label: '语音合成',
    placeholder: '输入要合成的文稿',
    showPresets: true,
    composerCompact: true,
    presetModality: 'audio',
  },
  audio_gen: {
    label: '音频生成',
    placeholder: '描述你想生成的声音、音效或对白',
    showPresets: false,
    composerCompact: false,
  },
  edit_image: {
    label: '编辑图片',
    placeholder: '描述你想怎么改这张图',
    showPresets: false,
    composerCompact: false,
  },
  edit_video: {
    label: '编辑视频',
    placeholder: '例如：把 @video1 的人物修改为 @image1；删掉 @video1 的背景音乐',
    showPresets: false,
    composerCompact: false,
  },
};

export interface HomeRefSlotSpec {
  key: 'refs' | 'first_frame' | 'last_frame' | 'source_video' | 'source_image' | 'ref_audio' | 'ref_image';
  label: string;
  mediaFilter: 'image' | 'video' | 'audio' | 'all';
  multiple: boolean;
  max: number;
  icon: 'plus' | 'frame' | 'video' | 'audio' | 'image';
  group?: number;
}

function isTtsModel(m: PlaygroundModel): boolean {
  if (m.scheme_type !== 'audio') return false;
  const endpoint = String(m.endpoint || '').toLowerCase();
  const schemeId = String(m.scheme_id || '').toLowerCase();
  const modelId = String(m.model_id || '').toLowerCase();
  if (endpoint === '/v1/audio/generations' || /tts-next|audio-gen|seed-audio|audio-1/.test(modelId)) {
    return false;
  }
  if (endpoint === '/v1/audio/speech' || schemeId.includes('tts') || /tts/.test(modelId)) {
    return true;
  }
  return (m.feature_keys || []).some((k) => k.includes('语音合成'));
}

export function isSeedanceModel(model?: PlaygroundModel): boolean {
  if (!model) return false;
  const sid = String(model.scheme_id || '').toLowerCase();
  const mid = String(model.model_id || '').toLowerCase();
  return sid === 'seedance2.0' || sid === 'seedance1.5pro' || /seedance|artsdance/.test(mid);
}

export function isDoubaoAudioGenModel(model?: PlaygroundModel): boolean {
  if (!model) return false;
  const sid = String(model.scheme_id || '').toLowerCase();
  const mid = String(model.model_id || '').toLowerCase();
  return sid === 'doubao_audio_1' || /doubao.*audio|seed-audio/.test(mid);
}

function supportsLastFrame(model?: PlaygroundModel): boolean {
  if (!model) return true;
  const mid = String(model.model_id || '').toLowerCase();
  if (mid.includes('viduq4')) return false;
  const lf = (model.inputs || []).find((p) => p.key === 'last_frame' || p.key === 'end_frame');
  if (lf && lf.enabled === false) return false;
  return true;
}

export function filterModelsForHomeMode(models: PlaygroundModel[], mode: HomeModality): PlaygroundModel[] {
  if (mode === 'image' || mode === 'edit_image') {
    return models.filter((m) => m.scheme_type === 'image');
  }
  if (mode === 'video') {
    return models.filter((m) => m.scheme_type === 'video');
  }
  if (mode === 'video_extend' || mode === 'edit_video') {
    const allVideo = models.filter((m) => m.scheme_type === 'video');
    const matched = allVideo.filter((m) => {
      const sid = String(m.scheme_id || '').toLowerCase();
      const mid = String(m.model_id || '').toLowerCase();
      const feats = m.feature_keys || [];
      return (
        sid === 'seedance2.0' ||
        sid === 'dashscope_video' ||
        /seedance|artsdance|wan/.test(mid) ||
        feats.some((k) => /延长视频|视频延长|编辑视频|全能参考/.test(k))
      );
    });
    return matched.length > 0 ? matched : allVideo;
  }
  if (mode === 'tts') {
    const allAudio = models.filter((m) => m.scheme_type === 'audio');
    const matched = allAudio.filter(isTtsModel);
    return matched.length > 0 ? matched : allAudio;
  }
  // audio_gen
  const allAudio = models.filter((m) => m.scheme_type === 'audio');
  const matched = allAudio.filter((m) => !isTtsModel(m));
  return matched.length > 0 ? matched : allAudio;
}

export function resolveHomeRefSlots(
  mode: HomeModality,
  model?: PlaygroundModel,
): { style: 'none' | 'inline-plus' | 'cards'; slots: HomeRefSlotSpec[] } {
  switch (mode) {
    case 'image':
      return {
        style: 'inline-plus',
        slots: [
          {
            key: 'refs',
            label: '参考素材',
            mediaFilter: 'image',
            multiple: true,
            max: model?.max_reference_images || 8,
            icon: 'plus',
          },
        ],
      };
    case 'tts':
      return { style: 'none', slots: [] };
    case 'video': {
      const slots: HomeRefSlotSpec[] = [
        {
          key: 'refs',
          label: '参考素材',
          mediaFilter: 'all',
          multiple: true,
          max: model?.max_reference_images || 9,
          icon: 'plus',
          group: 0,
        },
        {
          key: 'first_frame',
          label: '首帧',
          mediaFilter: 'image',
          multiple: false,
          max: 1,
          icon: 'frame',
          group: 1,
        },
      ];
      if (supportsLastFrame(model)) {
        slots.push({
          key: 'last_frame',
          label: '尾帧',
          mediaFilter: 'image',
          multiple: false,
          max: 1,
          icon: 'frame',
          group: 1,
        });
      }
      return { style: 'cards', slots };
    }
    case 'video_extend':
      return {
        style: 'cards',
        slots: [
          { key: 'source_video', label: '源视频', mediaFilter: 'video', multiple: false, max: 1, icon: 'video', group: 0 },
          {
            key: 'refs',
            label: '参考素材',
            mediaFilter: 'all',
            multiple: true,
            max: model?.max_reference_images || 9,
            icon: 'plus',
            group: 1,
          },
        ],
      };
    case 'audio_gen':
      if (isDoubaoAudioGenModel(model)) {
        return {
          style: 'cards',
          slots: [
            { key: 'ref_image', label: '参考图', mediaFilter: 'image', multiple: false, max: 1, icon: 'image', group: 0 },
            { key: 'ref_audio', label: '参考音频', mediaFilter: 'audio', multiple: false, max: 1, icon: 'audio', group: 0 },
          ],
        };
      }
      return {
        style: 'cards',
        slots: [
          { key: 'ref_audio', label: '参考音频', mediaFilter: 'audio', multiple: false, max: 1, icon: 'audio', group: 0 },
        ],
      };
    case 'edit_image':
      return {
        style: 'cards',
        slots: [
          { key: 'source_image', label: '来源图片', mediaFilter: 'image', multiple: false, max: 1, icon: 'frame', group: 0 },
        ],
      };
    case 'edit_video':
      return {
        style: 'cards',
        slots: [
          { key: 'source_video', label: '来源视频', mediaFilter: 'video', multiple: false, max: 1, icon: 'video', group: 0 },
          {
            key: 'refs',
            label: '参考素材',
            mediaFilter: 'all',
            multiple: true,
            max: model?.max_reference_images || 9,
            icon: 'plus',
            group: 1,
          },
        ],
      };
  }
}

export function resolveEffectiveParams(mode: HomeModality, model?: PlaygroundModel): SchemeParam[] {
  const base = Array.isArray(model?.params) ? model!.params : [];
  if (!isSeedanceModel(model)) return base;

  if (mode === 'video_extend') {
    return base
      .filter((p) => p.key !== 'web_search')
      .map((p) => {
        if (p.key === 'ratio' || p.key === 'aspect_ratio') {
          return { ...p, options: ['adaptive'], default: 'adaptive', required: true };
        }
        if (p.key === 'duration') {
          return {
            ...p,
            label: '成片时长',
            hint: '这是生成结果的总秒数，不是在原片上再加的秒数。要比原视频更长，才会看出延长。',
          };
        }
        if (p.key === 'generate_audio') {
          return {
            ...p,
            default: true,
            hint: '编辑或延长时会打开，以保留原视频声音',
          };
        }
        return p;
      });
  }

  if (mode === 'edit_video') {
    return base
      .filter((p) => p.key !== 'duration' && p.key !== 'web_search')
      .map((p) => {
        if (p.key === 'ratio' || p.key === 'aspect_ratio') {
          return { ...p, options: ['adaptive'], default: 'adaptive', required: true };
        }
        if (p.key === 'generate_audio') {
          return {
            ...p,
            default: true,
            hint: '编辑或延长时会打开，以保留原视频声音',
          };
        }
        return p;
      });
  }

  return base;
}

export function initHomeModelValues(mode: HomeModality, model?: PlaygroundModel): Record<string, any> {
  const effectiveParams = resolveEffectiveParams(mode, model);
  const values = initSchemeParamDefaults(effectiveParams);
  if (model?.image_special_params?.enabled) {
    Object.assign(values, composeImageSpecialDefaults(model.image_special_params));
  }
  return values;
}

export function formatHomeParamSummary(
  mode: HomeModality,
  model: PlaygroundModel | undefined,
  values: Record<string, any>,
): { text: string; ratioIconValue?: string } {
  const effectiveParams = resolveEffectiveParams(mode, model);
  if (mode === 'image' || mode === 'edit_image') {
    const summaryCandidates = effectiveParams.filter((p) => p.type !== 'switch');
    const raw = formatImageParamsTriggerLabel(model, summaryCandidates, values, '默认参数');
    const text = raw.replace(/\s*\|\s*/g, ' / ');
    let ratioIconValue: string | undefined;
    if (model?.image_special_params?.enabled) {
      const st = parseImageSpecialState(values, model.image_special_params);
      if (!st.sizeOmitted) {
        ratioIconValue = st.customPixels ? '1:1' : st.ratio;
      }
    } else if (typeof values.size === 'string' && /^\d+:\d+$/.test(values.size)) {
      ratioIconValue = values.size;
    } else if (typeof values.ratio === 'string') {
      ratioIconValue = values.ratio;
    }
    return { text, ratioIconValue };
  }

  if (mode === 'video' || mode === 'video_extend' || mode === 'edit_video') {
    const summaryParams = getShortcutSummaryParams(effectiveParams);
    const raw = formatShortcutSummary(summaryParams, values);
    const text = raw ? raw.replace(/\s*\|\s*/g, ' / ') : '默认参数';
    const ratioVal = values.ratio;
    return {
      text,
      ratioIconValue: typeof ratioVal === 'string' && ratioVal ? ratioVal : undefined,
    };
  }

  // tts / audio_gen
  const fmtParam = effectiveParams.find((p) => p.key === 'response_format');
  const rawFmt = values.response_format ?? fmtParam?.default ?? (mode === 'tts' ? 'mp3' : 'wav');
  if (rawFmt === null || rawFmt === '') {
    return { text: '留空' };
  }
  const label = fmtParam ? formatParamOptionLabel(fmtParam, rawFmt) : String(rawFmt).toUpperCase();
  return { text: label.toUpperCase() };
}

export function resolveModelVoicePolicy(
  mode: HomeModality,
  model?: PlaygroundModel,
): { visible: boolean; optional: boolean; catalog: string; defaultVoiceId: string } {
  if (mode === 'tts') {
    return {
      visible: true,
      optional: false,
      catalog: model?.voice_library?.catalog || 'doubao_tts_2',
      defaultVoiceId: model?.voice_library?.default || '',
    };
  }
  if (mode === 'audio_gen' && model?.voice_library?.enabled) {
    return {
      visible: true,
      optional: true,
      catalog: model.voice_library.catalog || 'doubao_tts_2',
      defaultVoiceId: '',
    };
  }
  return {
    visible: false,
    optional: true,
    catalog: '',
    defaultVoiceId: '',
  };
}
