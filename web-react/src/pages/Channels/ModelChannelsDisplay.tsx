import { preferences } from '../../utils/preferences';
import React, { useEffect, useState, useMemo, useCallback } from 'react';
import { Typography, List, Spin, Button, Space, Tooltip, Input, Dropdown, Popconfirm, message, Segmented, Select, Empty } from 'antd';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { isTextModelType, localizeClassificationName } from '../../utils/language';
import request from '../../utils/request';
import type { Channel, ModelModel } from '../../types';
import { getModelGmid, modelMatchesKeyword, normalizeGmidQuery } from '../../utils/modelKeywordMatch';
import { channelEditPath } from './channelPaths';
import './channelControls.css';
import { copyToClipboard } from '../../utils/clipboard';
import SmartSvgIcon from '../../components/SmartSvgIcon';
import { listPagination } from '../../components/ListPagination';
import { 
  Image as ImageIcon, 
  Video, 
  AudioLines, 
  Type,
  Cuboid, 
  ListOrdered, 
  Sparkles, 
  LayoutGrid,
  ShieldCheck,
  AlertTriangle,
  Layers,
  ArrowLeft,
  RefreshCw,
  Search,
  Copy,
  Check,
  CheckCircle2,
  Plus,
  X
} from 'lucide-react';

const { Title, Text } = Typography;

interface ModelChannelGroup {
  model: string;
  modelName: string;
  modelId: string;
  originalId?: string;
  gmid?: string;
  isListed?: boolean;
  modelIdAlias?: string;
  remark?: string;
  channels: Channel[];
  typeId?: number;
  typeName?: string;
  typeLogo?: string;
}

type SearchMode = 'fuzzy' | 'exact';
type SortOption = 'name_asc' | 'channels_desc' | 'channels_asc';

