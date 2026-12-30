import { useState } from 'react';
import { Button } from 'antd';
import { CloseOutlined, PlusOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import AssetPickerModal from '../components/AssetPickerModal';
import { AssetThumb } from '../library/Media';
import type { PGAsset, PGMediaType } from '../services/pg2026Api';
import { isRelayContentUrl } from '../services/mediaResults';

export function References({ label, assets, onChange, limit, type, onInsert, disabled }: {
  label: string;
  assets: PGAsset[];
  onChange: (assets: PGAsset[]) => void;
  limit: number;
  type: PGMediaType | 'all';
  onInsert?: (index: number) => void;
  disabled?: boolean;
}) {
  const { t } = useTranslation('studio');
  const [open, setOpen] = useState(false);
  const [unavailable, setUnavailable] = useState(false);
  const multiple = limit > 1;
  return <div className="pgm-stack pgm-references">
    <div className="pgm-row">
      <span>{label}</span>
      {(!multiple || assets.length < limit) && <Button size="small" type="text" aria-label={label + ' · ' + t('media.add')}
        icon={<PlusOutlined />} disabled={disabled} onClick={() => setOpen(true)}>
        {assets.length && !multiple ? t('media.replace') : t('media.add')}
      </Button>}
    </div>
    {assets.length > 0 && <div className="pgm-thumbs">
      {assets.map((asset, index) => <div className="pgm-thumb" key={asset.id}>
        <AssetThumb asset={asset} />
        {onInsert && <button type="button" className="pgm-number" disabled={disabled} onClick={() => onInsert(index)}
          aria-label={t('media.insertRef', { number: index + 1 })}>@{index + 1}</button>}
        <button type="button" className="pgm-remove" aria-label={t('media.remove') + ' · ' + (asset.file_name || index + 1)} disabled={disabled}
          onClick={() => onChange(assets.filter(a => a.id !== asset.id))}><CloseOutlined /></button>
      </div>)}
    </div>}
    {unavailable && <p className="pgm-warning" role="alert">{t('media.privateReference')}</p>}
    <AssetPickerModal open={open} onClose={() => setOpen(false)} mediaFilter={type} multiple={multiple}
      maxSelect={multiple ? limit - assets.length : 1} onConfirm={selected => {
        const allowed = selected.filter(a => a.file_url && !isRelayContentUrl(a.file_url));
        setUnavailable(allowed.length !== selected.length);
        const next = multiple ? [...assets, ...allowed.filter(a => !assets.some(b => b.id === a.id))] : allowed;
        if (next.length) onChange(next.slice(0, limit));
        setOpen(false);
      }} />
  </div>;
}
