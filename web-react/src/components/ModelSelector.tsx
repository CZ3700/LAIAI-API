/**
 * ModelSelector — 公共模型选择器组件（自加载数据）
 *
 * 功能：自动加载模型/服务商/类型数据、搜索、按官方服务商/API服务商/类型筛选、全选/清空、卡片式多选
 * 复用场景：渠道编辑页（选择模型）、用户编辑页（模型折扣设置）
 *
 * Props:
 *   - selectedMids: 已选模型的 mid 数组
 *   - onSelectionChange: 选中模型变更回调
 *   - onModelsLoaded: 模型数据加载完成回调（可选，父组件需要模型信息时使用）
 *   - allowDuplicateModelId: 是否允许同一 model_id 的多个 mid 同时选中
 *     - false（默认）: 渠道模式，同一 model_id 只能选一个 mid
 *     - true: 用户折扣模式，同一 model_id 的不同 mid 可独立选择
 *   - isLightTheme: 当前是否亮色主题
 *   - title: 自定义标题（默认"选择模型"）
 *
 * 修改记录：
 *   - 2026-05-22: 从 Channels.tsx 提炼为独立公共组件，支持 allowDuplicateModelId 模式
 *   - 2026-05-22: 新增 API 服务商筛选，标题与模型列表对齐（官方服务商/API服务商）
 *   - 2026-05-22: 数据加载内聚到组件内部，消除父组件冗余代码；筛选数量改为交叉实时计数
 */

import React, { useState, useMemo, useEffect } from 'react';
import { Input, Button, Space, Row, Col, Tag, Typography, Spin, Segmented, Tooltip } from 'antd';
import { useTranslation } from 'react-i18next';
import request from '../utils/request';
import { localizeClassificationName } from '../utils/language';
import { getModelGmid, modelMatchesKeyword, normalizeGmidQuery } from '../utils/modelKeywordMatch';
import ListPagination from './ListPagination';

const { Title, Text } = Typography;

interface ModelSelectorModel {
  mid: string;
  name: string;
  model_id: string;
  original_id?: string;
  model_id_alias?: string;
  provider_id?: number;
  api_provider_id?: number;
  type_id?: number;
  remark?: string;
  site_discount?: number;
  site_discount_enabled?: number;
  is_listed?: number;
  is_active?: number;
  library_kind?: string;
}

interface ModelSelectorProvider {
  id: number;
  name: string;
  name_en?: string;
  logo?: string;
}

interface ModelSelectorType {
  id: number;
  name: string;
  name_en?: string;
  logo?: string;
}

interface ModelSelectorProps {
  selectedMids: string[];
  onSelectionChange: (mids: string[]) => void;
  /** 模型数据加载完成回调，父组件可据此获取模型详情（如折扣面板显示模型名称） */
  onModelsLoaded?: (models: ModelSelectorModel[]) => void;
  /** false: 同一 model_id 只能选一个 mid（渠道模式）; true: 可选多个（用户折扣模式） */
  allowDuplicateModelId?: boolean;
  isLightTheme?: boolean;
  /** 自定义标题（默认"选择模型"） */
  title?: string;
  /** 只收窄面板里看得见的模型和筛选标签。不传则与原来一样。不影响 onModelsLoaded。 */
  includeModel?: (model: ModelSelectorModel) => boolean;
  /** 传入后列表按页显示。不传则一次列出当前筛选结果。 */
  pageSize?: number;
  /** 变更时强制重新拉取模型库列表 */
  refreshKey?: number;
  /** 标题栏右侧额外操作区 */
  headerExtra?: React.ReactNode;
  /** 是否同时允许切换并绑定「模型仓库」中未上架模型（渠道绑定场景启用） */
  enableLibrarySource?: boolean;
}