const styles = `
/* ==========================================================================
   Model Channels Matrix - Modern Fixed-Width Card System
   ========================================================================== */

.matrix-container {
  min-height: 100%;
}

/* Card List with Responsive Grid: Max 6 per row (stepped 6 -> 4 -> 2) */
.model-channels-grid-list .ant-list-items {
  display: grid !important;
  grid-template-columns: repeat(6, minmax(0, 1fr)) !important;
  gap: 14px !important;
  align-items: stretch !important;
}

/* Screen width <= 1920px: At most 4 columns */
@media (max-width: 1920px) {
  .model-channels-grid-list .ant-list-items {
    grid-template-columns: repeat(4, minmax(0, 1fr)) !important;
    gap: 14px !important;
  }
}

/* Screen width <= 900px: 2 columns */
@media (max-width: 900px) {
  .model-channels-grid-list .ant-list-items {
    grid-template-columns: repeat(2, minmax(0, 1fr)) !important;
    gap: 12px !important;
  }
}

/* Screen width <= 480px: 1 column */
@media (max-width: 480px) {
  .model-channels-grid-list .ant-list-items {
    grid-template-columns: repeat(1, minmax(0, 1fr)) !important;
    gap: 10px !important;
  }
}

.model-channels-grid-list .ant-list-item {
  margin: 0 !important;
  padding: 0 !important;
  width: 100% !important;
  min-width: 0 !important;
  max-width: 100% !important;
  flex: none !important;
  border-block-end: none !important;
  display: flex !important;
  box-sizing: border-box !important;
}

/* Modern Model Card */
.matrix-card {
  position: relative;
  background: var(--ant-color-bg-container, #ffffff);
  border: 1px solid var(--ant-color-border-secondary, #e5e7eb);
  border-radius: 5px;
  padding: 14px;
  transition: all 0.22s cubic-bezier(0.4, 0, 0.2, 1);
  box-shadow: 0 1px 3px 0 rgba(0, 0, 0, 0.03);
  height: 100%;
  width: 100% !important;
  min-width: 0 !important;
  max-width: 100% !important;
  box-sizing: border-box !important;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
}

.matrix-card:hover {
  transform: translateY(-2px);
  border-color: var(--ant-color-border, #d1d5db);
  box-shadow: 0 12px 28px -6px rgba(0, 0, 0, 0.08);
}

[data-theme='dark'] .matrix-card {
  background: #141416;
  border-color: rgba(255, 255, 255, 0.08);
  box-shadow: 0 1px 3px 0 rgba(0, 0, 0, 0.2);
}

[data-theme='dark'] .matrix-card:hover {
  border-color: rgba(255, 255, 255, 0.18);
  box-shadow: 0 14px 32px -8px rgba(0, 0, 0, 0.5);
}

/* Card Header */
.matrix-card-header {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  margin-bottom: 10px;
}

.matrix-type-squircle {
  width: 32px;
  height: 32px;
  border-radius: 6px;
  background: var(--ant-color-fill-alter, #f4f4f5);
  border: 1px solid var(--ant-color-border-secondary, #e4e4e7);
  color: var(--ant-color-text, #18181b);
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  transition: all 0.18s ease;
}

[data-theme='dark'] .matrix-type-squircle {
  background: #18181b;
  border-color: #27272a;
  color: #f4f4f5;
}

.matrix-card:hover .matrix-type-squircle {
  transform: scale(1.04);
  border-color: var(--ant-color-border, #d4d4d8);
}

[data-theme='dark'] .matrix-card:hover .matrix-type-squircle {
  border-color: #3f3f46;
}

.matrix-card-title-group {
  flex: 1;
  min-width: 0;
  overflow: hidden;
}

.matrix-card-title-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.matrix-model-name {
  font-size: 13.5px;
  font-weight: 600;
  color: var(--ant-color-text, #09090b);
  line-height: 1.3;
  word-break: break-word;
  white-space: normal;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  flex: 1;
  min-width: 0;
}

/* Meta Pills under title */
.matrix-meta-strip {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  margin-top: 5px;
  min-width: 0;
}

.matrix-id-badge {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 10.5px;
  background: var(--ant-color-fill-alter, #f4f4f5);
  color: var(--ant-color-text-secondary, #71717a);
  border: 1px solid var(--ant-color-border-secondary, #e4e4e7);
  padding: 1px 6px;
  border-radius: 5px;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  cursor: pointer;
  transition: all 0.15s ease;
  user-select: none;
  max-width: 140px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.matrix-id-badge:hover {
  background: var(--ant-color-fill-secondary, #e4e4e7);
  color: var(--ant-color-text, #09090b);
  border-color: var(--ant-color-border, #d4d4d8);
}

[data-theme='dark'] .matrix-id-badge {
  background: rgba(255, 255, 255, 0.05);
  border-color: rgba(255, 255, 255, 0.08);
  color: #a1a1aa;
}

[data-theme='dark'] .matrix-id-badge:hover {
  background: rgba(255, 255, 255, 0.1);
  color: #fafafa;
  border-color: rgba(255, 255, 255, 0.16);
}

.matrix-remark-badge {
  font-size: 10px;
  background: var(--ant-color-fill-quaternary, rgba(0, 0, 0, 0.03));
  color: var(--ant-color-text-tertiary, #a1a1aa);
  border: 1px solid var(--ant-color-border-secondary, #e4e4e7);
  padding: 1px 6px;
  border-radius: 5px;
  display: inline-block;
  max-width: 110px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

[data-theme='dark'] .matrix-remark-badge {
  background: rgba(255, 255, 255, 0.04);
  border-color: rgba(255, 255, 255, 0.08);
  color: #71717a;
}

/* Redundancy Status Micro Badges - shadcn ui monochrome */
.matrix-status-pill {
  font-size: 10px;
  font-weight: 500;
  padding: 1px 6px;
  border-radius: 4px;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  flex-shrink: 0;
  letter-spacing: 0.01em;
}

.matrix-status-pill.multi {
  background: var(--ant-color-fill-alter, #f4f4f5);
  color: var(--ant-color-text, #18181b);
  border: 1px solid var(--ant-color-border-secondary, #e4e4e7);
}

[data-theme='dark'] .matrix-status-pill.multi {
  background: #18181b;
  color: #f4f4f5;
  border-color: #27272a;
}

.matrix-status-pill.single {
  background: var(--ant-color-fill-alter, #fafafa);
  color: var(--ant-color-text-secondary, #71717a);
  border: 1px solid var(--ant-color-border-secondary, #e4e4e7);
}

[data-theme='dark'] .matrix-status-pill.single {
  background: #141416;
  color: #a1a1aa;
  border-color: #27272a;
}

.matrix-status-pill.unbound {
  background: transparent;
  color: var(--ant-color-text-tertiary, #a1a1aa);
  border: 1px dashed var(--ant-color-border, #d4d4d8);
}

[data-theme='dark'] .matrix-status-pill.unbound {
  background: transparent;
  color: #71717a;
  border-color: #3f3f46;
}

/* Channel List Container */
.matrix-channels-section {
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--ant-color-border-secondary, rgba(0, 0, 0, 0.06));
  flex: 1;
  display: flex;
  flex-direction: column;
}

[data-theme='dark'] .matrix-channels-section {
  border-top-color: rgba(255, 255, 255, 0.06);
}

.matrix-channels-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 8px;
}

.matrix-channels-label {
  font-size: 11px;
  font-weight: 600;
  color: var(--ant-color-text-tertiary, #a1a1aa);
  text-transform: uppercase;
  letter-spacing: 0.04em;
  display: flex;
  align-items: center;
  gap: 5px;
}

/* Individual Channel Row */
.matrix-channel-rows {
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.matrix-channel-row {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 5px 8px;
  border-radius: 7px;
  background: var(--ant-color-fill-alter, #fafafa);
  border: 1px solid var(--ant-color-border-secondary, #f0f0f0);
  transition: all 0.18s cubic-bezier(0.4, 0, 0.2, 1);
  cursor: pointer;
  user-select: none;
  min-width: 0;
}

.matrix-channel-row:hover {
  background: var(--ant-color-fill-secondary, #f4f4f5);
  border-color: var(--ant-color-border, #e4e4e7);
  transform: translateX(1px);
}

[data-theme='dark'] .matrix-channel-row {
  background: rgba(255, 255, 255, 0.03);
  border-color: rgba(255, 255, 255, 0.05);
}

[data-theme='dark'] .matrix-channel-row:hover {
  background: rgba(255, 255, 255, 0.07);
  border-color: rgba(255, 255, 255, 0.12);
}

.matrix-channel-row.disabled {
  opacity: 0.55;
  border-style: dashed;
}

/* Beacon Dot - shadcn ui monochrome */
.matrix-beacon-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  flex-shrink: 0;
}

.matrix-beacon-dot.online {
  background: var(--ant-color-text, #18181b);
  box-shadow: 0 0 0 2px var(--ant-color-fill-secondary, #e4e4e7);
}

[data-theme='dark'] .matrix-beacon-dot.online {
  background: #f4f4f5;
  box-shadow: 0 0 0 2px rgba(255, 255, 255, 0.15);
}

.matrix-beacon-dot.offline {
  background: #a1a1aa;
  opacity: 0.4;
}

.matrix-channel-name {
  border: 0;
  background: transparent;
  padding: 0;
  font-family: inherit;
  text-align: left;
  cursor: pointer;
  font-size: 11.5px;
  font-weight: 500;
  color: var(--ant-color-text, #09090b);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
  min-width: 0;
}

.matrix-channel-row:hover .matrix-channel-name {
  color: var(--ant-color-text, #09090b);
  font-weight: 600;
}

[data-theme='dark'] .matrix-channel-row:hover .matrix-channel-name {
  color: #ffffff;
}

.matrix-channel-chips {
  display: flex;
  align-items: center;
  gap: 3px;
  flex-shrink: 0;
}

.matrix-ha-badge {
  font-size: 8.5px;
  font-weight: 700;
  background: var(--ant-color-text, #09090b);
  color: var(--ant-color-bg-container, #ffffff);
  padding: 1px 3px;
  border-radius: 3px;
  line-height: 1.1;
  letter-spacing: 0.02em;
}

[data-theme='dark'] .matrix-ha-badge {
  background: #fafafa;
  color: #09090b;
}

.matrix-chip-p {
  font-size: 9px;
  font-weight: 600;
  font-family: ui-monospace, SFMono-Regular, monospace;
  background: var(--ant-color-fill-alter, #f4f4f5);
  color: var(--ant-color-text, #18181b);
  border: 1px solid var(--ant-color-border-secondary, #e4e4e7);
  padding: 0 3px;
  border-radius: 3px;
}

[data-theme='dark'] .matrix-chip-p {
  background: #18181b;
  color: #f4f4f5;
  border-color: #27272a;
}

.matrix-chip-w {
  font-size: 9px;
  font-weight: 600;
  font-family: ui-monospace, SFMono-Regular, monospace;
  background: var(--ant-color-fill-alter, #f4f4f5);
  color: var(--ant-color-text-secondary, #71717a);
  border: 1px solid var(--ant-color-border-secondary, #e4e4e7);
  padding: 0 3px;
  border-radius: 3px;
}

[data-theme='dark'] .matrix-chip-w {
  background: #18181b;
  color: #a1a1aa;
  border-color: #27272a;
}

.matrix-channel-actions {
  display: flex;
  align-items: center;
  gap: 2px;
  opacity: 0;
  transition: opacity 0.15s ease;
}

.matrix-channel-row:hover .matrix-channel-actions,
.matrix-channel-row:focus-within .matrix-channel-actions {
  opacity: 1;
}

.matrix-action-btn {
  background: transparent;
  border: 0;
  padding: 0;
  cursor: pointer;
  width: 16px;
  height: 16px;
  border-radius: 3px;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--ant-color-text-secondary, #71717a);
  transition: all 0.15s ease;
}

.matrix-action-btn:hover {
  background: rgba(239, 68, 68, 0.15);
  color: #ef4444;
}

@media (hover: none), (max-width: 767px) {
  .matrix-channel-actions { opacity: 1; }
  .matrix-action-btn { width: 30px; height: 30px; }
  .matrix-id-badge, .matrix-channel-name { min-height: 30px; }
  .matrix-channel-row { flex-wrap: wrap; }
  .matrix-channel-row > div:first-child { min-width: min(110px, 100%) !important; }
  .matrix-channel-chips { margin-inline-start: auto; }
  .matrix-bind-btn { min-height: 34px; height: auto; }
}

/* Card Bottom Bind Button */
.matrix-card-footer {
  margin-top: 10px;
  padding-top: 6px;
}

.matrix-bind-btn {
  width: 100%;
  border-radius: 7px;
  height: 28px;
  font-size: 11.5px;
  font-weight: 500;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  border: 1px dashed var(--ant-color-border, #d1d5db);
  background: transparent;
  color: var(--ant-color-text-secondary, #71717a);
  transition: all 0.18s ease;
  cursor: pointer;
}

.matrix-bind-btn:hover {
  border-color: var(--ant-color-text, #09090b);
  color: var(--ant-color-text, #09090b);
  background: var(--ant-color-fill-quaternary, rgba(0, 0, 0, 0.02));
}

[data-theme='dark'] .matrix-bind-btn {
  border-color: rgba(255, 255, 255, 0.15);
  color: #a1a1aa;
}

[data-theme='dark'] .matrix-bind-btn:hover {
  border-color: #fafafa;
  color: #fafafa;
  background: rgba(255, 255, 255, 0.05);
}

/* Empty State Card */
.matrix-unbound-card {
  padding: 14px 10px;
  text-align: center;
  background: var(--ant-color-fill-quaternary, rgba(0, 0, 0, 0.02));
  border: 1px dashed var(--ant-color-border-secondary, #e5e7eb);
  border-radius: 8px;
  margin: 4px 0;
}

[data-theme='dark'] .matrix-unbound-card {
  background: rgba(255, 255, 255, 0.02);
  border-color: rgba(255, 255, 255, 0.08);
}
`;

