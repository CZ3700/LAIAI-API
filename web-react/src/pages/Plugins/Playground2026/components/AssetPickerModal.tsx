import React, { useCallback, useEffect, useState } from 'react';
import { App, Button, Empty, Modal, Spin, Tabs, Tag, Upload } from 'antd';
import { CheckOutlined, CloudUploadOutlined, PlayCircleOutlined, SoundOutlined } from '@ant-design/icons';
import { pgApi, type PGAsset, type PGMediaType } from '../services/pg2026Api';
import { usePlayground2026 } from '../context/Playground2026Context';

interface AssetPickerModalProps {
  open: boolean;
  onClose: () => void;
  onConfirm: (assets: PGAsset[]) => void;
  mediaFilter?: PGMediaType | 'all';
  multiple?: boolean;
  maxSelect?: number;
  title?: string;
}

const AssetPickerModal: React.FC<AssetPickerModalProps> = ({
  open,
  onClose,
  onConfirm,
  mediaFilter = 'all',
  multiple = true,
  maxSelect = 9,
  title = '选择素材',
}) => {
  const { message } = App.useApp();
  const { refreshStorageStats, bumpAssetsVersion } = usePlayground2026();
  const [tab, setTab] = useState<'upload' | 'all' | 'work' | 'favorites'>('all');
  const [items, setItems] = useState<PGAsset[]>([]);
  const [loading, setLoading] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [selected, setSelected] = useState<Map<number, PGAsset>>(new Map());

  const loadList = useCallback(
    async (source: 'all' | 'work' | 'favorites') => {
      setLoading(true);
      try {
        const res = await pgApi.listAssets({
          source: source === 'all' ? 'upload' : source,
          media_type: mediaFilter === 'all' ? undefined : mediaFilter,
          per_page: 60,
        });
        setItems(Array.isArray(res?.data) ? res.data.filter((a) => a.status === 'done' && a.file_url) : []);
      } catch {
        setItems([]);
      } finally {
        setLoading(false);
      }
    },
    [mediaFilter],
  );

  useEffect(() => {
    if (!open) return;
    setSelected(new Map());
    if (tab !== 'upload') {
      void loadList(tab);
    }
  }, [open, tab, loadList]);

  const toggleItem = (asset: PGAsset) => {
    setSelected((prev) => {
      const next = new Map(prev);
      if (next.has(asset.id)) {
        next.delete(asset.id);
        return next;
      }
      if (!multiple) {
        return new Map([[asset.id, asset]]);
      }
      if (next.size >= maxSelect) {
        message.warning(`最多选择 ${maxSelect} 项`);
        return prev;
      }
      next.set(asset.id, asset);
      return next;
    });
  };

  const handleUpload = async (file: File) => {
    setUploading(true);
    try {
      const created = await pgApi.uploadFile(file, mediaFilter === 'all' ? undefined : mediaFilter);
      message.success(`已上传 ${file.name}`);
      void refreshStorageStats();
      bumpAssetsVersion();
      setSelected((prev) => {
        const next = multiple ? new Map(prev) : new Map<number, PGAsset>();
        next.set(created.id, created);
        return next;
      });
      setTab('all');
    } catch (e: any) {
      message.error(e?.response?.data?.error?.message || e?.message || '上传失败');
    } finally {
      setUploading(false);
    }
    return false;
  };

  const accept =
    mediaFilter === 'image'
      ? 'image/*'
      : mediaFilter === 'video'
        ? 'video/*'
        : mediaFilter === 'audio'
          ? 'audio/*'
          : 'image/*,video/*,audio/*';

  return (
    <Modal
      open={open}
      onCancel={onClose}
      title={title}
      width={760}
      destroyOnHidden
      footer={[
        <span key="cnt" style={{ float: 'left', lineHeight: '32px', fontSize: 13, opacity: 0.75 }}>
          已选 {selected.size}
        </span>,
        <Button key="cancel" onClick={onClose}>
          取消
        </Button>,
        <Button
          key="ok"
          type="primary"
          disabled={selected.size === 0}
          onClick={() => {
            onConfirm(Array.from(selected.values()));
            onClose();
          }}
        >
          确认
        </Button>,
      ]}
    >
      <Tabs
        activeKey={tab}
        onChange={(k) => setTab(k as any)}
        items={[
          { key: 'upload', label: '上传' },
          { key: 'all', label: '资产素材库' },
          { key: 'work', label: '作品' },
          { key: 'favorites', label: '收藏夹' },
        ]}
      />
      {tab === 'upload' ? (
        <Upload.Dragger
          accept={accept}
          multiple={multiple}
          showUploadList={false}
          beforeUpload={handleUpload}
          disabled={uploading}
          style={{ padding: '24px 0' }}
        >
          <p className="ant-upload-drag-icon">
            <CloudUploadOutlined />
          </p>
          <p className="ant-upload-text">{uploading ? '正在上传至对象存储...' : '点击或拖拽文件到此处上传'}</p>
          <p className="ant-upload-hint">支持直传 TOS / COS 对象存储，上传后自动归档至资产素材库</p>
        </Upload.Dragger>
      ) : loading ? (
        <div style={{ display: 'flex', justifyContent: 'center', padding: 60 }}>
          <Spin />
        </div>
      ) : items.length === 0 ? (
        <Empty description="暂无可选素材" style={{ padding: 48 }} />
      ) : (
        <div
          style={{
            display: 'grid',
            gridTemplateColumns: 'repeat(auto-fill, minmax(126px, 1fr))',
            gap: 10,
            maxHeight: 380,
            overflowY: 'auto',
            paddingRight: 4,
          }}
        >
          {items.map((a) => {
            const isSel = selected.has(a.id);
            return (
              <div
                key={a.id}
                onClick={() => toggleItem(a)}
                style={{
                  position: 'relative',
                  borderRadius: 10,
                  overflow: 'hidden',
                  border: isSel ? '2px solid #3b82f6' : '1px solid rgba(128,128,128,0.2)',
                  cursor: 'pointer',
                  aspectRatio: '1 / 1',
                  background: 'rgba(128,128,128,0.08)',
                }}
              >
                {a.media_type === 'image' && (
                  <img src={a.thumbnail_url || a.file_url} alt={a.file_name} style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                )}
                {a.media_type === 'video' && (
                  <div style={{ width: '100%', height: '100%', position: 'relative' }}>
                    <video src={a.file_url} muted style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                    <PlayCircleOutlined style={{ position: 'absolute', right: 6, bottom: 6, fontSize: 18, color: '#fff' }} />
                  </div>
                )}
                {a.media_type === 'audio' && (
                  <div style={{ width: '100%', height: '100%', display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', padding: 8, gap: 6 }}>
                    <SoundOutlined style={{ fontSize: 24, opacity: 0.75 }} />
                    <span style={{ fontSize: 11, textAlign: 'center', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', width: '100%' }}>
                      {a.file_name || a.prompt || '音频'}
                    </span>
                  </div>
                )}
                {isSel && (
                  <Tag
                    color="blue"
                    style={{ position: 'absolute', top: 6, right: 6, margin: 0, borderRadius: 999, padding: '0 6px' }}
                  >
                    <CheckOutlined />
                  </Tag>
                )}
              </div>
            );
          })}
        </div>
      )}
    </Modal>
  );
};

export default AssetPickerModal;
