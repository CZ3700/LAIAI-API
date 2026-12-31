import React, { useEffect, useState } from 'react';
import { App, Button, Dropdown, Modal, Popconfirm } from 'antd';
import {
  CheckOutlined, CopyOutlined, DeleteOutlined, DownloadOutlined, FolderOpenOutlined,
  HeartFilled, HeartOutlined, ReloadOutlined, VideoCameraOutlined,
} from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { pgApi, type PGAlbum, type PGAsset } from '../services/pg2026Api';
import { usePlayground2026 } from '../context/Playground2026Context';
import { isRelayContentUrl, mediaError, mediaRatio } from '../services/mediaResults';
import { persistOutput, temporaryWork } from '../services/taskSettlement';
import { useMediaSource } from '../media/useMediaUrl';
import { useTaskOutputs } from '../library/useTaskOutputs';
import { MediaContent } from '../library/Media';
import { useAction } from '../library/hooks';
import { flushStudioDraft } from '../workflows/draftWriter';

interface MediaPreviewModalProps {
  asset: PGAsset | null;
  onClose: () => void;
  onChanged?: () => void;
  allowDelete?: boolean;
  onReuse?: (asset: PGAsset) => void;
}

function Preview({ asset: initial, onClose, onChanged, onReuse, allowDelete = true }: MediaPreviewModalProps & { asset: PGAsset }) {
  const { t, i18n } = useTranslation('studio');
  const { message } = App.useApp();
  const {
    albums, refreshAlbums, openTool, refreshStorageStats, bumpAssetsVersion, navModules,
    modelsByType, forgetPendingTask, errorMappings, assetsVersion, storageConfigured, getSessionSignal,
  } = usePlayground2026();
  const [asset, setAsset] = useState(initial);
  const [copyError, setCopyError] = useState('');
  // A task may finish while the preview remains open. The session owns
  // polling, so only refresh its asset when the shared library changes.
  useEffect(() => {
    if (asset.status !== 'pending') return;
    const controller = new AbortController();
    void pgApi.listAssets({ asset_id: asset.id, per_page: 1 }, controller.signal).then(({ data }) => {
      if (!controller.signal.aborted && data?.[0]?.id === asset.id) setAsset(data[0]);
    }).catch(() => {
      if (!controller.signal.aborted) message.warning(t('library.loadFailed'));
    });
    return () => controller.abort();
  }, [asset.id, asset.status, assetsVersion, message, t]);
  const { busy, run } = useAction();
  const [favorite, setFavorite] = useState(asset.is_favorite);
  const [memberships, setMemberships] = useState(() => new Set(asset.album_ids || []));
  const customAlbums = albums.filter(album => !album.is_system);
  const output = useTaskOutputs(asset);
  const { current } = output;
  const source = useMediaSource(current.file_url);
  const { src } = source;
  const canUseFrame = asset.media_type === 'image' && asset.status === 'done' && !!src
    && !isRelayContentUrl(asset.file_url) && navModules.some(m => m.id === 'video' && m.enabled)
    && modelsByType('video').some(m => m.scheme_id !== 'video_enhance' && m.max_reference_images !== 0);

  const changed = () => {
    void refreshAlbums();
    bumpAssetsVersion();
    onChanged?.();
  };

  // Secondary frames belong to the task. Only its primary work has an asset
  // record we can update without replacing the user's selected output.
  const primary = current === asset;
  const temporary = temporaryWork(current);
  const saveCopy = () => run(async () => {
    setCopyError('');
    const signal = getSessionSignal();
    try {
      const result = await persistOutput(pgApi, asset, asset.file_url, signal);
      if (signal.aborted) return;
      if (!result.asset?.object_key) {
        setCopyError(result.reason === 'quota_exceeded' ? 'storageQuota' :
          result.reason === 'storage_not_configured' ? 'temporaryNoStorage' : 'saveFailed');
        return;
      }
      setAsset(result.asset);
      void refreshStorageStats();
      changed();
    } catch (error) {
      if (!signal.aborted) throw error;
    }
  });

  const favoriteAction = () => run(async () => {
    const response = await pgApi.toggleFavorite(asset.id);
    setFavorite(response.is_favorite);
    changed();
  });

  const albumAction = (album: PGAlbum) => run(async () => {
    const next = new Set(memberships);
    if (next.has(album.id)) {
      await pgApi.removeAlbumItem(album.id, asset.id);
      next.delete(album.id);
    } else {
      await pgApi.addAlbumItems(album.id, [asset.id]);
      next.add(album.id);
    }
    setMemberships(next);
    changed();
  });

  const deleteAction = () => run(async () => {
    await pgApi.deleteAsset(asset.id);
    forgetPendingTask(asset);
    void refreshStorageStats();
    changed();
    onClose();
  });

  const copyPrompt = async () => {
    try {
      await navigator.clipboard.writeText(asset.prompt);
      message.success(t('library.copied'));
    } catch {
      message.error(t('library.copyFailed'));
    }
  };

  const sendToVideo = () => run(async () => {
    if (!await flushStudioDraft()) return;
    onClose();
    openTool('/playground-2026/videos', {
      prompt: asset.prompt || '', videoMode: 'image2video', firstFrame: asset, referenceUrls: [asset.file_url],
    });
  });

  const metadata = [
    current.model_name || t('library.' + current.source_type),
    mediaRatio(current.aspect_ratio), current.resolution,
    current.width && current.height ? `${current.width} × ${current.height}` : '',
    current.duration_seconds ? `${current.duration_seconds}s` : '',
    current.file_size ? new Intl.NumberFormat(i18n.language, { style: 'unit', unit: 'megabyte', maximumFractionDigits: 2 }).format(current.file_size / 1e6) : '',
    current.created_at ? new Date(current.created_at).toLocaleString(i18n.language) : '',
  ].filter(Boolean);

  return (
    <Modal rootClassName="pg26-theme-scope" open width={840} title={<span className="pg26-lib-truncate">{asset.file_name || asset.model_name || t('library.preview')}</span>}
      onCancel={() => { if (!busy) onClose(); }} closable={!busy} footer={null}>
      <div className="pg26-lib-preview">
        <div className="pg26-lib-stage">
          {asset.status === 'pending' || asset.status === 'error'
            ? <div role="status">{mediaError(asset.error_message, t('library.' + asset.status), errorMappings)}</div>
            : source.pending ? <span role="status">{t('library.loadingMedia')}</span>
            : source.failed ? <Button onClick={source.retry}>{t('library.retry')}</Button>
            : <MediaContent src={src} type={current.media_type} label={asset.prompt || current.file_name} />}
        </div>
        {output.outputs.length > 1 && (
          <div className="pg26-lib-outputs" role="group" aria-label={t('library.output')}>
            {output.outputs.map(item => <button type="button" key={item.ordinal}
              onClick={() => output.select(item.ordinal)} aria-pressed={item.ordinal === output.ordinal}>
              {item.kind === 'last_frame' ? t('media.lastFrame') : t('library.' + item.kind)}
              {output.outputs.filter(a => a.kind === item.kind).length > 1 && ' ' + item.ordinal}
            </button>)}
          </div>
        )}
        {output.failed && <div role="status" className="pg26-lib-note">
          {t('library.moreOutputsFail')} <Button type="link" onClick={output.retry}>{t('library.retry')}</Button>
        </div>}
        <div className="pg26-lib-note">{metadata.join(' · ')}</div>
        {temporary && <div className="pg26-lib-copy" role="status">
          <span>{primary && copyError ? t('media.' + copyError) :
            t(storageConfigured ? 'media.temporaryLink' : 'media.temporaryNoStorage')}</span>
          {primary && storageConfigured && copyError !== 'temporaryNoStorage' &&
            <Button size="small" disabled={busy} onClick={saveCopy}>{t('media.retrySave')}</Button>}
        </div>}
        {asset.prompt && (
          <div className="pg26-lib-prompt">
            <span>{asset.prompt}</span>
            <Button type="text" icon={<CopyOutlined />} onClick={copyPrompt} aria-label={t('library.copy')} />
          </div>
        )}
        <div className="pg26-lib-actions">
          <Button disabled={busy} onClick={favoriteAction} aria-pressed={!!favorite}
            icon={favorite ? <HeartFilled className="pg26-lib-accent" /> : <HeartOutlined />}>
            {favorite ? t('library.favorited') : t('library.favorite')}
          </Button>
          {!!customAlbums.length && (
            <Dropdown trigger={['click']} disabled={busy} menu={{
              items: customAlbums.map(album => ({
                key: String(album.id), icon: memberships.has(album.id) ? <CheckOutlined /> : undefined,
                label: t(memberships.has(album.id) ? 'library.removeFrom' : 'library.addTo', { name: album.name }),
                onClick: () => void albumAction(album),
              })),
            }}>
              <Button disabled={busy} icon={<FolderOpenOutlined />}>{t('library.album')}</Button>
            </Dropdown>
          )}
          {canUseFrame && <Button disabled={busy} icon={<VideoCameraOutlined />} onClick={sendToVideo}>{t('library.sendFrame')}</Button>}
          {onReuse && <Button disabled={busy} icon={<ReloadOutlined />} onClick={() => { onReuse(asset); onClose(); }}>{t('library.reuse')}</Button>}
          {src && asset.status === 'done' && (
            <Button icon={<DownloadOutlined />} href={src} target="_blank" rel="noopener noreferrer"
              download={current.file_name || 'laiai-' + asset.id}>{t('library.download')}</Button>
          )}
          {allowDelete && <Popconfirm title={t('library.deleteAssets', { number: 1 })} okText={t('library.delete')}
            description={asset.status === 'pending' ? t('library.stopHint') : undefined}
            cancelText={t('library.cancel')} onConfirm={deleteAction} okButtonProps={{ danger: true }}>
            <Button disabled={busy} danger icon={<DeleteOutlined />}>{t('library.delete')}</Button>
          </Popconfirm>}
        </div>
      </div>
    </Modal>
  );
}

const MediaPreviewModal: React.FC<MediaPreviewModalProps> = props =>
  props.asset ? <Preview key={props.asset.id} {...props} asset={props.asset} /> : null;

export default MediaPreviewModal;
