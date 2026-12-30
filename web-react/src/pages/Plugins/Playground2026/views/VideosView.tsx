import { useMemo, useRef, useState } from 'react';
import { Button, Select } from 'antd';
import { SwapOutlined, VideoCameraOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAsset } from '../services/pg2026Api';
import { buildVideoPayload } from '../services/mediaPayload';
import { isRelayContentUrl, mediaError, wasCanceled } from '../services/mediaResults';
import { submitVideo } from '../services/studioWorks';
import { referenceSlots } from '../composer/modes';
import { filterModelsForHomeMode } from '../components/homeModeConfig';
import { ModelField, ParameterField, PromptField } from '../media/Controls';
import { References } from '../media/References';
import { WorksStage } from '../media/WorksStage';
import { useHandoffSubmit, useIncoming, useStudioModel } from '../media/useStudioModel';

const modes = ['text2video', 'image2video', 'first_last_frame', 'reference', 'edit', 'extend'];

function videoModality(mode: string) {
  if (mode === 'edit') return 'edit_video';
  if (mode === 'extend') return 'video_extend';
  return 'video';
}

export default function VideosView() {
  const { t } = useTranslation('studio');
  const {
    models, errorMappings, registerPendingTask, linkingVideo, storageConfigured, bumpAssetsVersion, getSessionSignal,
  } = usePlayground2026();
  const [mode, setMode] = useState('text2video');
  const [prompt, setPrompt] = useState('');
  const [references, setReferences] = useState<PGAsset[]>([]);
  const [first, setFirst] = useState<PGAsset[]>([]);
  const [last, setLast] = useState<PGAsset[]>([]);
  const [source, setSource] = useState<PGAsset[]>([]);
  const [busy, setBusy] = useState(false);
  const [awaitingReceipt, setAwaitingReceipt] = useState(false);
  const submitting = busy || (awaitingReceipt && linkingVideo);
  const [error, setError] = useState('');
  const lock = useRef(false);
  const modality = videoModality(mode);
  const choices = useMemo(() => modes.map(value => {
    const kind = videoModality(value);
    const available = filterModelsForHomeMode(models, kind).filter(m => {
      if (value === 'first_last_frame') return referenceSlots(kind, m).includes('last_frame');
      if (value === 'image2video') return m.max_reference_images !== 0;
      return true;
    });
    return { value, available };
  }), [models]);
  const available = choices.find(item => item.value === mode)!.available;
  const incoming = useIncoming(h => {
    if (h.videoMode && modes.includes(h.videoMode)) setMode(h.videoMode);
    else if (h.modelMid) setMode('text2video');
    if (h.prompt != null) setPrompt(h.prompt);
    if (h.homeMode || h.referenceAssets) setReferences(h.referenceAssets || []);
    if (h.homeMode || h.firstFrame) setFirst(h.firstFrame ? [h.firstFrame] : []);
    if (h.homeMode || h.lastFrame) setLast(h.lastFrame ? [h.lastFrame] : []);
    if (h.homeMode || h.sourceAsset) setSource(h.sourceAsset ? [h.sourceAsset] : []);
  });
  const selection = useStudioModel(available, modality, incoming, mode);
  const { model, values, ready, missing } = selection;
  const isFrames = mode === 'first_last_frame';
  const isSource = mode === 'edit' || mode === 'extend';
  const isImage = mode === 'image2video';
  const isReference = mode === 'reference' || mode === 'edit';
  const max = model?.max_reference_images ?? 4;
  const valid = Boolean(
    (isSource && source.length) || (isFrames && first.length && last.length) ||
    (isImage && first.length) || (mode === 'reference' && references.length) ||
    (mode === 'text2video' && prompt.trim())
  );

  const generate = async () => {
    if (lock.current || submitting || !model || !ready || missing) return;
    if (!valid) return setError(t(mode === 'text2video' ? 'media.needPrompt' : 'media.sourceRequired'));
    const assets = [
      ...(isSource ? source : []),
      ...(isFrames || isImage ? first : []),
      ...(isFrames ? last : []),
      ...(isReference ? references : []),
    ];
    if (assets.some(a => isRelayContentUrl(a.file_url))) return setError(t('media.privateReference'));
    const urls = (kind: string) => assets.filter(a => a.media_type === kind).map(a => a.file_url);
    if (urls('image').length > max) return setError(t('media.limit', { number: max }));
    const text = prompt.trim();
    const payload = buildVideoPayload(model, {
      ...values, prompt: text, mode, images: urls('image'), videos: urls('video'), audios: urls('audio'),
    });
    lock.current = true;
    setBusy(true);
    setError('');
    const signal = getSessionSignal();
    try {
      const result = await submitVideo(() => pgApi.createVideoTask(payload, signal), {
        prompt: text, model_mid: model.mid, model_name: model.name,
        aspect_ratio: payload.ratio || payload.aspect_ratio || '', resolution: payload.resolution || '',
        duration_seconds: Math.max(0, Number(payload.duration) || 0),
        param_values: { ...values, mode, reference_ids: assets.map(a => a.id) },
      }, signal, registerPendingTask, t('media.noTask'), storageConfigured);
      setAwaitingReceipt(!result.linked);
    } catch (e) {
      if (!wasCanceled(e)) {
        setError(mediaError(e, t('media.generateFailed'), errorMappings));
        bumpAssetsVersion();
      }
    } finally {
      setBusy(false);
      lock.current = false;
    }
  };
  useHandoffSubmit(incoming, selection, () => void generate());

  return <div className="pg26-studio-split pgm-layout">
    <aside className="pg26-studio-panel">
      <div className="pg26-studio-panel-body">
        <h2>{t('media.videos')}</h2>
        <Select aria-label={t('media.videoMode')} value={mode} disabled={busy}
          onChange={next => {
            const nextModels = choices.find(item => item.value === next)?.available || [];
            selection.select(nextModels.find(m => m.mid === model?.mid)?.mid || '');
            setMode(next);
            setError('');
          }} options={choices.map(({ value, available }) => ({ value, label: t('media.' + value), disabled: !available.length }))} />
        <ModelField selection={selection} disabled={busy} />
        {isSource && <References label={t('media.sourceVideo')} assets={source} onChange={setSource} limit={1} type="video" disabled={busy} />}
        {(isImage || isFrames) && <div className="pgm-frames">
          <References label={t('media.firstFrame')} assets={first} onChange={setFirst} limit={1} type="image" disabled={busy} />
          {isFrames && <>
            <Button type="text" size="small" aria-label={t('media.swap')} icon={<SwapOutlined />}
              disabled={busy} onClick={() => { setFirst(last); setLast(first); }} />
            <References label={t('media.lastFrame')} assets={last} onChange={setLast} limit={1} type="image" disabled={busy} />
          </>}
        </div>}
        {isReference && <References label={t('media.references')} assets={references} onChange={setReferences}
          limit={max} type="all" disabled={busy} onInsert={index => setPrompt(prev => (prev + ' @' + (index + 1) + ' ').trimStart())} />}
        <PromptField selection={selection} modality="video" value={prompt} onChange={setPrompt} disabled={busy} />
        <ParameterField selection={selection} disabled={busy} />
      </div>
      <div className="pg26-studio-panel-foot">
        {error && <p className="pgm-warning" role="alert">{error}</p>}
        <Button type="primary" block size="large" icon={<VideoCameraOutlined />} onClick={generate} loading={submitting}
          disabled={submitting || !ready || missing || !valid}>{submitting ? t('media.submitting') : t('media.createVideo')}</Button>
      </div>
    </aside>
    <WorksStage type="video" onReuse={asset => setPrompt(asset.prompt)} />
  </div>;
}
