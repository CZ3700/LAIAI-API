import { useCallback, useMemo, useRef, useState } from 'react';
import { Button, Spin } from 'antd';
import { VideoCameraOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAsset } from '../services/pg2026Api';
import { buildEnhancePayload, enhanceVariant } from '../services/mediaPayload';
import { isRelayContentUrl, mediaError, wasCanceled } from '../services/mediaResults';
import { submitVideo } from '../services/studioWorks';
import { ModelField, ParameterField } from '../media/Controls';
import { References } from '../media/References';
import { WorksStage } from '../media/WorksStage';
import { useMediaUrl } from '../media/useMediaUrl';
import { useResource } from '../media/useResource';
import { useIncoming, useStudioModel } from '../media/useStudioModel';

function Comparison({ output }: { output: PGAsset }) {
  const { t } = useTranslation('studio');
  const [position, setPosition] = useState(50);
  const before = useRef<HTMLVideoElement>(null);
  const after = useRef<HTMLVideoElement>(null);
  const [error, setError] = useState(false);
  const load = useCallback(async (signal: AbortSignal) => {
    const id = Number(JSON.parse(output.param_values || '{}').source_asset_id);
    if (!id) throw new Error();
    const assets = await pgApi.listAssets({ asset_id: id, media_type: 'video', per_page: 1 }, signal);
    const input = assets.data.find(a => a.id === id);
    if (!input?.file_url) throw new Error();
    return input.file_url;
  }, [output]);
  const { data, state } = useResource(load, '');
  const source = useMediaUrl(data);
  const result = useMediaUrl(output.file_url);
  const sync = () => {
    if (!before.current || !after.current) return;
    const original = before.current;
    const enhanced = after.current;
    if (Math.abs(original.currentTime - enhanced.currentTime) > 0.1) original.currentTime = enhanced.currentTime;
    original.playbackRate = enhanced.playbackRate;
    if (enhanced.paused) original.pause();
    else if (original.paused) void original.play().catch(() => setError(true));
  };
  if (state === 'loading') return <Spin />;
  if (error || state === 'error') return <p role="alert" className="pgm-warning">{t('media.compareUnavailable')}</p>;
  return <div className="pgm-stack">
    <div className="pgm-row"><span>{t('media.original')}</span><span>{t('media.enhanced')}</span></div>
    <div className="pgm-compare">
      <video controls src={result || undefined} playsInline ref={after} onPlay={sync} onPause={sync}
        onTimeUpdate={sync} onSeeked={sync} onRateChange={sync} onError={() => setError(true)} />
      <video src={source || undefined} muted ref={before} playsInline style={{ clipPath: 'inset(0 ' + (100 - position) + '% 0 0)' }}
        onLoadedMetadata={sync} onError={() => setError(true)} />
      <span style={{ left: position + '%' }} />
    </div>
    <input type="range" min="0" max="100" aria-label={t('media.compare')} value={position} onChange={e => setPosition(+e.target.value)} />
  </div>;
}

export default function VideoEnhanceView() {
  const { t } = useTranslation('studio');
  const { models, getSessionSignal, registerPendingTask, storageConfigured, bumpAssetsVersion, errorMappings } = usePlayground2026();
  const available = useMemo(() => models.filter(m => m.scheme_type === 'video_enhance'), [models]);
  const [queue, setQueue] = useState<PGAsset[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [comparison, setComparison] = useState<PGAsset | null>(null);
  const lock = useRef(false);
  const incoming = useIncoming(h => {
    if (h.sourceAsset?.media_type === 'video') setQueue([h.sourceAsset]);
  });
  const selection = useStudioModel(available, 'video', incoming);
  const { model, values, ready, missing } = selection;

  const start = async () => {
    if (lock.current || !model || !ready || !queue.length || missing) return;
    lock.current = true;
    setBusy(true);
    setError('');
    const signal = getSessionSignal();
    try {
      for (const asset of queue) {
        signal.throwIfAborted();
        if (isRelayContentUrl(asset.file_url)) throw new Error(t('media.privateReference'));
        const payload = buildEnhancePayload(model, { ...values, video_url: asset.file_url });
        const result = await submitVideo(() => pgApi.createVideoEnhanceTask(payload, enhanceVariant(model), signal), {
          model_mid: model.mid, model_name: model.name, resolution: payload.resolution,
          file_name: 'enhanced-' + (asset.file_name || asset.id) + '.mp4',
          prompt: [model.name, payload.resolution, payload.fps ? '60 fps' : ''].filter(Boolean).join(' · '),
          param_values: { ...values, mode: 'video_enhance', source_asset_id: asset.id },
        }, signal, registerPendingTask, t('media.noTask'), storageConfigured);
        // Retrying a partial batch must not re-submit accepted jobs.
        setQueue(prev => prev.filter(item => item.id !== asset.id));
        if (!result.linked) throw new Error(t('media.taskLinkFailed', { id: result.asset.upstream_task_id }));
      }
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

  return <div className="pg26-studio-split pgm-layout">
    <aside className="pg26-studio-panel">
      <div className="pg26-studio-panel-body">
        <h2>{t('media.enhanceTitle')}</h2>
        <ModelField selection={selection} disabled={busy} />
        <References label={t('media.queue') + ' · ' + queue.length + ' / 100'} assets={queue}
          type="video" onChange={setQueue} limit={100} disabled={busy} />
        <ParameterField selection={selection} disabled={busy} />
      </div>
      <div className="pg26-studio-panel-foot">
        {error && <p className="pgm-warning" role="alert">{error}</p>}
        <Button type="primary" block size="large" icon={<VideoCameraOutlined />} onClick={start}
          disabled={!ready || missing || !queue.length} loading={busy}>{busy ? t('media.submitting') : t('media.enhance')}</Button>
      </div>
    </aside>
    <WorksStage type="video" enhanced onCompare={asset => setComparison(prev => prev?.id === asset.id ? null : asset)}>
      {comparison && <Comparison key={comparison.id} output={comparison} />}
    </WorksStage>
  </div>;
}