const ModelSelector: React.FC<ModelSelectorProps> = ({
  selectedMids,
  onSelectionChange,
  onModelsLoaded,
  allowDuplicateModelId = false,
  isLightTheme = false,
  title,
  includeModel,
  pageSize,
  refreshKey = 0,
  headerExtra,
  enableLibrarySource = false,
}) => {
  const { t, i18n } = useTranslation();
  const resolvedTitle = title || t('channels.select_models', '选择模型');
  // ── 组件内部数据加载 ──
  const [availableModels, setAvailableModels] = useState<ModelSelectorModel[]>([]);
  const [warehouseModels, setWarehouseModels] = useState<ModelSelectorModel[]>([]);
  const [sourceTab, setSourceTab] = useState<'listed' | 'library' | 'all'>('listed');
  const [allProviders, setAllProviders] = useState<ModelSelectorProvider[]>([]);
  const [allApiProviders, setAllApiProviders] = useState<ModelSelectorProvider[]>([]);
  const [allTypes, setAllTypes] = useState<ModelSelectorType[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    const fetchData = async () => {
      setLoading(true);
      try {
        const [modelsResp, libResp, providers, apiProviders, types] = await Promise.all([
          request.get('/models') as any,
          enableLibrarySource
            ? (request.get('/models', { params: { source: 'library' } }) as any).catch(() => ({ data: [] }))
            : Promise.resolve(null),
          request.get('/model-providers') as any,
          request.get('/model-api-providers') as any,
          request.get('/model-types') as any,
        ]);
        // 与模型列表和渠道页对齐：运营模型仅保留已激活项，仓库模式按需并入 unlisted 模型
        const rawModels: ModelSelectorModel[] = modelsResp?.data || modelsResp || [];
        const models = rawModels.filter((m: any) => m.is_active === 1);
        const listedMidSet = new Set(rawModels.map((m) => String(m.mid)));
        const rawLib: ModelSelectorModel[] = Array.isArray(libResp?.data) ? libResp.data : [];
        const unlisted = enableLibrarySource
          ? rawLib.filter((m) => m.library_kind === 'unlisted' && !listedMidSet.has(String(m.mid)))
          : [];
        setAvailableModels(models);
        setWarehouseModels(unlisted);
        setAllProviders((providers || []).filter((p: any) => p.is_active));
        setAllApiProviders((apiProviders || []).filter((p: any) => p.is_active));
        setAllTypes((types || []).filter((t: any) => t.is_active));
        // 通知父组件模型数据已加载（含仓库模型，确保渠道保存与回显能识别 MID <-> model_id）
        onModelsLoaded?.(enableLibrarySource ? [...rawModels, ...unlisted] : rawModels);
      } catch (e) {
        console.error('ModelSelector: 数据加载失败', e);
      } finally {
        setLoading(false);
      }
    };
    fetchData();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshKey, enableLibrarySource]);

  // ── 筛选状态 ──
  const [modelSearch, setModelSearch] = useState('');
  const [selectedProvider, setSelectedProvider] = useState<number | null>(null);
  const [selectedApiProvider, setSelectedApiProvider] = useState<number | null>(null);
  const [selectedType, setSelectedType] = useState<number | null>(null);
  const [page, setPage] = useState(1);

  const allLoadedModels = useMemo(
    () => (enableLibrarySource ? [...availableModels, ...warehouseModels] : availableModels),
    [enableLibrarySource, availableModels, warehouseModels],
  );

  const groupCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const m of allLoadedModels) {
      const orig = (m.original_id || '').trim();
      if (!orig) continue;
      counts.set(orig, (counts.get(orig) || 0) + 1);
    }
    return counts;
  }, [allLoadedModels]);

  const activeSourceModels = useMemo(() => {
    if (!enableLibrarySource || sourceTab === 'listed') return availableModels;
    if (sourceTab === 'library') return warehouseModels;
    return allLoadedModels;
  }, [enableLibrarySource, sourceTab, availableModels, warehouseModels, allLoadedModels]);

  const scopeModels = useMemo(() => {
    if (!includeModel) return activeSourceModels;
    return activeSourceModels.filter(includeModel);
  }, [activeSourceModels, includeModel]);

  // 已选模型的 model_id 集合（用于 allowDuplicateModelId=false 时禁止重复）
  const selectedModelIds = useMemo(() => {
    return selectedMids.map(mid => {
      const m = allLoadedModels.find(model => model.mid === mid);
      return m ? m.model_id : mid;
    });
  }, [selectedMids, allLoadedModels]);

  /** 基础筛选：仅搜索关键词（所有维度共用，支持 GMID） */
  const searchFiltered = useMemo(() => {
    if (!modelSearch.trim()) return scopeModels;
    return scopeModels.filter(m => modelMatchesKeyword(m, modelSearch));
  }, [scopeModels, modelSearch]);

  const warehouseMatchCount = useMemo(() => {
    if (!enableLibrarySource || sourceTab !== 'listed' || !modelSearch.trim()) return 0;
    const base = includeModel ? warehouseModels.filter(includeModel) : warehouseModels;
    return base.filter(m => modelMatchesKeyword(m, modelSearch)).length;
  }, [enableLibrarySource, sourceTab, modelSearch, warehouseModels, includeModel]);

  /**
   * 交叉筛选计数：每个维度的数量基于"排除自身维度、保留其他维度筛选"的结果
   * 确保选中"视频"类型后，服务商的数量只统计视频类的模型
   */
  const providerCountBase = useMemo(() => {
    return searchFiltered.filter(m => {
      if (selectedApiProvider != null && m.api_provider_id !== selectedApiProvider) return false;
      if (selectedType != null && m.type_id !== selectedType) return false;
      return true;
    });
  }, [searchFiltered, selectedApiProvider, selectedType]);

  const apiProviderCountBase = useMemo(() => {
    return searchFiltered.filter(m => {
      if (selectedProvider != null && m.provider_id !== selectedProvider) return false;
      if (selectedType != null && m.type_id !== selectedType) return false;
      return true;
    });
  }, [searchFiltered, selectedProvider, selectedType]);

  const typeCountBase = useMemo(() => {
    return searchFiltered.filter(m => {
      if (selectedProvider != null && m.provider_id !== selectedProvider) return false;
      if (selectedApiProvider != null && m.api_provider_id !== selectedApiProvider) return false;
      return true;
    });
  }, [searchFiltered, selectedProvider, selectedApiProvider]);

  // 最终筛选结果：所有条件叠加
  const filteredModels = useMemo(() => {
    return searchFiltered.filter(m => {
      if (selectedProvider != null && m.provider_id !== selectedProvider) return false;
      if (selectedApiProvider != null && m.api_provider_id !== selectedApiProvider) return false;
      if (selectedType != null && m.type_id !== selectedType) return false;
      return true;
    });
  }, [searchFiltered, selectedProvider, selectedApiProvider, selectedType]);

  useEffect(() => {
    setPage(1);
  }, [modelSearch, selectedProvider, selectedApiProvider, selectedType, includeModel, sourceTab]);

  const safePage = pageSize
    ? Math.min(page, Math.max(1, Math.ceil(filteredModels.length / pageSize)))
    : 1;
  const shownModels = pageSize
    ? filteredModels.slice((safePage - 1) * pageSize, safePage * pageSize)
    : filteredModels;

  // 全选当前筛选结果
  const handleSelectAll = () => {
    const newSelection = [...selectedMids];
    const currentSelectedModelIds = new Set(selectedModelIds);

    filteredModels.forEach(m => {
      if (allowDuplicateModelId) {
        if (!newSelection.includes(m.mid)) {
          newSelection.push(m.mid);
        }
      } else {
        if (!currentSelectedModelIds.has(m.model_id) && !newSelection.includes(m.mid)) {
          newSelection.push(m.mid);
          currentSelectedModelIds.add(m.model_id);
        }
      }
    });

    onSelectionChange(newSelection);
  };

  /** 渲染一行筛选标签（公共函数，消除重复代码） */
  const renderFilterRow = (
    label: string,
    items: { id: number; name: string; name_en?: string; logo?: string }[],
    selected: number | null,
    onSelect: (id: number | null) => void,
    countBase: ModelSelectorModel[],
    countField: 'provider_id' | 'api_provider_id' | 'type_id',
  ) => (
    <div style={{ display: 'flex', alignItems: 'flex-start', gap: 8 }}>
      <Text type="secondary" style={{ fontSize: 12, paddingTop: 3, width: 76, whiteSpace: 'nowrap', flexShrink: 0 }}>{label}</Text>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
        <div
          onClick={() => onSelect(null)}
          style={{
            padding: '1px 10px', borderRadius: 10, fontSize: 12,
            backgroundColor: selected === null ? '#1677ff' : 'transparent',
            color: selected === null ? '#fff' : 'var(--text-secondary)',
            border: `1px solid ${selected === null ? '#1677ff' : (isLightTheme ? '#e5e4e7' : 'rgba(255,255,255,0.15)')}`,
            cursor: 'pointer', transition: 'all 0.2s',
          }}
        >{t('common.all', '全部')}</div>
        {items.map(p => {
          const hasModels = scopeModels.some(m => m[countField] === p.id);
          if (!hasModels && selected !== p.id) return null;
          // 交叉筛选后的实时计数
          const count = countBase.filter(m => m[countField] === p.id).length;
          const isSelected = selected === p.id;
          return (
            <div
              key={p.id}
              onClick={() => onSelect(p.id)}
              style={{
                padding: '1px 10px', borderRadius: 10, fontSize: 12,
                backgroundColor: isSelected ? '#1677ff' : 'transparent',
                color: isSelected ? '#fff' : 'var(--text)',
                border: `1px solid ${isSelected ? '#1677ff' : (isLightTheme ? '#e5e4e7' : 'rgba(255,255,255,0.15)')}`,
                cursor: 'pointer', display: 'flex', alignItems: 'center', gap: 4, transition: 'all 0.2s',
              }}
            >
              {p.logo && <img src={`/assets/icons/lobe/${p.logo}.svg`} alt="" style={{ width: 12, height: 12 }} onError={e => { (e.target as HTMLImageElement).style.display = 'none'; }} />}
              <span>{localizeClassificationName(p, i18n.language, t)} <span style={{ opacity: isSelected ? 0.8 : 0.45, fontSize: 11, marginLeft: 2 }}>{count}</span></span>
            </div>
          );
        })}
      </div>
    </div>
  );

  if (loading) {
    return (
      <div style={{ display: 'flex', justifyContent: 'center', alignItems: 'center', minHeight: 200 }}>
        <Spin tip={t('models.loading_data', '加载模型数据...')}><div style={{ padding: 40 }} /></Spin>
      </div>
    );
  }

  return (
    <div style={{ animation: 'fadeIn 0.2s' }}>
      {/* 标题和操作栏 */}
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 16, gap: 8, flexWrap: 'wrap' }}>
        <Space wrap size={10} align="center">
          <Title level={4} style={{ margin: 0 }}>{resolvedTitle}</Title>
          {enableLibrarySource && (
            <Segmented
              size="small"
              value={sourceTab}
              onChange={(val) => setSourceTab(val as 'listed' | 'library' | 'all')}
              options={[
                { label: `运营模型 (${availableModels.length})`, value: 'listed' },
                { label: `模型仓库 (${warehouseModels.length})`, value: 'library' },
                { label: `全部 (${allLoadedModels.length})`, value: 'all' },
              ]}
            />
          )}
        </Space>
        <Space wrap>
          {headerExtra}
          <Input.Search
            placeholder={t('models.search_name_or_id', '搜索名称 / ID / MID / GMID')}
            value={modelSearch}
            onChange={(e) => setModelSearch(e.target.value)}
            style={{ width: 220 }}
            allowClear
          />
          <Button onClick={handleSelectAll}>{t('common.select_all', '全选')}</Button>
          <Button onClick={() => onSelectionChange([])} disabled={selectedMids.length === 0}>{t('common.clear', '清空')}</Button>
        </Space>
      </div>

      {/* 筛选面板 */}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 10, marginBottom: 16, padding: '12px', background: isLightTheme ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.02)', borderRadius: 6 }}>
        {renderFilterRow(t('models.provider', '官方服务商'), allProviders, selectedProvider, setSelectedProvider, providerCountBase, 'provider_id')}
        {allApiProviders.length > 0 &&
          renderFilterRow(t('models.api_provider', 'API服务商'), allApiProviders, selectedApiProvider, setSelectedApiProvider, apiProviderCountBase, 'api_provider_id')
        }
        {renderFilterRow(t('models.type', '类型'), allTypes, selectedType, setSelectedType, typeCountBase, 'type_id')}
      </div>

      {/* 模型卡片列表 */}
      <div style={{ maxHeight: pageSize ? undefined : 600, overflowY: pageSize ? undefined : 'auto', paddingRight: 8, marginTop: 12 }}>
        {filteredModels.length === 0 && warehouseMatchCount > 0 && (
          <div style={{ padding: '20px 16px', marginBottom: 12, textAlign: 'center', borderRadius: 8, border: '1px dashed rgba(22,119,255,0.4)', background: 'rgba(22,119,255,0.05)' }}>
            <Text type="secondary" style={{ display: 'block', marginBottom: 8 }}>
              运营模型中暂无匹配项，但在「模型仓库」中找到 {warehouseMatchCount} 个匹配模型（绑定并保存渠道后自动上架）。
            </Text>
            <Button type="primary" size="small" onClick={() => setSourceTab('library')}>
              切换至模型仓库查看并绑定 ({warehouseMatchCount})
            </Button>
          </div>
        )}
        <Row gutter={[12, 12]}>
          {shownModels.map((m) => {
            const isModelIdSelected = selectedModelIds.includes(m.model_id);
            const isCurrentMidSelected = selectedMids.includes(m.mid);
            const isDisabled = !allowDuplicateModelId && isModelIdSelected && !isCurrentMidSelected;
            const origId = (m.original_id || '').trim();
            const gmid = getModelGmid(origId);
            const groupCount = origId ? (groupCounts.get(origId) || 0) : 0;
            const showGmid = Boolean(gmid) && (groupCount > 1 || Boolean(normalizeGmidQuery(modelSearch)));
            const isWarehouse = m.library_kind === 'unlisted' || m.is_listed === 0;
            return (
              <Col xs={24} sm={12} lg={12} key={m.mid}>
                <div
                  onClick={() => {
                    if (isDisabled) return;
                    const next = isCurrentMidSelected
                      ? selectedMids.filter(id => id !== m.mid)
                      : [...selectedMids, m.mid];
                    onSelectionChange(next);
                  }}
                  style={{
                    padding: '8px 12px', borderRadius: 6,
                    border: isCurrentMidSelected ? '1px solid var(--text)' : (isLightTheme ? '1px solid #e5e4e7' : '1px solid rgba(255,255,255,0.08)'),
                    background: isCurrentMidSelected ? (isLightTheme ? 'rgba(0,0,0,0.04)' : 'rgba(255,255,255,0.08)') : 'transparent',
                    cursor: isDisabled ? 'not-allowed' : 'pointer',
                    opacity: isDisabled ? 0.5 : 1,
                    display: 'flex', alignItems: 'center', gap: 8, transition: 'all 0.2s',
                  }}
                >
                  <div style={{ flex: 1, minWidth: 0 }}>
                    <div style={{ fontWeight: 500, fontSize: 14, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                      {m.name}
                      {m.remark && <span style={{ fontSize: 12, color: 'var(--text-secondary)', fontWeight: 'normal', marginLeft: 6 }}>({m.remark})</span>}
                    </div>
                    <div style={{ fontSize: 12, color: 'var(--text)', whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>{m.model_id}</div>
                    <div style={{ fontSize: 11, color: 'var(--text-secondary)', marginTop: 2, display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 4 }}>
                      <span>MID: {m.mid}</span>
                      {showGmid && (
                        <Tag style={{ margin: 0, padding: '0 4px', fontSize: 10, lineHeight: '14px', border: 'none', background: isLightTheme ? 'rgba(0,0,0,0.05)' : 'rgba(255,255,255,0.1)', color: 'var(--text-secondary)' }}>
                          GMID: {gmid}
                        </Tag>
                      )}
                      {isWarehouse && (
                        <Tooltip title="来自模型仓库，勾选并保存渠道后将自动上架至运营模型">
                          <Tag color="blue" style={{ margin: 0, padding: '0 4px', fontSize: 10, lineHeight: '14px' }}>
                            模型仓库
                          </Tag>
                        </Tooltip>
                      )}
                      {m.provider_id && <Tag style={{ margin: 0, padding: '0 4px', fontSize: 10, lineHeight: '14px', border: 'none', background: isLightTheme ? 'rgba(0,0,0,0.04)' : 'rgba(255,255,255,0.08)' }}>{localizeClassificationName(allProviders.find(p => p.id === m.provider_id), i18n.language, t) || m.provider_id}</Tag>}
                      {m.type_id && <Tag style={{ margin: 0, padding: '0 4px', fontSize: 10, lineHeight: '14px', border: 'none', background: isLightTheme ? 'rgba(22,119,255,0.08)' : 'rgba(22,119,255,0.15)', color: '#1677ff' }}>{localizeClassificationName(allTypes.find(tp => tp.id === m.type_id), i18n.language, t) || m.type_id}</Tag>}
                    </div>
                  </div>
                </div>
              </Col>
            );
          })}
        </Row>
      </div>
      {pageSize ? (
        <ListPagination
          style={{ marginTop: 16, textAlign: 'right' }}
          current={safePage}
          pageSize={pageSize}
          total={filteredModels.length}
          showSizeChanger={false}
          onChange={(next) => setPage(next)}
        />
      ) : null}
    </div>
  );
};

export default ModelSelector;