const ModelChannelsDisplay: React.FC = () => {
  const { t, i18n } = useTranslation();
  const [loading, setLoading] = useState(true);
  const [data, setData] = useState<ModelChannelGroup[]>([]);
  const [allChannels, setAllChannels] = useState<Channel[]>([]);
  const [searchQuery, setSearchQuery] = useState('');
  const [searchMode, setSearchMode] = useState<SearchMode>('fuzzy');
  const [showUnbound, setShowUnbound] = useState(false);
  const [sortOption, setSortOption] = useState<SortOption>('name_asc');
  const [copiedMid, setCopiedMid] = useState<string | null>(null);

  const navigate = useNavigate();
  const adminPath = preferences.getItem('laiai_admin_path') || 'admin';

  const fetchData = useCallback(async () => {
    setLoading(true);
    try {
      const [channelsResp, modelsResp, libResp, typesResp] = await Promise.all([
        request.get('/channels') as unknown as Promise<{ data: Channel[] }>,
        request.get('/models') as unknown as Promise<{ data: ModelModel[] }>,
        (request.get('/models', { params: { source: 'library' } }) as unknown as Promise<{ data: ModelModel[] }>).catch(() => ({ data: [] })),
        request.get('/model-types') as Promise<any>
      ]);
      
      const channels = channelsResp.data || [];
      const listedModels = modelsResp.data || [];
      const listedMidSet = new Set(listedModels.map(m => String(m.mid)));
      const libModels = (libResp?.data || []).filter(m => m.library_kind === 'unlisted' && !listedMidSet.has(String(m.mid)));
      const models = [...listedModels, ...libModels];
      const types = Array.isArray(typesResp) ? typesResp : (typesResp as any)?.data || [];
      
      setAllChannels(channels);

      const byMid = new Map<string, ModelModel>();
      const byModelId = new Map<string, ModelModel>();
      models.forEach(m => {
        byMid.set(String(m.mid), m);
        if (m.model_id) byModelId.set(String(m.model_id), m);
      });
      const resolveModel = (token: string) => byMid.get(token) || byModelId.get(token);

      const modelTypeMap: Record<string, { id: number, name: string, logo: string }> = {};
      models.forEach(m => {
        if (m.type_id) {
          const t = types.find((type: any) => type.id === m.type_id);
          if (t) {
            modelTypeMap[m.mid] = { id: t.id, name: t.name, logo: t.logo || '' };
          }
        }
      });

      const modelMap: Record<string, Channel[]> = {};
      models.forEach(m => {
        modelMap[m.mid] = [];
      });

      channels.forEach(channel => {
        if (!Array.isArray(channel.models)) return;
        channel.models.forEach(token => {
          const rec = resolveModel(String(token));
          const key = rec ? rec.mid : String(token);
          if (!modelMap[key]) modelMap[key] = [];
          if (!modelMap[key].some(c => c.id === channel.id)) {
            modelMap[key].push(channel);
          }
        });
      });

      const groupedData: ModelChannelGroup[] = Object.keys(modelMap).map(model => {
        const rec = resolveModel(model);
        const typeInfo = rec ? modelTypeMap[rec.mid] : modelTypeMap[model];
        const origId = rec?.original_id || '';
        return {
          model,
          modelName: rec?.name || model,
          modelId: rec?.model_id || '',
          originalId: origId,
          gmid: getModelGmid(origId),
          isListed: rec ? (rec.library_kind !== 'unlisted' && rec.is_listed !== 0) : false,
          modelIdAlias: rec?.model_id_alias || '',
          remark: rec?.remark,
          channels: modelMap[model].sort((a, b) => {
            const pDiff = (b.priority ?? 0) - (a.priority ?? 0);
            if (pDiff !== 0) return pDiff;
            const wDiff = (b.weight ?? 1) - (a.weight ?? 1);
            if (wDiff !== 0) return wDiff;
            return a.name.localeCompare(b.name, 'zh-CN');
          }),
          typeId: typeInfo?.id,
          typeName: typeInfo?.name,
          typeLogo: typeInfo?.logo
        };
      });

      setData(groupedData);
    } catch (error) {
      console.error(error);
      message.error(i18n.t('ui_channels.topology_error'));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    fetchData();
  }, [fetchData]);

  const gmidGroupCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const item of data) {
      if (item.gmid) counts.set(item.gmid, (counts.get(item.gmid) || 0) + 1);
    }
    return counts;
  }, [data]);

  const matchSearchItem = useCallback((item: ModelChannelGroup, q: string) => {
    const qLower = q.toLowerCase();
    if (searchMode === 'exact') {
      const normGmid = normalizeGmidQuery(q);
      if (normGmid && item.gmid === normGmid) return true;
      return [item.model, item.modelName, item.modelId, item.modelIdAlias, item.originalId].some(
        v => (v || '').toLowerCase() === qLower
      );
    }
    return (
      modelMatchesKeyword(
        {
          name: item.modelName,
          model_id: item.modelId,
          mid: item.model,
          model_id_alias: item.modelIdAlias,
          remark: item.remark,
          original_id: item.originalId,
          gmid: item.gmid,
        },
        q,
      ) || item.channels.some(c => c.name.toLowerCase().includes(qLower))
    );
  }, [searchMode]);

  // Filter and sort data
  const filteredData = useMemo(() => {
    const q = searchQuery.trim();
    if (!q) return [];

    let result = data.filter(item => {
      if (!showUnbound && item.channels.length === 0) return false;
      return matchSearchItem(item, q);
    });

    // Sorting
    result = [...result].sort((a, b) => {
      if (sortOption === 'channels_desc') {
        const diff = b.channels.length - a.channels.length;
        if (diff !== 0) return diff;
      } else if (sortOption === 'channels_asc') {
        const diff = a.channels.length - b.channels.length;
        if (diff !== 0) return diff;
      }
      return a.modelName.localeCompare(b.modelName, 'zh-CN', { numeric: true });
    });

    return result;
  }, [data, searchQuery, showUnbound, matchSearchItem, sortOption]);

  const unboundMatchCount = useMemo(() => {
    const q = searchQuery.trim();
    if (!q || showUnbound) return 0;
    return data.filter(item => item.channels.length === 0 && matchSearchItem(item, q)).length;
  }, [data, searchQuery, showUnbound, matchSearchItem]);

  const handleCopyModelId = (mid: string, e?: React.MouseEvent) => {
    e?.stopPropagation();
    copyToClipboard(mid).then((ok) => {
      if (ok) {
        setCopiedMid(mid);
        message.success(t('ui_channels.model_copied', { id: mid }));
        setTimeout(() => setCopiedMid(null), 1800);
      } else {
        message.info(t('ui_channels.model_id', { id: mid }));
      }
    });
  };

  const handleRemoveModelFromChannel = async (channel: Channel, item: ModelChannelGroup) => {
    const currentModels = Array.isArray(channel.models) ? channel.models : [];
    const updatedModels = currentModels.filter(
      m => m !== item.model && m !== item.modelId
    );
    
    setLoading(true);
    try {
      await request.put(`/channels/${channel.id}`, { models: updatedModels });
      message.success(t('ui_channels.model_removed', { channel: channel.name }));
      await fetchData();
    } catch (e) {
      console.error(e);
      setLoading(false);
    }
  };

  const handleAddModelToChannel = async (channel: Channel, item: ModelChannelGroup) => {
    const currentModels = Array.isArray(channel.models) ? channel.models : [];
    if (currentModels.includes(item.model) || (item.modelId && currentModels.includes(item.modelId))) return;

    const updatedModels = [...currentModels, item.model];
    
    setLoading(true);
    try {
      await request.put(`/channels/${channel.id}`, { models: updatedModels });
      message.success(t('ui_channels.model_linked', { channel: channel.name }));
      await fetchData();
    } catch (e) {
      console.error(e);
      setLoading(false);
    }
  };

  const getUnassociatedChannels = (item: ModelChannelGroup) => {
    return allChannels.filter(c => {
      const models = Array.isArray(c.models) ? c.models : [];
      return !models.includes(item.model) && !(item.modelId && models.includes(item.modelId));
    });
  };

  // Helper for model squircle styling and icons (shadcn ui monochrome zinc style)
  const renderModelSquircleIcon = (typeName?: string, typeLogo?: string) => {
    const lower = (typeName || '').toLowerCase();
    
    let IconComp: React.ComponentType<{ style?: React.CSSProperties }> = LayoutGrid;

    if (lower.includes('封装') || lower.includes('encapsulation')) {
      IconComp = Sparkles;
    } else if (lower.includes('视频') || lower.includes('video')) {
      IconComp = Video;
    } else if (lower.includes('图片') || lower.includes('image')) {
      IconComp = ImageIcon;
    } else if (isTextModelType(lower)) {
      IconComp = Type;
    } else if (lower.includes('音频') || lower.includes('audio')) {
      IconComp = AudioLines;
    } else if (lower.includes('embedding') || lower.includes('向量')) {
      IconComp = Cuboid;
    } else if (lower.includes('rerank') || lower.includes('排序')) {
      IconComp = ListOrdered;
    }

    if (typeLogo) {
      return (
        <div className="matrix-type-squircle">
          <SmartSvgIcon 
            src={`/assets/icons/lobe/${typeLogo}.svg`} 
            style={{ width: 18, height: 18, objectFit: 'contain' }}
            onError={(e) => {
              (e.target as HTMLImageElement).style.display = 'none';
            }}
          />
        </div>
      );
    }

    return (
      <div className="matrix-type-squircle">
        <IconComp style={{ width: 16, height: 16 }} />
      </div>
    );
  };

  return (
    <div className="matrix-container channel-local">
      <style>{styles}</style>
      
      {/* Top Header Navigation & Controls */}
      <div style={{ marginBottom: 20, display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 16 }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 14, flexWrap: 'wrap', minWidth: 0 }}>
          <Button 
            icon={<ArrowLeft style={{ width: 14, height: 14 }} />} 
            onClick={() => navigate(`/${adminPath}/channels`)}
            style={{ borderRadius: 8, display: 'inline-flex', alignItems: 'center', gap: 6 }}
          >
            {t('ui_channels.back_channels')}
          </Button>
          <div style={{ flex: '1 1 240px', minWidth: 0 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
              <Title level={4} style={{ margin: 0, fontSize: 20, fontWeight: 700, letterSpacing: '-0.02em' }}>
                {t('ui_channels.channel_directory')}
              </Title>
              <span style={{ 
                fontSize: 11, 
                fontWeight: 600, 
                padding: '2px 8px', 
                borderRadius: 9999, 
                background: 'var(--ant-color-fill-secondary, #f4f4f5)',
                color: 'var(--ant-color-text-secondary, #71717a)'
              }}>
                {searchQuery.trim() ? t('ui_channels.model_count', { total: filteredData.length }) : t('ui_channels.after_search')}
              </span>
            </div>
            <Text type="secondary" style={{ fontSize: 13 }}>
              {t('ui_channels.topology_intro')}
            </Text>
          </div>
        </div>

        {/* Right Search, Sorter & Refresh Controls */}
        <Space wrap size={10}>
          <Select
            value={sortOption}
            onChange={setSortOption}
            size="small"
            aria-label={t('ui_channels.sort')}
            style={{ width: 180, maxWidth: '100%' }}
            options={[
              { label: t('ui_channels.name_ascending'), value: 'name_asc' },
              { label: t('ui_channels.most_channels'), value: 'channels_desc' },
              { label: t('ui_channels.least_channels'), value: 'channels_asc' },
            ]}
          />

          <Segmented
            aria-label={t('common.search')}
            size="small"
            value={searchMode}
            onChange={(val) => setSearchMode(val as SearchMode)}
            options={[
              { label: t('ui_channels.fuzzy'), value: 'fuzzy' },
              { label: t('ui_channels.exact'), value: 'exact' },
            ]}
          />

          <Button
            size="small"
            type={showUnbound ? 'primary' : 'default'}
            aria-pressed={showUnbound}
            onClick={() => setShowUnbound((prev) => !prev)}
            style={{ borderRadius: 6 }}
          >
            {showUnbound ? t('ui_channels.include_unbound') : t('ui_channels.linked_only')}
          </Button>

          <Input
            aria-label={searchMode === 'exact' ? t('ui_channels.exact_placeholder') : t('ui_channels.partial_placeholder')}
            placeholder={searchMode === 'exact' ? t('ui_channels.exact_placeholder') : t('ui_channels.partial_placeholder')}
            allowClear
            size="small"
            value={searchQuery}
            onChange={e => setSearchQuery(e.target.value)}
            style={{ width: 240, maxWidth: '100%', borderRadius: 6 }}
            prefix={<Search style={{ width: 14, height: 14, opacity: 0.45 }} />}
          />

          <Tooltip title={t('ui_channels.refresh_directory')}>
            <Button 
              icon={<RefreshCw style={{ width: 14, height: 14 }} className={loading ? "animate-spin" : ""} />} 
              onClick={fetchData}
              size="small"
              style={{ borderRadius: 6, display: 'inline-flex', alignItems: 'center', gap: 6 }}
            >
              {t('common.refresh')}
            </Button>
          </Tooltip>
        </Space>
      </div>

      {/* Grid Content with responsive stepped columns: Max 6, 4, 2 */}
      <Spin spinning={loading}>
        {filteredData.length === 0 ? (
          <div style={{ padding: '60px 0', textAlign: 'center' }}>
            <Empty 
              description={
                searchQuery.trim() ? (
                  <div>
                    <div style={{ fontWeight: 600, fontSize: 15, marginBottom: 6 }}>{t('ui_channels.no_linked')}</div>
                    <Text type="secondary" style={{ fontSize: 13 }}>
                      {unboundMatchCount > 0
                        ? t('ui_channels.unbound_matches', { total: unboundMatchCount })
                        : t('ui_channels.change_search')}
                    </Text>
                  </div>
                ) : (
                  <div>
                    <div style={{ fontWeight: 600, fontSize: 15, marginBottom: 6 }}>{t('ui_channels.search_to_view')}</div>
                    <Text type="secondary" style={{ fontSize: 13 }}>
                      {t('ui_channels.partial_placeholder')}
                    </Text>
                  </div>
                )
              }
            >
              {searchQuery.trim() ? (
                <Space wrap>
                  {unboundMatchCount > 0 && (
                    <Button type="primary" size="small" onClick={() => setShowUnbound(true)}>
                      {t('ui_channels.show_unbound')} ({unboundMatchCount})
                    </Button>
                  )}
                  <Button
                    size="small"
                    onClick={() => {
                      setSearchQuery('');
                    }}
                  >
                    {t('ui_channels.clear_search')}
                  </Button>
                </Space>
              ) : null}
            </Empty>
          </div>
        ) : (
          <List
            className="model-channels-grid-list"
            dataSource={filteredData}
            pagination={listPagination({
              size: 'small',
              pageSize: 24,
              pageSizeOptions: ['12', '24', '48', '96'],
              style: { textAlign: 'right', marginTop: 20 }
            })}
            renderItem={(item) => {
              const unassociated = getUnassociatedChannels(item);
              const isMulti = item.channels.length >= 2;
              const isSingle = item.channels.length === 1;
              const isUnbound = item.channels.length === 0;

              return (
                <List.Item>
                  <div className="matrix-card">
                    {/* Top: Model Header */}
                    <div>
                      <div className="matrix-card-header">
                        {renderModelSquircleIcon(item.typeName, item.typeLogo)}

                        <div className="matrix-card-title-group">
                          <div className="matrix-card-title-row">
                            <Tooltip title={item.modelName} placement="topLeft">
                              <span className="matrix-model-name">{item.modelName}</span>
                            </Tooltip>
                          </div>

                          {/* Meta strip with MID on left and redundancy status chip on right */}
                          <div className="matrix-meta-strip">
                            <div style={{ display: 'flex', alignItems: 'center', gap: 5, minWidth: 0, overflow: 'hidden', flex: 1 }}>
                              <Tooltip title={copiedMid === item.model ? t('common.copied') : t('ui_channels.copy_mid')}>
                                <button
                                  type="button"
                                  aria-label={t('ui_channels.copy_mid') + ' · ' + item.model}
                                  className="matrix-id-badge"
                                  onClick={(e) => handleCopyModelId(item.model, e)}
                                >
                                  {copiedMid === item.model ? (
                                    <Check style={{ width: 10, height: 10, color: 'var(--ant-color-text, #18181b)' }} />
                                  ) : (
                                    <Copy style={{ width: 10, height: 10, opacity: 0.6 }} />
                                  )}
                                  {item.model}
                                </button>
                              </Tooltip>

                              {item.typeName && (
                                <span style={{ 
                                  fontSize: 9.5, 
                                  fontWeight: 500,
                                  padding: '1px 5px',
                                  borderRadius: 4,
                                  background: 'var(--ant-color-fill-secondary, #f4f4f5)',
                                  color: 'var(--ant-color-text-secondary, #71717a)',
                                  whiteSpace: 'nowrap'
                                }}>
                                  {localizeClassificationName({ name: item.typeName }, i18n.language, t)}
                                </span>
                              )}

                              {item.gmid && ((gmidGroupCounts.get(item.gmid) || 0) > 1 || Boolean(normalizeGmidQuery(searchQuery))) && (
                                <span style={{
                                  fontSize: 9.5,
                                  fontWeight: 600,
                                  padding: '1px 5px',
                                  borderRadius: 4,
                                  background: 'var(--ant-color-fill-alter, #f4f4f5)',
                                  border: '1px solid var(--ant-color-border-secondary, #e4e4e7)',
                                  color: 'var(--ant-color-text-secondary, #71717a)',
                                  whiteSpace: 'nowrap'
                                }}>
                                  GMID: {item.gmid}
                                </span>
                              )}

                              {item.isListed === false && (
                                <Tooltip title={t('ui_channels.library_hint')}>
                                  <span style={{
                                    fontSize: 9.5,
                                    fontWeight: 600,
                                    padding: '1px 5px',
                                    borderRadius: 4,
                                    background: 'rgba(22, 119, 255, 0.12)',
                                    color: '#1677ff',
                                    whiteSpace: 'nowrap'
                                  }}>
                                    {t('models.source_system')}
                                  </span>
                                </Tooltip>
                              )}

                              {item.remark && (
                                <Tooltip title={t('ui_channels.remarks', { text: item.remark })}>
                                  <span className="matrix-remark-badge">
                                    {item.remark}
                                  </span>
                                </Tooltip>
                              )}
                            </div>

                            {/* Redundancy status chip in MID row */}
                            {isMulti && (
                              <Tooltip title={t('ui_channels.redundancy', { total: item.channels.length })}>
                                <span className="matrix-status-pill multi">
                                  <ShieldCheck style={{ width: 10, height: 10 }} />
                                  {item.channels.length} {t('ui_channels.redundant')}
                                </span>
                              </Tooltip>
                            )}
                            {isSingle && (
                              <Tooltip title={t('ui_channels.single_risk')}>
                                <span className="matrix-status-pill single">
                                  <AlertTriangle style={{ width: 10, height: 10 }} />
                                  {t('ui_channels.single_channel')}
                                </span>
                              </Tooltip>
                            )}
                            {isUnbound && (
                              <span className="matrix-status-pill unbound">
                                {t('ui_channels.unbound')}
                              </span>
                            )}
                          </div>
                        </div>
                      </div>

                      {/* Middle: Associated Channels */}
                      <div className="matrix-channels-section">
                        <div className="matrix-channels-header">
                          <span className="matrix-channels-label">
                            <Layers style={{ width: 11, height: 11 }} />
                            {t('ui_channels.supporting_channels')} ({item.channels.length})
                          </span>

                          {unassociated.length > 0 && (
                            <Dropdown
                              menu={{
                                items: unassociated.map(c => ({
                                  key: c.id,
                                  label: (
                                    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 16, minWidth: 200, padding: '2px 0' }}>
                                      <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                                        <div className={`matrix-beacon-dot ${c.status === 1 ? 'online' : 'offline'}`} />
                                        <span style={{ fontWeight: 500 }}>{c.name}</span>
                                        {c.provider_type === 'high_availability_group' && (
                                          <span className="matrix-ha-badge">HA</span>
                                        )}
                                      </div>
                                      <div style={{ display: 'flex', gap: 4 }}>
                                        <span className="matrix-chip-p">P{c.priority ?? 0}</span>
                                        <span className="matrix-chip-w">W{c.weight ?? 1}</span>
                                      </div>
                                    </div>
                                  ),
                                  onClick: () => handleAddModelToChannel(c, item)
                                }))
                              }}
                              trigger={['click']}
                            >
                              <Button 
                                type="text" 
                                size="small" 
                                icon={<Plus style={{ width: 11, height: 11 }} />} 
                                style={{ fontSize: 11, padding: '0 4px', height: 20, color: 'var(--ant-color-text-secondary)', display: 'inline-flex', alignItems: 'center' }}
                              >
                                {t('common.add')}
                              </Button>
                            </Dropdown>
                          )}
                        </div>

                        {/* Channel Rows */}
                        {item.channels.length === 0 ? (
                          <div className="matrix-unbound-card">
                            <Text type="secondary" style={{ fontSize: 11.5, display: 'block', marginBottom: 8 }}>
                              {t('ui_channels.no_channel_warn')}
                            </Text>
                            {unassociated.length > 0 && (
                              <Dropdown
                                menu={{
                                  items: unassociated.map(c => ({
                                    key: c.id,
                                    label: (
                                      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 16, minWidth: 180 }}>
                                        <span>{c.name}</span>
                                        <div style={{ display: 'flex', gap: 4 }}>
                                          <span className="matrix-chip-p">P{c.priority ?? 0}</span>
                                          <span className="matrix-chip-w">W{c.weight ?? 1}</span>
                                        </div>
                                      </div>
                                    ),
                                    onClick: () => handleAddModelToChannel(c, item)
                                  }))
                                }}
                                trigger={['click']}
                              >
                                <Button type="primary" size="small" icon={<Plus style={{ width: 12, height: 12 }} />} style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                                  {t('ui_channels.link_channel')}
                                </Button>
                              </Dropdown>
                            )}
                          </div>
                        ) : (
                          <div className="matrix-channel-rows">
                            {item.channels.map(channel => {
                              const isActive = channel.status === 1;
                              const isHa = channel.provider_type === 'high_availability_group';

                              return (
                                <div 
                                  key={channel.id} 
                                  className={`matrix-channel-row ${isActive ? '' : 'disabled'}`}
                                  onClick={() => navigate(channelEditPath(adminPath, channel.id), { state: { from: 'model-display' } })}
                                  title={t('ui_channels.edit_channel')}
                                >
                                  {/* Left: Status & Name */}
                                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0, flex: 1 }}>
                                    <Tooltip title={isActive ? t('ui_channels.running') : t('ui_channels.stopped')}>
                                      <div className={`matrix-beacon-dot ${isActive ? 'online' : 'offline'}`} />
                                    </Tooltip>

                                    <button type="button" className="matrix-channel-name" aria-label={t('ui_channels.edit_channel') + ' · ' + channel.name}>
                                      {channel.name}
                                    </button>
                                  </div>

                                  {/* Right: Chips & Actions */}
                                  <div className="matrix-channel-chips">
                                    {isHa && (
                                      <Tooltip title={t('ui_channels.ha_failover')}>
                                        <span className="matrix-ha-badge">HA</span>
                                      </Tooltip>
                                    )}

                                    <Tooltip title={t('ui_channels.priority_value', { priority: channel.priority ?? 0 })}>
                                      <span className="matrix-chip-p">P{channel.priority ?? 0}</span>
                                    </Tooltip>

                                    <Tooltip title={t('ui_channels.weight_value', { weight: channel.weight ?? 1 })}>
                                      <span className="matrix-chip-w">W{channel.weight ?? 1}</span>
                                    </Tooltip>

                                    {/* Action Buttons */}
                                    <div className="matrix-channel-actions" onClick={e => e.stopPropagation()}>
                                      <Popconfirm
                                        title={t('ui_channels.unlink_confirm', { name: channel.name })}
                                        description={item.channels.length === 1 ? t('ui_channels.last_channel') : undefined}
                                        onConfirm={() => handleRemoveModelFromChannel(channel, item)}
                                        okText={t('common.remove')}
                                        cancelText={t('common.cancel')}
                                        okButtonProps={{ danger: true }}
                                      >
                                        <Tooltip title={t('ui_channels.unlink')}>
                                          <button type="button" className="matrix-action-btn" aria-label={t('ui_channels.unlink') + ' · ' + channel.name}>
                                            <X style={{ width: 10, height: 10 }} />
                                          </button>
                                        </Tooltip>
                                      </Popconfirm>
                                    </div>
                                  </div>
                                </div>
                              );
                            })}
                          </div>
                        )}
                      </div>
                    </div>

                    {/* Bottom: Bind Channel Dropdown */}
                    {item.channels.length > 0 && (
                      <div className="matrix-card-footer">
                        {unassociated.length > 0 ? (
                          <Dropdown
                            menu={{
                              items: unassociated.map(c => ({
                                key: c.id,
                                label: (
                                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 16, minWidth: 200, padding: '2px 0' }}>
                                    <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                                      <div className={`matrix-beacon-dot ${c.status === 1 ? 'online' : 'offline'}`} />
                                      <span style={{ fontWeight: 500 }}>{c.name}</span>
                                      {c.provider_type === 'high_availability_group' && (
                                        <span className="matrix-ha-badge">HA</span>
                                      )}
                                    </div>
                                    <div style={{ display: 'flex', gap: 4 }}>
                                      <span className="matrix-chip-p">P{c.priority ?? 0}</span>
                                      <span className="matrix-chip-w">W{c.weight ?? 1}</span>
                                    </div>
                                  </div>
                                ),
                                onClick: () => handleAddModelToChannel(c, item)
                              }))
                            }}
                            trigger={['click']}
                          >
                            <button className="matrix-bind-btn" type="button">
                              <Plus style={{ width: 11, height: 11 }} />
                              {t('ui_channels.link_new')}
                            </button>
                          </Dropdown>
                        ) : (
                          <div style={{ 
                            fontSize: 11, 
                            color: 'var(--ant-color-text-quaternary, #a1a1aa)', 
                            textAlign: 'center', 
                            padding: '3px 0',
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'center',
                            gap: 4
                          }}>
                            <CheckCircle2 style={{ color: 'var(--ant-color-text-secondary, #71717a)', width: 12, height: 12 }} />
                            {t('ui_channels.all_linked')}
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                </List.Item>
              );
            }}
          />
        )}
      </Spin>
    </div>
  );
};

export default ModelChannelsDisplay;
