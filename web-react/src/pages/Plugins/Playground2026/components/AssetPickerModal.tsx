import React, { useCallback, useState } from 'react';
import { App, Button, Input, Modal, Select, Upload } from 'antd';
import { CheckOutlined, CloseOutlined, CloudUploadOutlined, SearchOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { pgApi, type PGAsset, type PGMediaType } from '../services/pg2026Api';
import { usePlayground2026 } from '../context/Playground2026Context';
import { PageEnd, useAction, useLibraryPage, useUploads } from '../library/hooks';
import { addSelection } from '../library/libraryModel';
import { AssetThumb } from '../library/Media';

interface AssetPickerModalProps {
  open: boolean;
  onClose: () => void;
  onConfirm: (assets: PGAsset[]) => void | Promise<void>;
  mediaFilter?: PGMediaType | 'all';
  multiple?: boolean;
  maxSelect?: number;
  title?: string;
  excludeAlbumId?: number;
}

function Picker({
  onClose, onConfirm, mediaFilter = 'all', multiple = true, maxSelect = 9, title, excludeAlbumId,
}: AssetPickerModalProps) {
  const { t } = useTranslation('studio');
  const { message } = App.useApp();
  const { albums, assetsVersion } = usePlayground2026();
  const { busy, run } = useAction();
  const [source, setSource] = useState<'all' | 'upload' | 'work' | 'favorites' | number>('all');
  const [search, setSearch] = useState('');
  const [selected, setSelected] = useState<Map<number, PGAsset>>(() => new Map());
  const limit = Math.max(0, multiple ? maxSelect : Math.min(maxSelect, 1));
  const { progress, storageConfigured, uploadProps } = useUploads(mediaFilter, created => {
    setSelected(prev => addSelection(prev, created, multiple, limit));
    setSource('upload');
    setSearch('');
  }, multiple ? limit - selected.size : limit);

  const load = useCallback((page: number, signal: AbortSignal) => pgApi.listAssets({
    source: typeof source === 'number' ? 'all' : source,
    album_id: typeof source === 'number' ? source : undefined,
    status: 'done', media_type: mediaFilter === 'all' ? undefined : mediaFilter,
    q: search.trim() || undefined, page, per_page: 30,
  }, signal), [source, mediaFilter, search, assetsVersion]);
  const result = useLibraryPage(load);
  const visible = result.items.filter(a => a.status === 'done' && a.file_url && (!excludeAlbumId || !a.album_ids?.includes(excludeAlbumId)));
  const locked = !!progress || busy;

  const toggle = (asset: PGAsset) => {
    if (selected.has(asset.id)) {
      const next = new Map(selected);
      next.delete(asset.id);
      setSelected(next);
    } else if (!limit || (multiple && selected.size >= limit)) {
      message.warning(t('library.maxSelect', { number: limit }));
    } else {
      setSelected(addSelection(selected, [asset], multiple, limit));
    }
  };

  return (
    <Modal rootClassName="pg26-theme-scope"
      open width={740} title={title || t('library.pick')}
      closable={!locked} keyboard={!locked} onCancel={() => { if (!locked) onClose(); }}
      onOk={() => run(async () => { await onConfirm([...selected.values()]); onClose(); })}
      cancelButtonProps={{ disabled: locked }} cancelText={t('library.cancel')}
      okButtonProps={{ disabled: !!progress || !selected.size || selected.size > limit }} confirmLoading={busy}
      okText={t('library.confirmPick', { number: selected.size })}
    >
      <div className="pg26-lib-picker">
        <div className="pg26-lib-tools">
          <Select
            className="pg26-lib-source" disabled={locked} value={source} onChange={setSource} aria-label={t('library.source')}
            options={[
              ...['all', 'upload', 'work', 'favorites'].map(value => ({ value, label: t('library.' + value) })),
              ...albums.filter(a => !a.is_system && a.id !== excludeAlbumId).map(a => ({ value: a.id, label: a.name })),
            ]}
          />
          <Input prefix={<SearchOutlined />} disabled={locked} value={search} onChange={e => setSearch(e.target.value)}
            placeholder={t('library.search')} allowClear />
        </div>
        {storageConfigured ? (
          <Upload.Dragger {...uploadProps} multiple={multiple} disabled={locked || !limit}>
            <CloudUploadOutlined /> {progress || t('library.drop')}
          </Upload.Dragger>
        ) : <div className="pg26-lib-note">{t('library.storageOff')}</div>}
        {!!selected.size && (
          <div className="pg26-lib-chips">
            {[...selected.values()].map(asset => (
              <button key={asset.id} type="button" disabled={locked} onClick={() => toggle(asset)}>
                <span>{asset.file_name || asset.prompt || '#' + asset.id}</span><CloseOutlined />
              </button>
            ))}
          </div>
        )}
        <div className="pg26-lib-scroll" key={String(source) + search}>
          <div className="pg26-lib-grid">
            {visible.map(asset => (
              <button type="button" key={asset.id} className="pg26-lib-choice" disabled={locked}
                onClick={() => toggle(asset)} aria-pressed={selected.has(asset.id)}>
                <AssetThumb asset={asset} />
                <span className="pg26-lib-truncate">{asset.file_name || asset.prompt || '#' + asset.id}</span>
                {selected.has(asset.id) && <span className="pg26-lib-check"><CheckOutlined /></span>}
              </button>
            ))}
          </div>
          <PageEnd {...result} empty={!visible.length} />
        </div>
      </div>
    </Modal>
  );
}

// A picker session owns its selection. Changing folders or completing an
// upload must never discard frames, while reopening starts with an empty set.
const AssetPickerModal: React.FC<AssetPickerModalProps> = props =>
  props.open ? <Picker key={props.mediaFilter} {...props} /> : null;

export default AssetPickerModal;
