import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Popconfirm, Radio, Select, Spin } from 'antd';
import { DeleteOutlined, HeartFilled, HeartOutlined, ReloadOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAsset, type PGMediaType } from '../services/pg2026Api';
import { mediaRatio, mediaError, readMediaTask, wasCanceled } from '../services/mediaResults';
import { AssetThumb, Media } from '../library/Media';
import { temporaryWork } from '../services/taskSettlement';
import MediaPreviewModal from '../components/MediaPreviewModal';
import { useResource } from './useResource';
import './media.css';

interface Props {
  type: PGMediaType;
  recentIds?: number[];
  children?: React.ReactNode;
  hasPreview?: boolean;
  onReuse?: (asset: PGAsset) => void;
  onVisible?: (works: PGAsset[]) => void;
  enhanced?: boolean;
  onCompare?: (asset: PGAsset) => void;
}

export function isEnhanced(asset: PGAsset) {
  try { return JSON.parse(asset.param_values || '{}').mode === 'video_enhance'; }
  catch { return false; }
}

export function WorksStage({ type, recentIds, children, hasPreview, onReuse, onVisible, enhanced, onCompare }: Props) {
  const { t, i18n } = useTranslation('studio');
  const { assetsVersion, bumpAssetsVersion, refreshStorageStats, refreshAlbums, getSessionSignal, errorMappings, forgetPendingTask } = usePlayground2026();
  const [scope, setScope] = useState<'work' | 'session' | 'upload' | 'favorites'>('work');
  const [preview, setPreview] = useState<PGAsset | null>(null);
  const [page, setPage] = useState(1);
  const [view, setView] = useState<'stage' | 'gallery'>('stage');
  const [busyId, setBusyId] = useState(0);
  const [error, setError] = useState('');
  const [selected, setSelected] = useState(0);
  const size = 36;
  const load = useCallback(async (signal: AbortSignal) => {
    const result = await pgApi.listAssets({ source: scope === 'session' ? 'work' : scope, media_type: type, page, per_page: size }, signal);
    if (!Array.isArray(result.data)) throw new Error();
    return result;
  }, [type, scope, page, assetsVersion]);
  const { data, state, refresh } = useResource(load, { data: [], total: 0, page: 1, per_page: size });
  const works = useMemo(() => data.data.filter((a: PGAsset) =>
    (!enhanced || isEnhanced(a)) && (scope !== 'session' || recentIds?.includes(a.id))),
    [data.data, enhanced, scope, recentIds]);
  useEffect(() => { if (state === 'ready') onVisible?.(works); }, [state, onVisible, works]);
  const current = works.find(a => a.id === selected) || works[0];
  const stage = !enhanced && type === 'video' && view === 'stage';
  useEffect(() => {
    if (state === 'ready' && page > 1 && !data.data.length) setPage(page - 1);
  }, [data, page, state]);

  const change = async (asset: PGAsset, action: 'delete' | 'favorite' | 'cancel') => {
    if (busyId) return;
    const signal = getSessionSignal();
    setBusyId(asset.id);
    setError('');
    try {
      if (action === 'cancel') {
        const task = readMediaTask(await pgApi.cancelTask(asset.upstream_task_id, signal));
        if (task.status !== 'error') throw new Error();
        await pgApi.patchAssetRecord(asset.id, { status: 'error', error_message: t('media.cancelled') }, signal);
        forgetPendingTask(asset);
      } else if (action === 'favorite') {
        await pgApi.toggleFavorite(asset.id);
      } else {
        await pgApi.deleteAsset(asset.id);
        forgetPendingTask(asset);
        void refreshStorageStats();
      }
      void refreshAlbums();
      bumpAssetsVersion();
    } catch (e) {
      if (!wasCanceled(e)) setError(mediaError(e, t('media.actionFailed'), errorMappings));
    } finally {
      setBusyId(0);
    }
  };

  const controls = (asset: PGAsset) => {
    const busy = busyId === asset.id;
    const pending = asset.status === 'pending' && !!asset.upstream_task_id;
    return <div className="pgm-actions">
      {pending ? <Popconfirm title={t('media.cancelTask')} okText={t('media.confirm')} cancelText={t('media.keep')} onConfirm={() => change(asset, 'cancel')}>
        <Button type="text" size="small" loading={busy}>{t('media.stop')}</Button>
      </Popconfirm> : <>
        {asset.status === 'done' && onCompare && <Button type="text" size="small" onClick={() => onCompare(asset)}>{t('media.compare')}</Button>}
        {asset.status === 'done' && <Button size="small" type="text" loading={busy} aria-pressed={!!asset.is_favorite}
          aria-label={t('media.favorite')} icon={asset.is_favorite ? <HeartFilled /> : <HeartOutlined />} onClick={() => change(asset, 'favorite')} />}
        <Popconfirm title={t('media.confirmDelete')} okText={t('media.delete')} cancelText={t('media.keep')} onConfirm={() => change(asset, 'delete')}>
          <Button size="small" type="text" loading={busy} aria-label={t('media.delete')} icon={<DeleteOutlined />} />
        </Popconfirm>
      </>}
    </div>;
  };

  return <section className="pg26-studio-stage pgm-stage">
    <div className="pgm-stage-bar">
      {type === 'image' ? <Select aria-label={t('media.history')} value={scope} onChange={next => { setScope(next); setPage(1); }}
        options={['work', 'session', 'upload', 'favorites'].map(value => ({ value, label: t('media.' + value) }))} />
        : type === 'video' && !enhanced ? <Radio.Group optionType="button" value={view} onChange={e => setView(e.target.value)}
          options={['stage', 'gallery'].map(value => ({ value, label: t('media.' + value) }))} />
          : <h2>{t('media.history')}</h2>}
      <Button aria-label={t('media.refresh')} type="text" icon={<ReloadOutlined />} loading={state === 'loading'} onClick={refresh} />
    </div>
    <div className="pgm-scroll">
      {children}
      {error && <p className="pgm-warning" role="alert">{error}</p>}
      {state === 'error' && <div role="alert" className="pgm-warning">{t('media.loadFailed')} <Button size="small" onClick={refresh}>{t('media.retry')}</Button></div>}
      {state === 'loading' && !current && <Spin />}
      {!current && !hasPreview && state === 'ready' && <div className="pgm-empty">
        <h3>{t('media.empty')}</h3><span>{scope === 'work' && !enhanced ? t('media.emptyHint') : t('media.noItems')}</span>
      </div>}
      {stage && current && <div className="pgm-focus">
        {current.status === 'done' ? <Media type={type} src={current.file_url} /> :
          <span>{current.status === 'error' ? mediaError(current.error_message, t('media.noResult'), errorMappings) : t('media.generating')}</span>}
        <div className="pgm-row"><Button size="small" disabled={current.status !== 'done'} onClick={() => setPreview(current)}>{t('media.details')}</Button>
          <span>{[current.model_name, current.resolution, mediaRatio(current.aspect_ratio)].filter(Boolean).join(' · ')}</span></div>
        {temporaryWork(current) && <div className="pg26-lib-note">{t('media.temporaryLink')}</div>}
      </div>}
      <div className={'pgm-works' + (type === 'audio' ? ' pgm-audio-list' : '')}>
        {works.map(a => <article key={a.id} className="pgm-work" data-current={stage && current?.id === a.id}>
          <button type="button" className="pgm-preview" disabled={!stage && a.status !== 'done'}
            aria-label={a.file_name || a.model_name || t('media.details')} onClick={() => stage ? setSelected(a.id) : setPreview(a)}>
            {type !== 'audio' && <AssetThumb asset={a} />}
            <span>{a.prompt || a.model_name || a.file_name}</span>
          </button>
          {type === 'audio' && a.file_url && <Media type="audio" src={a.file_url} />}
          {type === 'audio' && temporaryWork(a) && <span className="pg26-lib-note">{t('media.temporaryLink')}</span>}
          {a.status === 'error' && <p className="pgm-warning">{mediaError(a.error_message, t('media.noResult'), errorMappings)}</p>}
          <div className="pgm-row">
            <time>{new Date(a.created_at).toLocaleDateString(i18n.language, { month: 'short', day: 'numeric' })}</time>
            {controls(a)}
          </div>
        </article>)}
      </div>
      {data.total > size && <div className="pgm-row pgm-pagination">
        <Button size="small" disabled={page <= 1} onClick={() => setPage(page - 1)}>{t('media.prev')}</Button>
        <span>{page} / {Math.ceil(data.total / size)}</span>
        <Button size="small" disabled={page * size >= data.total} onClick={() => setPage(page + 1)}>{t('media.next')}</Button>
      </div>}
    </div>
    <MediaPreviewModal asset={preview} onClose={() => setPreview(null)} onReuse={onReuse} />
  </section>;
}
