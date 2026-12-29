import React, { useState, useMemo, useEffect } from 'react';
import { Input, Button, Empty, Typography, Spin, Segmented, Alert } from 'antd';
import { useTranslation } from 'react-i18next';
import request from '../utils/request';
import { localizeClassificationName } from '../utils/language';
import { getModelGmid, modelMatchesKeyword, normalizeGmidQuery } from '../utils/modelKeywordMatch';
import { Check, Search } from 'lucide-react';
import ClassificationFilter from './Models/ClassificationFilter';
import { addMatches, filterOptions } from './Models/selection';
import './Models/modelSelector.css';
import ListPagination from './ListPagination';

const { Title } = Typography;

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
  hideTitle?: boolean;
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
  hideTitle = false,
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
  const [loadFailed, setLoadFailed] = useState(false);
  const [retry, setRetry] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const fetchData = async () => {
      setLoadFailed(false);
      setLoading(true);
      try {
        const [modelsResp, libResp, providers, apiProviders, types] = await Promise.all([
          request.get('/models', { signal }) as any,
          enableLibrarySource
            ? request.get('/models', { params: { source: 'library' }, signal }) as any
            : Promise.resolve(null),
          request.get('/model-providers', { signal }) as any,
          request.get('/model-api-providers', { signal }) as any,
          request.get('/model-types', { signal }) as any,
        ]);
        if (signal.aborted) return;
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
      } catch {
        if (!signal.aborted) setLoadFailed(true);
      } finally {
        if (!signal.aborted) setLoading(false);
      }
    };
    void fetchData();
    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshKey, enableLibrarySource, retry]);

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
      if (selectedApiProvider != null && (m.api_provider_id ?? 0) !== selectedApiProvider) return false;
      if (selectedType != null && (m.type_id ?? 0) !== selectedType) return false;
      return true;
    });
  }, [searchFiltered, selectedApiProvider, selectedType]);

  const apiProviderCountBase = useMemo(() => {
    return searchFiltered.filter(m => {
      if (selectedProvider != null && (m.provider_id ?? 0) !== selectedProvider) return false;
      if (selectedType != null && (m.type_id ?? 0) !== selectedType) return false;
      return true;
    });
  }, [searchFiltered, selectedProvider, selectedType]);

  const typeCountBase = useMemo(() => {
    return searchFiltered.filter(m => {
      if (selectedProvider != null && (m.provider_id ?? 0) !== selectedProvider) return false;
      if (selectedApiProvider != null && (m.api_provider_id ?? 0) !== selectedApiProvider) return false;
      return true;
    });
  }, [searchFiltered, selectedProvider, selectedApiProvider]);

  // 最终筛选结果：所有条件叠加
  const filteredModels = useMemo(() => {
    return searchFiltered.filter(m => {
      if (selectedProvider != null && (m.provider_id ?? 0) !== selectedProvider) return false;
      if (selectedApiProvider != null && (m.api_provider_id ?? 0) !== selectedApiProvider) return false;
      if (selectedType != null && (m.type_id ?? 0) !== selectedType) return false;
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

  const providers = filterOptions('provider_id', allProviders, scopeModels, providerCountBase, selectedProvider);
  const apiProviders = filterOptions('api_provider_id', allApiProviders, scopeModels, apiProviderCountBase, selectedApiProvider);
  const types = filterOptions('type_id', allTypes, scopeModels, typeCountBase, selectedType);
  const hasFilters = providers.length + apiProviders.length + types.length > 0;
  const allSelected = new Set(selectedMids);
  const selectedIds = new Set(selectedModelIds);
  const nextSelection = addMatches(selectedMids, selectedModelIds, filteredModels, allowDuplicateModelId);

  if (loadFailed) {
    return (
      <Alert
        type="error" title={t('common.fetch_failed')}
        action={<Button onClick={() => setRetry(n => n + 1)}>{t('common.try_again')}</Button>}
      />
    );
  }

  if (loading) {
    return (
      <div style={{ display: 'flex', justifyContent: 'center', alignItems: 'center', minHeight: 200 }}>
        <Spin tip={t('models.loading_data', '加载模型数据...')}><div style={{ padding: 40 }} /></Spin>
      </div>
    );
  }

  return (
    <div className="model-selector">
      {!hideTitle && <Title level={4}>{resolvedTitle}</Title>}
      {enableLibrarySource && (
        <Segmented
          value={sourceTab}
          onChange={val => setSourceTab(val as typeof sourceTab)}
          options={[
            { label: t('models.source_custom') + ' (' + availableModels.length + ')', value: 'listed' },
            { label: t('models.source_system') + ' (' + warehouseModels.length + ')', value: 'library' },
            { label: t('common.all') + ' (' + allLoadedModels.length + ')', value: 'all' },
          ]}
        />
      )}
      <div className="model-select-tools">
        <Input
          prefix={<Search size={15} />}
          placeholder={t('models.search_name_or_id')}
          aria-label={t('models.search_name_or_id')}
          value={modelSearch}
          onChange={e => setModelSearch(e.target.value)}
          onPressEnter={e => e.preventDefault()}
          allowClear
        />
        {headerExtra}
        <span className="model-select-shortcuts">
          <Button type="text" disabled={nextSelection.length === selectedMids.length} onClick={() => onSelectionChange(nextSelection)}>
            {t('common.select_all')}
          </Button>
          <Button type="text" disabled={!selectedMids.length} onClick={() => onSelectionChange([])}>
            {t('common.clear')}{selectedMids.length > 0 && ' (' + selectedMids.length + ')'}
          </Button>
        </span>
      </div>
      {hasFilters && (
        <ClassificationFilter
          compact hideEmpty
          providers={providers} apiProviders={apiProviders} types={types}
          selectedProvider={selectedProvider} selectedApiProvider={selectedApiProvider} selectedType={selectedType}
          onProviderChange={setSelectedProvider} onApiProviderChange={setSelectedApiProvider} onTypeChange={setSelectedType}
        />
      )}
      {filteredModels.length === 0 && (
        warehouseMatchCount > 0 ? (
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('models.warehouse_matches', { count: warehouseMatchCount })}>
            <Button type="primary" onClick={() => {
              setSourceTab('library');
              setSelectedProvider(null);
              setSelectedApiProvider(null);
              setSelectedType(null);
            }}>
              {t('models.source_system')}
            </Button>
          </Empty>
        ) : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('models.no_match_in_picker')} />
      )}
      <div className="model-select-list" data-paged={!!pageSize}>
        {shownModels.map(model => {
          const selected = allSelected.has(model.mid);
          const original = (model.original_id || '').trim();
          const gmid = getModelGmid(original);
          const showGmid = gmid && ((groupCounts.get(original) ?? 0) > 1 || normalizeGmidQuery(modelSearch));
          const warehouse = model.library_kind === 'unlisted' || model.is_listed === 0;
          const provider = allProviders.find(item => item.id === model.provider_id);
          const type = allTypes.find(item => item.id === model.type_id);
          return (
            <button
              type="button"
              className="model-select-item"
              key={model.mid}
              aria-pressed={selected}
              disabled={!allowDuplicateModelId && !selected && selectedIds.has(model.model_id)}
              onClick={() => onSelectionChange(selected
                ? selectedMids.filter(id => id !== model.mid)
                : [...selectedMids, model.mid])}
            >
              <strong>{model.name || model.model_id}</strong>
              {model.name && model.model_id !== model.name && <code>{model.model_id}</code>}
              {model.remark && <span>{model.remark}</span>}
              <small>
                <span>MID {model.mid}</span>
                {showGmid && <span>GMID {gmid}</span>}
                {provider && <span>{localizeClassificationName(provider, i18n.language, t)}</span>}
                {type && <span>{localizeClassificationName(type, i18n.language, t)}</span>}
              </small>
              {warehouse && <span className="model-select-note">{t('models.warehouse_publish')}</span>}
              {selected && <Check size={17} aria-hidden="true" />}
            </button>
          );
        })}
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
