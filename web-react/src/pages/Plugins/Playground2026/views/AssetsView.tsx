import React, { useCallback, useEffect, useState } from 'react';
import { App, Button, Checkbox, Dropdown, Empty, Input, Segmented, Select, Slider, Space, Spin, Tag, Upload } from 'antd';
import {
  AppstoreOutlined,
  BarsOutlined,
  DeleteOutlined,
  FolderAddOutlined,
  HeartFilled,
  HeartOutlined,
  PlayCircleOutlined,
  SearchOutlined,
  SoundOutlined,
  TableOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAsset, type PGMediaType } from '../services/pg2026Api';
import MediaPreviewModal from '../components/MediaPreviewModal';

interface AssetsViewProps {
  mode: 'work' | 'upload' | 'favorites' | 'album';
  albumId?: number;
  albumName?: string;
}

const META_MAP = {
  work: { title: '作品', desc: '生成产生的图片、视频与音频作品。' },
  upload: { title: '资产素材库', desc: '手动上传的图片、视频与音频素材。' },
  favorites: { title: '收藏夹', desc: '收藏的图片、视频与音频资源。' },
  album: { title: '自定义分类', desc: '当前分类内的精选资产。' },
};

const AssetsView: React.FC<AssetsViewProps> = ({ mode, albumId, albumName }) => {
  const { message } = App.useApp();
  const { albums, assetsVersion, bumpAssetsVersion, refreshAlbums, refreshStorageStats } = usePlayground2026();

  const [mediaFilter, setMediaFilter] = useState<'all' | PGMediaType>('all');
  const [search, setSearch] = useState('');
  const [sortBy, setSortBy] = useState<'recent' | 'oldest' | 'name'>('recent');
  const [viewMode, setViewMode] = useState<'grid' | 'normal' | 'list'>('grid');
  const [zoomPct, setZoomPct] = useState(100);
  const [editMode, setEditMode] = useState(false);
  const [selectedIds, setSelectedIds] = useState<Set<number>>(new Set());
  const [items, setItems] = useState<PGAsset[]>([]);
  const [loading, setLoading] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [preview, setPreview] = useState<PGAsset | null>(null);

  const loadAssets = useCallback(async () => {
    setLoading(true);
    try {
      const res = await pgApi.listAssets({
        source: mode === 'album' ? 'all' : mode,
        album_id: mode === 'album' ? albumId : undefined,
        media_type: mediaFilter === 'all' ? undefined : mediaFilter,
        q: search.trim() || undefined,
        sort: sortBy,
        per_page: 80,
      });
      setItems(Array.isArray(res?.data) ? res.data : []);
    } catch {
      setItems([]);
    } finally {
      setLoading(false);
    }
  }, [mode, albumId, mediaFilter, search, sortBy]);

  useEffect(() => {
    setSelectedIds(new Set());
    void loadAssets();
  }, [loadAssets, assetsVersion]);

  const handleUpload = async (file: File) => {
    setUploading(true);
    try {
      await pgApi.uploadFile(file);
      message.success(`已上传 ${file.name}`);
      void refreshStorageStats();
      bumpAssetsVersion();
    } catch (e: any) {
      message.error(e?.response?.data?.error?.message || e?.message || '上传失败');
    } finally {
      setUploading(false);
    }
    return false;
  };

  const handleBatchDelete = async () => {
    if (selectedIds.size === 0) return;
    await pgApi.batchDeleteAssets(Array.from(selectedIds));
    message.success(`已删除 ${selectedIds.size} 项`);
    setSelectedIds(new Set());
    setEditMode(false);
    void refreshStorageStats();
    void refreshAlbums();
    bumpAssetsVersion();
  };

  const handleBatchAddToAlbum = async (targetAlbumId: number, name: string) => {
    if (selectedIds.size === 0) return;
    await pgApi.addAlbumItems(targetAlbumId, Array.from(selectedIds));
    message.success(`已加入分类「${name}」`);
    void refreshAlbums();
    setSelectedIds(new Set());
    setEditMode(false);
  };

  const toggleSelect = (id: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const customAlbums = albums.filter((a) => a.is_system !== 1);
  const cardMin = Math.round(210 * (zoomPct / 100));
  const meta = META_MAP[mode];

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
      {/* Header & Toolbar */}
      <div style={{ padding: '14px 18px 10px', borderBottom: '1px solid var(--pg-border)', display: 'flex', flexDirection: 'column', gap: 10 }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
          <div>
            <strong style={{ fontSize: 16 }}>{mode === 'album' ? albumName || meta.title : meta.title}</strong>
            <div style={{ fontSize: 12.5, opacity: 0.65 }}>{meta.desc}</div>
          </div>
          <Space wrap size={8}>
            {mode === 'upload' && (
              <Upload multiple showUploadList={false} accept="image/*,video/*,audio/*" beforeUpload={handleUpload}>
                <Button type="primary" icon={<UploadOutlined />} loading={uploading}>上传文件</Button>
              </Upload>
            )}
            {!editMode ? (
              <Button onClick={() => setEditMode(true)}>编辑</Button>
            ) : (
              <Space size={6}>
                <Button onClick={() => setSelectedIds(new Set(items.map((i) => i.id)))}>全选</Button>
                {customAlbums.length > 0 && (
                  <Dropdown
                    disabled={selectedIds.size === 0}
                    menu={{
                      items: customAlbums.map((a) => ({
                        key: String(a.id),
                        label: a.name,
                        onClick: () => handleBatchAddToAlbum(a.id, a.name),
                      })),
                    }}
                  >
                    <Button icon={<FolderAddOutlined />} disabled={selectedIds.size === 0}>加入分类</Button>
                  </Dropdown>
                )}
                <Button danger icon={<DeleteOutlined />} disabled={selectedIds.size === 0} onClick={handleBatchDelete}>
                  删除 ({selectedIds.size})
                </Button>
                <Button type="primary" onClick={() => { setEditMode(false); setSelectedIds(new Set()); }}>完成</Button>
              </Space>
            )}
          </Space>
        </div>

        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}>
          <Space wrap size={8}>
            <Segmented
              size="small"
              value={mediaFilter}
              onChange={(v) => setMediaFilter(v as any)}
              options={[
                { label: '全部', value: 'all' },
                { label: '图片', value: 'image' },
                { label: '视频', value: 'video' },
                { label: '音频', value: 'audio' },
              ]}
            />
            <Input
              size="small"
              prefix={<SearchOutlined />}
              placeholder="搜索..."
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              allowClear
              style={{ width: 180 }}
            />
          </Space>

          <Space wrap size={10}>
            <Select
              size="small"
              value={sortBy}
              onChange={setSortBy}
              style={{ width: 112 }}
              options={[
                { label: '最近修改', value: 'recent' },
                { label: '最早创建', value: 'oldest' },
                { label: '按名称', value: 'name' },
              ]}
            />
            {viewMode !== 'list' && (
              <Space size={6} style={{ width: 140 }}>
                <Slider min={60} max={150} value={zoomPct} onChange={setZoomPct} style={{ width: 92, margin: 0 }} />
                <span style={{ fontSize: 11.5, opacity: 0.7 }}>{zoomPct}%</span>
              </Space>
            )}
            <Segmented
              size="small"
              value={viewMode}
              onChange={(v) => setViewMode(v as any)}
              options={[
                { value: 'grid', icon: <AppstoreOutlined /> },
                { value: 'normal', icon: <TableOutlined /> },
                { value: 'list', icon: <BarsOutlined /> },
              ]}
            />
          </Space>
        </div>
      </div>

      {/* Content */}
      <div style={{ flex: 1, overflowY: 'auto', padding: 18 }}>
        {loading ? (
          <div style={{ display: 'flex', justifyContent: 'center', padding: 80 }}><Spin /></div>
        ) : items.length === 0 ? (
          <Empty description="暂无资产记录" style={{ marginTop: 90 }} />
        ) : viewMode === 'list' ? (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            {items.map((a) => (
              <div
                key={a.id}
                onClick={() => (editMode ? toggleSelect(a.id) : setPreview(a))}
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: 12,
                  padding: '8px 12px',
                  borderRadius: 10,
                  background: 'var(--pg-surface)',
                  border: selectedIds.has(a.id) ? '1px solid var(--pg-accent)' : '1px solid var(--pg-border)',
                  cursor: 'pointer',
                }}
              >
                {editMode && <Checkbox checked={selectedIds.has(a.id)} />}
                <div style={{ width: 42, height: 42, borderRadius: 6, overflow: 'hidden', background: 'var(--pg-surface-2)', display: 'flex', alignItems: 'center', justifyContent: 'center', flexShrink: 0 }}>
                  {a.media_type === 'image' && a.file_url && <img src={a.thumbnail_url || a.file_url} alt={a.file_name} style={{ width: '100%', height: '100%', objectFit: 'cover' }} />}
                  {a.media_type === 'video' && <PlayCircleOutlined />}
                  {a.media_type === 'audio' && <SoundOutlined />}
                </div>
                <div style={{ flex: 1, minWidth: 0 }}>
                  <div style={{ fontSize: 13.5, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{a.file_name || a.prompt || `资产 #${a.id}`}</div>
                  <div style={{ fontSize: 11.5, opacity: 0.65 }}>{a.model_name || a.source_type}</div>
                </div>
                <Tag style={{ margin: 0 }}>{a.media_type}</Tag>
                <button
                  className="pg26-icon-btn-sm"
                  onClick={async (e) => {
                    e.stopPropagation();
                    await pgApi.toggleFavorite(a.id);
                    await loadAssets();
                  }}
                >
                  {a.is_favorite ? <HeartFilled style={{ color: '#ef4444' }} /> : <HeartOutlined />}
                </button>
              </div>
            ))}
          </div>
        ) : (
          <div
            className="pg26-gallery"
            style={{ gridTemplateColumns: `repeat(auto-fill, minmax(${cardMin}px, 1fr))` }}
          >
            {items.map((a) => (
              <div
                key={a.id}
                className={`pg26-asset-card ${selectedIds.has(a.id) ? 'is-selected' : ''}`}
                onClick={() => (editMode ? toggleSelect(a.id) : setPreview(a))}
              >
                <div className="pg26-asset-thumb" style={viewMode === 'normal' ? { aspectRatio: '4 / 3' } : undefined}>
                  {a.media_type === 'image' && a.file_url && (
                    <img src={a.thumbnail_url || a.file_url} alt={a.file_name} loading="lazy" />
                  )}
                  {a.media_type === 'video' && (
                    <div style={{ width: '100%', height: '100%', position: 'relative' }}>
                      {a.file_url && <video src={a.file_url} muted style={{ width: '100%', height: '100%', objectFit: 'cover' }} />}
                      <PlayCircleOutlined style={{ position: 'absolute', left: '50%', top: '50%', transform: 'translate(-50%, -50%)', fontSize: 28, color: '#fff' }} />
                    </div>
                  )}
                  {a.media_type === 'audio' && (
                    <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', gap: 6, padding: 12 }}>
                      <SoundOutlined style={{ fontSize: 26, opacity: 0.75 }} />
                      <span style={{ fontSize: 12, textAlign: 'center', opacity: 0.8 }}>{a.file_name || a.prompt || '音频'}</span>
                    </div>
                  )}
                  {editMode && (
                    <Checkbox
                      checked={selectedIds.has(a.id)}
                      style={{ position: 'absolute', top: 8, left: 8, zIndex: 2 }}
                    />
                  )}
                  {!editMode && (
                    <div className="pg26-asset-overlay">
                      <div style={{ display: 'flex', justifyContent: 'space-between' }}>
                        <Tag style={{ margin: 0, fontSize: 11 }}>{a.media_type}</Tag>
                        <button
                          className="pg26-icon-btn-sm"
                          style={{ background: 'rgba(0,0,0,0.55)', color: '#fff' }}
                          onClick={async (e) => {
                            e.stopPropagation();
                            await pgApi.toggleFavorite(a.id);
                            await loadAssets();
                          }}
                        >
                          {a.is_favorite ? <HeartFilled style={{ color: '#ef4444' }} /> : <HeartOutlined />}
                        </button>
                      </div>
                      <div style={{ color: '#fff', fontSize: 11.5, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        {a.prompt || a.file_name}
                      </div>
                    </div>
                  )}
                </div>
                {viewMode === 'normal' && (
                  <div style={{ padding: '8px 10px', fontSize: 12.5, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                    {a.file_name || a.prompt || `资产 #${a.id}`}
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </div>

      <MediaPreviewModal asset={preview} onClose={() => setPreview(null)} onChanged={loadAssets} />
    </div>
  );
};

export default AssetsView;
