import React, { useCallback, useEffect, useState } from 'react';
import { App, Button, Dropdown, Input, Popconfirm, Segmented, Select, Slider, Upload } from 'antd';
import {
  AppstoreOutlined, BarsOutlined, CheckOutlined, DeleteOutlined, FolderAddOutlined,
  HeartFilled, HeartOutlined, MinusCircleOutlined, SearchOutlined, TableOutlined, UploadOutlined,
} from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAsset, type PGMediaType } from '../services/pg2026Api';
import AssetPickerModal from '../components/AssetPickerModal';
import MediaPreviewModal from '../components/MediaPreviewModal';
import { PageEnd, useAction, useLibraryPage, useUploads } from '../library/hooks';
import { AssetThumb } from '../library/Media';

interface AssetsViewProps {
  mode: 'work' | 'upload' | 'favorites' | 'album';
  albumId?: number;
  albumName?: string;
}

const filters = ['all', 'image', 'video', 'audio'] as const;
const sorts = ['recent', 'oldest', 'name'] as const;
const layouts = [
  { value: 'grid', icon: <AppstoreOutlined /> },
  { value: 'normal', icon: <TableOutlined /> },
  { value: 'list', icon: <BarsOutlined /> },
] as const;

const AssetsView: React.FC<AssetsViewProps> = ({ mode, albumId, albumName }) => {
  const { t, i18n } = useTranslation('studio');
  const { message } = App.useApp();
  const { albums, assetsVersion, bumpAssetsVersion, refreshAlbums, refreshStorageStats, prefs, updatePrefs, forgetPendingTask } = usePlayground2026();
  const { busy, run } = useAction();
  const [filter, setFilter] = useState<'all' | PGMediaType>('all');
  const [search, setSearch] = useState('');
  const [sort, setSort] = useState<typeof sorts[number]>('recent');
  const [zoom, setZoom] = useState<number | null>(null);
  // Do not clear a batch selection when a background generation finishes.
  const [selectionVersion, setSelectionVersion] = useState<number | null>(null);
  const editing = selectionVersion !== null;
  const visibleVersion = selectionVersion ?? assetsVersion;
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [picking, setPicking] = useState(false);
  const [preview, setPreview] = useState<PGAsset | null>(null);
  const [favorites, setFavorites] = useState<Map<number, boolean>>(new Map());
  const layout = prefs.view_mode || 'grid';
  const scale = zoom ?? Math.max(60, Math.min(150, Number(prefs.zoom) || 100));
  const customAlbums = albums.filter(a => !a.is_system && a.id !== albumId);
  const { progress, storageConfigured, uploadProps } = useUploads('all', uploaded => {
    setSearch('');
    setFilter('all');
    setSort('recent');
    message.success(t('library.uploaded', { number: uploaded.length }));
  });

  const load = useCallback((page: number, signal: AbortSignal) => pgApi.listAssets({
    source: mode === 'album' ? 'all' : mode,
    album_id: mode === 'album' ? albumId : undefined,
    media_type: filter === 'all' ? undefined : filter,
    q: search.trim() || undefined, sort, page, per_page: 40,
  }, signal), [mode, albumId, filter, search, sort, visibleVersion]);
  const result = useLibraryPage(load);
  useEffect(() => {
    setSelected(new Set());
    setFavorites(new Map());
  }, [load]);

  const toggle = (asset: PGAsset) => {
    if (!editing) {
      setPreview({ ...asset, is_favorite: favorites.get(asset.id) ?? asset.is_favorite });
      return;
    }
    const next = new Set(selected);
    if (next.has(asset.id)) next.delete(asset.id);
    else next.add(asset.id);
    setSelected(next);
  };

  const toggleFavorite = (id: number) => run(async () => {
    const res = await pgApi.toggleFavorite(id);
    setFavorites(prev => new Map(prev).set(id, res.is_favorite));
    void refreshAlbums();
    if (mode === 'favorites') bumpAssetsVersion();
  });

  const batch = (action: 'delete' | 'remove' | 'add', id?: number) => run(async () => {
    const ids = [...selected];
    if (!ids.length) return;
    try {
      if (action === 'delete') {
        const response = await pgApi.batchDeleteAssets(ids);
        if (response.deleted !== ids.length) message.warning(t('library.partialDelete', { number: response.deleted }));
        if (response.deleted === ids.length) {
          for (const asset of result.items) if (selected.has(asset.id)) forgetPendingTask(asset);
        }
        void refreshStorageStats();
      } else if (action === 'remove' && albumId) {
        for (const assetId of ids) await pgApi.removeAlbumItem(albumId, assetId);
      } else if (action === 'add' && id) {
        await pgApi.addAlbumItems(id, ids);
        message.success(t('library.added'));
      }
    } finally {
      setSelectionVersion(null);
      // Item removal may have succeeded only partially. Reconcile with the server.
      void refreshAlbums();
      bumpAssetsVersion();
    }
  });

  return (
    <section className="pg26-lib">
      <header className="pg26-lib-head">
        <h2>{albumName || t('library.' + mode)} <small>{result.total.toLocaleString(i18n.language)}</small></h2>
        <div className="pg26-lib-actions">
          {mode === 'album' && !editing && (
            <Button type="primary" icon={<FolderAddOutlined />} onClick={() => setPicking(true)}>
              {t('library.addFiles')}
            </Button>
          )}
          {mode === 'upload' && !editing && (
            <Upload {...uploadProps} multiple>
              <Button type="primary" disabled={!storageConfigured} loading={!!progress}
                icon={<UploadOutlined />}>{progress || t('library.uploadFiles')}</Button>
            </Upload>
          )}
          {editing && (
            <>
              <Button disabled={busy || !result.items.length} onClick={() =>
                setSelected(selected.size === result.items.length ? new Set() : new Set(result.items.map(a => a.id)))}>
                {selected.size === result.items.length && result.items.length ? t('library.clear') : t('library.selectShown')}
              </Button>
              {!!customAlbums.length && (
                <Dropdown disabled={!selected.size || busy} trigger={['click']} menu={{
                  items: customAlbums.map(a => ({ key: String(a.id), label: a.name, onClick: () => void batch('add', a.id) })),
                }}>
                  <Button icon={<FolderAddOutlined />} disabled={!selected.size || busy}>{t('library.addAlbum')}</Button>
                </Dropdown>
              )}
              {mode === 'album' && (
                <Button icon={<MinusCircleOutlined />} disabled={!selected.size || busy} onClick={() => batch('remove')}>
                  {t('library.removeAlbum')}
                </Button>
              )}
              <Popconfirm title={t('library.deleteAssets', { number: selected.size })}
                description={result.items.some(a => selected.has(a.id) && a.status === 'pending') ? t('library.stopHint') : undefined}
                onConfirm={() => batch('delete')} okButtonProps={{ danger: true }}
                okText={t('library.delete')} cancelText={t('library.cancel')}>
                <Button danger icon={<DeleteOutlined />} disabled={!selected.size || busy}>
                  {t('library.delete')} ({selected.size})
                </Button>
              </Popconfirm>
            </>
          )}
          <Button disabled={busy || !!progress || (!editing && !result.items.length)}
            onClick={() => { setSelectionVersion(editing ? null : assetsVersion); setSelected(new Set()); }}>
            {editing ? t('library.done') : t('library.select')}
          </Button>
        </div>
      </header>
      {mode === 'upload' && !storageConfigured && <div className="pg26-lib-note">{t('library.storageOff')}</div>}
      <div className="pg26-lib-tools">
        <div className="pg26-lib-filters">
          {filters.map(value => (
            <button key={value} type="button" aria-pressed={filter === value}
              onClick={() => setFilter(value)}>{t('library.' + value)}</button>
          ))}
        </div>
        <Input value={search} prefix={<SearchOutlined />} placeholder={t('library.search')} allowClear
          onChange={e => setSearch(e.target.value)} />
        <Select className="pg26-lib-source" value={sort} onChange={setSort} aria-label={t('library.sort')}
          options={sorts.map(value => ({ value, label: t('library.' + value) }))} />
        {layout !== 'list' && (
          <Slider className="pg26-lib-scale" min={60} max={150} step={5} value={scale}
            aria-label={t('library.scale')} onChange={setZoom}
            onChangeComplete={value => { void updatePrefs({ zoom: value }); setZoom(null); }} />
        )}
        <Segmented value={layout} options={layouts.map(option => ({
          ...option, title: t('library.' + option.value),
        }))} onChange={value => void updatePrefs({ view_mode: value })} />
      </div>
      <div className="pg26-lib-scroll" key={mode + filter + sort + search}>
        <div className={'pg26-lib-grid pg26-lib-' + layout}
          style={{ '--lib-size': Math.round(205 * scale / 100) + 'px' } as React.CSSProperties}>
          {result.items.map(asset => {
            const favorite = favorites.get(asset.id) ?? asset.is_favorite;
            return (
              <article className="pg26-lib-row" key={asset.id}>
                <button type="button" className="pg26-lib-choice" onClick={() => toggle(asset)}
                  disabled={busy} aria-pressed={editing ? selected.has(asset.id) : undefined}>
                  <AssetThumb asset={asset} />
                  <span className="pg26-lib-caption">
                    <span className="pg26-lib-truncate">{asset.file_name || asset.prompt || '#' + asset.id}</span>
                    {layout !== 'grid' && (
                      <small className="pg26-lib-truncate">
                        {t('library.' + asset.media_type)} · {asset.model_name || t('library.' + asset.source_type)}
                      </small>
                    )}
                  </span>
                  {editing && <span className="pg26-lib-check">{selected.has(asset.id) && <CheckOutlined />}</span>}
                </button>
                {!editing && (
                  <button type="button" className="pg26-lib-fav" onClick={() => toggleFavorite(asset.id)}
                    disabled={busy} aria-label={favorite ? t('library.unfavorite') : t('library.favorite')} aria-pressed={!!favorite}>
                    {favorite ? <HeartFilled /> : <HeartOutlined />}
                  </button>
                )}
              </article>
            );
          })}
        </div>
        <PageEnd {...result} empty={!result.items.length} />
      </div>
      {albumId && <AssetPickerModal open={picking} excludeAlbumId={albumId} maxSelect={100}
        title={t('library.addTo', { name: albumName })} onClose={() => setPicking(false)}
        onConfirm={async assets => {
          const { added } = await pgApi.addAlbumItems(albumId, assets.map(a => a.id));
          setSearch('');
          setFilter('all');
          setSort('recent');
          bumpAssetsVersion();
          void refreshAlbums();
          if (added === assets.length) message.success(t('library.added'));
          else message.info(t('library.addedFiles', { number: added }));
        }} />}
      <MediaPreviewModal asset={preview} onClose={() => setPreview(null)} />
    </section>
  );
};

export default AssetsView;
