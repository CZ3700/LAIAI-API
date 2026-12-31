import { ClockCircleOutlined, LoadingOutlined, PictureOutlined, PlayCircleOutlined, SoundOutlined } from '@ant-design/icons';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useMediaSource, useMediaUrl } from '../media/useMediaUrl';
import { isRelayContentUrl, safeMediaUrl } from '../services/mediaResults';
import type { PGAsset, PGMediaType } from '../services/pg2026Api';
import { temporaryWork } from '../services/taskSettlement';
import './library.css';

export function AssetThumb({ asset }: { asset: PGAsset }) {
  const { t } = useTranslation('studio');
  const [broken, setBroken] = useState('');
  const thumbnail = asset.thumbnail_url || (asset.media_type === 'image' ? asset.file_url : '');
  // Do not fetch an entire protected video just to fill its grid thumbnail.
  const src = useMediaUrl(thumbnail);
  const icon = asset.media_type === 'audio' ? <SoundOutlined /> :
    asset.media_type === 'video' ? <PlayCircleOutlined /> : <PictureOutlined />;
  const video = asset.media_type === 'video' && !thumbnail && !isRelayContentUrl(asset.file_url)
    ? safeMediaUrl(asset.file_url) : '';
  return (
    <span className="pg26-lib-thumb">
      {src && broken !== src
        ? <img src={src} loading="lazy" alt="" onError={() => setBroken(src)} />
        : video && broken !== video
          ? <video src={video} muted preload="metadata" playsInline onError={() => setBroken(video)} />
          : icon}
      {asset.status === 'pending' || asset.status === 'error' ? (
        <span className="pg26-lib-status" data-status={asset.status}>
          {asset.status === 'pending' && <LoadingOutlined />} {t('library.' + asset.status)}
        </span>
      ) : temporaryWork(asset) ? (
        <span className="pg26-lib-status" title={t('media.temporaryLink')}>
          <ClockCircleOutlined aria-label={t('media.temporaryLink')} />
        </span>
      ) : null}
    </span>
  );
}

interface MediaProps {
  type: PGMediaType;
  src: string;
  label?: string;
}

export function MediaContent({ type, src, label }: MediaProps) {
  const { t } = useTranslation('studio');
  const [broken, setBroken] = useState('');
  if (!src || broken === src) return <span role="status">{t('library.mediaUnavailable')}</span>;
  const fail = () => setBroken(src);
  if (type === 'video') return <video src={src} controls playsInline preload="metadata" onError={fail} />;
  if (type === 'audio') return <audio src={src} controls preload="metadata" onError={fail} />;
  return <img src={src} alt={label || t('library.image')} onError={fail} />;
}

export function Media({ type, src, label }: MediaProps) {
  const { t } = useTranslation('studio');
  const source = useMediaSource(src);
  if (source.pending) return <span role="status">{t('library.loadingMedia')}</span>;
  return <MediaContent type={type} src={source.src} label={label} />;
}
