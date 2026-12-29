import React from 'react';
import { App, Button, Dropdown, Modal, Space, Tag } from 'antd';
import {
  CopyOutlined,
  DeleteOutlined,
  DownloadOutlined,
  FolderAddOutlined,
  HeartFilled,
  HeartOutlined,
  ReloadOutlined,
  VideoCameraOutlined,
} from '@ant-design/icons';
import { useNavigate } from 'react-router-dom';
import { pgApi, type PGAsset } from '../services/pg2026Api';
import { usePlayground2026 } from '../context/Playground2026Context';

interface MediaPreviewModalProps {
  asset: PGAsset | null;
  onClose: () => void;
  onChanged?: () => void;
  onReuse?: (asset: PGAsset) => void;
}

const MediaPreviewModal: React.FC<MediaPreviewModalProps> = ({ asset, onClose, onChanged, onReuse }) => {
  const { message } = App.useApp();
  const navigate = useNavigate();
  const { albums, refreshAlbums, setHandoff, refreshStorageStats, bumpAssetsVersion } = usePlayground2026();

  if (!asset) return null;

  const customAlbums = albums.filter((a) => a.is_system !== 1);

  const handleCopyPrompt = async () => {
    if (!asset.prompt) return;
    await navigator.clipboard.writeText(asset.prompt).catch(() => {});
    message.success('已复制提示词');
  };

  const handleFavorite = async () => {
    try {
      const res = await pgApi.toggleFavorite(asset.id);
      message.success(res.is_favorite ? '已加入收藏夹' : '已取消收藏');
      void refreshAlbums();
      onChanged?.();
      bumpAssetsVersion();
    } catch {
      message.error('操作失败');
    }
  };

  const handleAddToAlbum = async (albumId: number, name: string) => {
    try {
      await pgApi.addAlbumItems(albumId, [asset.id]);
      message.success(`已加入分类「${name}」`);
      void refreshAlbums();
      onChanged?.();
    } catch {
      message.error('加入分类失败');
    }
  };

  const handleDelete = async () => {
    try {
      await pgApi.deleteAsset(asset.id);
      message.success('已删除');
      void refreshStorageStats();
      void refreshAlbums();
      bumpAssetsVersion();
      onChanged?.();
      onClose();
    } catch {
      message.error('删除失败');
    }
  };

  const handleSendToVideo = () => {
    setHandoff({
      prompt: asset.prompt || '',
      videoMode: 'image2video',
      referenceUrls: [asset.file_url],
    });
    onClose();
    navigate('/playground-2026/videos');
  };

  const handleDownload = () => {
    if (!asset.file_url) return;
    const a = document.createElement('a');
    a.href = asset.file_url;
    a.target = '_blank';
    a.download = asset.file_name || `laiai-${asset.id}`;
    a.click();
  };

  return (
    <Modal open={Boolean(asset)} onCancel={onClose} footer={null} width={880} destroyOnHidden>
      <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
        <div
          style={{
            background: '#0a0a0b',
            borderRadius: 12,
            overflow: 'hidden',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            minHeight: 260,
            maxHeight: '60vh',
          }}
        >
          {asset.media_type === 'image' && (
            <img src={asset.file_url} alt={asset.prompt || asset.file_name} style={{ maxWidth: '100%', maxHeight: '60vh', objectFit: 'contain' }} />
          )}
          {asset.media_type === 'video' && (
            <video src={asset.file_url} controls autoPlay style={{ maxWidth: '100%', maxHeight: '60vh' }} />
          )}
          {asset.media_type === 'audio' && (
            <div style={{ padding: 40, width: '100%', maxWidth: 520 }}>
              <audio src={asset.file_url} controls style={{ width: '100%' }} />
            </div>
          )}
        </div>

        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, alignItems: 'center', justifyContent: 'space-between' }}>
          <Space wrap size={6}>
            {asset.model_name && <Tag>{asset.model_name}</Tag>}
            {asset.aspect_ratio && <Tag>{asset.aspect_ratio}</Tag>}
            {asset.resolution && <Tag>{asset.resolution}</Tag>}
            {asset.source_type === 'upload' && <Tag color="blue">上传素材</Tag>}
          </Space>
          <Space wrap size={6}>
            <Button icon={asset.is_favorite ? <HeartFilled style={{ color: '#ef4444' }} /> : <HeartOutlined />} onClick={handleFavorite}>
              {asset.is_favorite ? '已收藏' : '收藏'}
            </Button>
            {customAlbums.length > 0 && (
              <Dropdown
                menu={{
                  items: customAlbums.map((alb) => ({
                    key: String(alb.id),
                    label: alb.name,
                    onClick: () => handleAddToAlbum(alb.id, alb.name),
                  })),
                }}
              >
                <Button icon={<FolderAddOutlined />}>加入分类</Button>
              </Dropdown>
            )}
            {asset.media_type === 'image' && asset.file_url && (
              <Button icon={<VideoCameraOutlined />} onClick={handleSendToVideo}>
                发往视频首帧
              </Button>
            )}
            {onReuse && (
              <Button icon={<ReloadOutlined />} onClick={() => { onReuse(asset); onClose(); }}>
                复用参数
              </Button>
            )}
            <Button icon={<DownloadOutlined />} onClick={handleDownload}>
              下载
            </Button>
            <Button danger icon={<DeleteOutlined />} onClick={handleDelete}>
              删除
            </Button>
          </Space>
        </div>

        {asset.prompt && (
          <div style={{ padding: '10px 12px', borderRadius: 10, background: 'rgba(128,128,128,0.08)', display: 'flex', gap: 10, alignItems: 'flex-start' }}>
            <div style={{ flex: 1, fontSize: 13.5, lineHeight: 1.55, whiteSpace: 'pre-wrap' }}>{asset.prompt}</div>
            <Button size="small" type="text" icon={<CopyOutlined />} onClick={handleCopyPrompt} />
          </div>
        )}
      </div>
    </Modal>
  );
};

export default MediaPreviewModal;
