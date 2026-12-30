import i18n from '../../../../i18n';
import type { PlaygroundModel } from '../../components/scheme/types';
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

import type { HomeModality } from '../composer/modes';
export type { HomeModality } from '../composer/modes';
import { seedAudioMode } from '../services/audioGeneration';
export { filterModelsForHomeMode } from '../composer/modes';

export function initHomeModelValues(model?: PlaygroundModel): Record<string, any> {
  const effectiveParams = model?.params || [];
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
  const effectiveParams = model?.params || [];
  if (mode === 'image' || mode === 'edit_image') {
    const summaryCandidates = effectiveParams.filter((p) => p.type !== 'switch');
    const raw = formatImageParamsTriggerLabel(model, summaryCandidates, values, i18n.t('studio:params.defaults'));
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
    const text = raw ? raw.replace(/\s*\|\s*/g, ' / ') : i18n.t('studio:params.defaults');
    const ratioVal = values.ratio;
    return {
      text,
      ratioIconValue: typeof ratioVal === 'string' && ratioVal ? ratioVal : undefined,
    };
  }

  // tts / audio_gen
  const fmtParam = effectiveParams.find((p) => p.key === 'response_format');
  const rawFmt = values.response_format !== undefined ? values.response_format : fmtParam?.default ?? (mode === 'tts' ? 'mp3' : 'wav');
  if (rawFmt === null || rawFmt === '') {
    return { text: i18n.t('studio:params.param_unspecified') };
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
  if (mode === 'audio_gen' && model?.voice_library?.enabled && seedAudioMode(model) !== 'legacy') {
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
