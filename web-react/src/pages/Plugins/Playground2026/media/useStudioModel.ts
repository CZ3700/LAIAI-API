import { useCallback, useEffect, useRef, useState } from 'react';
import { useLocation } from 'react-router-dom';
import { App } from 'antd';
import { useTranslation } from 'react-i18next';
import type { PlaygroundModel } from '../../components/scheme/types';
import { initHomeModelValues, type HomeModality } from '../components/homeModeConfig';
import { usePlayground2026, type HandoffPayload } from '../context/Playground2026Context';
import { handoffAction, videoSettings } from '../services/mediaPayload';
import { pgApi } from '../services/pg2026Api';
import { mediaError, wasCanceled } from '../services/mediaResults';

export function useIncoming(setup: (incoming: HandoffPayload) => void) {
  const location = useLocation();
  const { consumeHandoff, loadingConfig, configError } = usePlayground2026();
  const [incoming, setIncoming] = useState<HandoffPayload | null>(null);
  useEffect(() => {
    if (!location.state?.studioNonce || loadingConfig || configError) return;
    const next = consumeHandoff(location, location.state.studioNonce);
    if (!next) return;
    setup(next);
    setIncoming(next);
  }, [location, consumeHandoff, loadingConfig, configError, setup]);
  return incoming;
}

// Wait for the selected model, its saved preset and all handoff fields to
// render before submitting. Strict Mode and language changes must not re-run it.
export function useHandoffSubmit(incoming: HandoffPayload | null, selection: ReturnType<typeof useStudioModel>, submit: () => void) {
  const handled = useRef(0);
  useEffect(() => {
    if (!incoming || handled.current === incoming.nonce) return;
    const action = handoffAction(incoming, selection);
    if (action === 'wait') return;
    handled.current = incoming.nonce;
    if (action === 'submit') submit();
  }, [selection, incoming, submit]);
}

export function useStudioModel(
  models: PlaygroundModel[], mode: HomeModality, incoming: HandoffPayload | null,
  videoMode?: string | ((model: PlaygroundModel) => string),
) {
  const { t } = useTranslation('studio');
  const { message } = App.useApp();
  const { getSessionSignal, errorMappings } = usePlayground2026();
  const [choice, setChoice] = useState({ mid: '', nonce: 0 });
  const [saved, setSaved] = useState({ key: '', locked: false, failed: false });
  const [values, setValues] = useState<Record<string, any>>({});
  const nonce = incoming?.nonce || 0;
  const requested = choice.nonce === nonce ? choice.mid : incoming?.modelMid || '';
  const model = models.find(m => m.mid === requested) || models[0];
  const key = JSON.stringify([model?.mid, mode, nonce]);
  const [attempt, setAttempt] = useState(0);
  const saveKey = useRef('');
  const override = choice.nonce !== nonce ? incoming : null;

  useEffect(() => {
    if (!model) return;
    const controller = new AbortController();
    const signal = controller.signal;
    const load = async () => {
      const defaults = initHomeModelValues(model);
      let failed = false;
      let preset = {};
      let locked = false;
      try {
        const response = await pgApi.getModelConfig(model.mid, signal);
        locked = Boolean(response.is_locked);
        if (locked) preset = response.param_values || {};
      } catch {
        failed = true;
      }
      if (signal.aborted) return;
      const next: Record<string, any> = { ...defaults, ...preset, ...override?.paramValues };
      if (override?.ratio && !override.paramValues?.ratio) next.ratio = override.ratio;
      if (override?.resolution) next.resolution = override.resolution;
      if (override?.duration) next.duration = override.duration;
      if (override?.format) next.response_format = override.format;
      if (override?.voiceId) next.voice_id = override.voiceId;
      setValues(next);
      setSaved({ key, failed, locked });
    };
    void load();
    return () => controller.abort();
  }, [model, mode, override, key, attempt]);

  const ready = !!model && saved.key === key;
  const effective = model && videoMode
    ? videoSettings(model, typeof videoMode === 'string' ? videoMode : videoMode(model), values)
    : { model, values };
  const save = async () => {
    if (!model || !ready || saveKey.current) return;
    saveKey.current = key;
    try {
      await pgApi.putModelConfig(model.mid, effective.values, 1, getSessionSignal());
      setSaved(s => s.key === key ? { ...s, locked: true, failed: false } : s);
      message.success(t('media.presetSaved'));
    } catch (error) {
      if (!wasCanceled(error)) message.error(mediaError(error, t('media.saveFailed'), errorMappings));
    } finally {
      saveKey.current = '';
    }
  };
  const reset = async () => {
    if (!model || !ready || saveKey.current) return;
    saveKey.current = key;
    try {
      if (saved.locked) await pgApi.deleteModelConfig(model.mid, getSessionSignal());
      setValues(initHomeModelValues(model));
      setSaved(s => s.key === key ? { ...s, locked: false } : s);
    } catch (error) {
      if (!wasCanceled(error)) message.error(mediaError(error, t('media.saveFailed'), errorMappings));
    } finally {
      saveKey.current = '';
    }
  };
  const patch = useCallback((value: Record<string, any>) => setValues(prev => ({ ...prev, ...value })), []);
  return {
    models, ...effective, mode, patch, ready, reset, save,
    overridden: !override,
    select: (mid: string) => setChoice({ mid, nonce }),
    retry: () => setAttempt(n => n + 1),
    locked: saved.locked,
    failed: ready && saved.failed,
    missing: !!requested && model?.mid !== requested,
  };
}
