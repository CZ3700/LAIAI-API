import React, { useEffect, useState, useMemo, useRef } from 'react';
import { Table, Button, Space, Tag, Modal, Form, Input, InputNumber, message, Popconfirm, Card, Typography, Select, Row, Col, Switch, Grid, Radio, Empty, Tooltip, Checkbox, Segmented, Alert } from 'antd';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';
import ListPagination, { listPagination, useListPager } from '../../components/ListPagination';
import { PlusOutlined, EditOutlined, DeleteOutlined, SearchOutlined, RightOutlined, CloseOutlined, FilterOutlined, FolderOutlined, UnorderedListOutlined, SettingOutlined, CheckSquareOutlined, CheckCircleOutlined, StopOutlined, FileTextOutlined, FileOutlined, CloudUploadOutlined, CloudDownloadOutlined, CopyOutlined, SyncOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { isTextModelType, localizeClassificationName, localizeFeatureTag } from '../../utils/language';
import { useLocation, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { isAxiosError } from 'axios';
import request from '../../utils/request';
import { changedSurcharge, copyModelId, finishModelWrites, modelMultiplier, keepUnchangedRules, modelWritePath, preDeduction, readForwardIds, toggleForwardId } from './modelEditor';
import { QueryGuard, isRequestAborted } from '../../utils/queryGuard';
import { getModelGmid, modelMatchesKeyword, normalizeGmidQuery } from '../../utils/modelKeywordMatch';
import { buildClassificationParams, unclassifiedChip, type ModelSourceFilter } from '../../utils/classificationParams';
import useSettingsStore from '../../store/settings';
import { type ModelModel } from '../../types';
import ClassificationFilter from '../../components/Models/ClassificationFilter';
import ClassificationManager from '../../components/Models/ClassificationManager';
import IconPicker from '../../components/IconPicker';
import RateDisplay, { isClaudeRule } from './RateDisplay';
import ModelMultipliers from './ModelMultipliers';
import { modelRateNumber } from '../../utils/modelRateNumber';
import { billingRulesEditPath, billingRulesNewPath, forwardRulesNewPath, modelEditPath, modelListPath, modelNewPath } from './modelPaths';
import { ModelChoice, EditorOptions, ReloadChoices, useRefreshOnReturn } from '../../components/Models/EditorOptions';
import { useThemeStore } from '../../store/theme';
import SmartSvgIcon from '../../components/SmartSvgIcon';
import { Image as ImageIcon, Video, AudioLines, Type, Cuboid, ListOrdered, Sparkles } from 'lucide-react';
import { imageFeatureOptions, normalizeImageFeatureAttrs } from '../Plugins/components/scheme/modelFeatures';


const { Title, Text } = Typography;

const renderTypeSystemIcon = (name: string, size = 18) => {
  const lowerName = (name || '').toLowerCase();
  if (lowerName.includes('封装') || lowerName.includes('encapsulation')) return <Sparkles size={size} />;
  if (lowerName.includes('图片') || lowerName.includes('image')) return <ImageIcon size={size} />;
  if (lowerName.includes('视频') || lowerName.includes('video')) return <Video size={size} />;
  if (lowerName.includes('音频') || lowerName.includes('audio')) return <AudioLines size={size} />;
  if (isTextModelType(lowerName)) return <Type size={size} />;
  if (lowerName.includes('embedding') || lowerName.includes('向量')) return <Cuboid size={size} />;
  if (lowerName.includes('rerank') || lowerName.includes('排序')) return <ListOrdered size={size} />;
  return null;
}

function modelRowKey(record: ModelModel) {
  return JSON.stringify([record.library_kind, record.id, record.mid, record.model_id]);
}

const ResizableHeaderCell = (props: any) => {
  const { onResize, width: initialWidth, minWidth, ...restProps } = props;
  const thRef = useRef<HTMLTableCellElement>(null);

  const handleMouseDown = (e: React.MouseEvent) => {
    e.stopPropagation();
    e.preventDefault();
    if (!thRef.current) return;
    
    const startX = e.clientX;
    const startWidth = thRef.current.getBoundingClientRect().width;

    const doDrag = (moveEvent: MouseEvent) => {
      document.body.style.userSelect = 'none';
      document.body.style.cursor = 'col-resize';
      const deltaX = moveEvent.clientX - startX;
      const newWidth = Math.max(minWidth || 60, startWidth + deltaX);
      if (onResize) {
        onResize(null, { size: { width: newWidth } });
      }
    };

    const stopDrag = () => {
      document.body.style.userSelect = '';
      document.body.style.cursor = '';
      document.removeEventListener('mousemove', doDrag);
      document.removeEventListener('mouseup', stopDrag);
    };

    document.addEventListener('mousemove', doDrag);
    document.addEventListener('mouseup', stopDrag);
  };

  if (!initialWidth) {
    return <th {...restProps} />;
  }

  return (
    <th 
      {...restProps} 
      ref={thRef}
      style={{ 
        ...restProps.style, 
        width: initialWidth,
        position: 'relative',
        overflow: 'hidden',
        textOverflow: 'ellipsis',
        whiteSpace: 'nowrap'
      }}
    >
      <div style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', paddingRight: 10 }}>
        {restProps.children}
      </div>
      <div
        onMouseDown={handleMouseDown}
        onClick={(e) => e.stopPropagation()}
        style={{
          position: 'absolute',
          right: 0,
          top: 0,
          bottom: 0,
          width: 6,
          cursor: 'col-resize',
          zIndex: 100,
          userSelect: 'none'
        }}
        className="resizable-trigger"
      />
    </th>
  );
};
const { Option } = Select;
const { useBreakpoint } = Grid;

const renderModelLogo = (logo?: string | null, fallbackName?: string) => {
  if (logo) {
    return (
      <div style={{ 
        width: 32, height: 32, borderRadius: 8, 
        background: 'rgba(128,128,128,0.05)', 
        display: 'flex', alignItems: 'center', justifyContent: 'center',
        border: '1px solid rgba(128,128,128,0.15)',
        flexShrink: 0
      }}>
        <SmartSvgIcon
          src={`/assets/icons/lobe/${logo}.svg`}
          alt=""
          style={{ width: 20, height: 20, objectFit: 'contain' }}
          onError={e => { (e.target as HTMLImageElement).style.display = 'none'; }}
        />
      </div>
    );
  }
  return (
    <div style={{ 
      width: 32, height: 32, borderRadius: 8, 
      background: 'rgba(128,128,128,0.04)', 
      display: 'flex', alignItems: 'center', justifyContent: 'center',
      border: '1px dashed rgba(128,128,128,0.2)',
      color: 'var(--text-secondary, #8c8c8c)',
      flexShrink: 0,
      fontSize: 14,
      fontWeight: 'bold',
      textTransform: 'uppercase'
    }}>
      {(fallbackName || 'M').charAt(0)}
    </div>
  );
};

// ===== 分组展示组件 =====
type ModelGroupInfo = { key: string; model_id: string; children: ModelModel[]; count: number };

const GroupedModelTable: React.FC<{
  group: ModelGroupInfo;
  columns: any[];
  isLight: boolean;
  forceCollapsed?: boolean;
  onRefresh?: () => void;
  setModels?: React.Dispatch<React.SetStateAction<ModelModel[]>>;
  isBatchEditMode?: boolean;
  selectedRowKeys?: React.Key[];
  setSelectedRowKeys?: React.Dispatch<React.SetStateAction<React.Key[]>>;
  isLibrary?: boolean;
  onOpenGroupSettings?: (group: ModelGroupInfo) => void;
}> = ({
  group,
  columns,
  isLight,
  forceCollapsed,
  onRefresh,
  setModels,
  isBatchEditMode,
  selectedRowKeys = [],
  setSelectedRowKeys,
  isLibrary,
  onOpenGroupSettings,
}) => {
  const { t } = useTranslation();
  const [expanded, setExpanded] = useState(true);

  useEffect(() => {
    if (forceCollapsed) {
      setExpanded(false);
    } else {
      setExpanded(true);
    }
  }, [forceCollapsed]);

  const firstChild = group.children[0];
  const groupDesc = firstChild?.description || '';

  const applyGroupPatch = async (patch: { is_active?: number; enable_log_content?: number }) => {
    const rows = new Set(group.children.map(modelRowKey));
    setModels?.(prev => prev.map(m => (rows.has(modelRowKey(m)) ? { ...m, ...patch } : m)));
    try {
      await finishModelWrites(group.children.map(model => request.put(modelWritePath(model), patch)));
    } catch (err) {
      console.error(err);
      onRefresh?.();
    }
  };

  return (
    <div 
      style={{ 
        marginBottom: 16,
        borderRadius: 16,
        border: isLight ? '1px solid #d9d9d9' : '1px solid #303030',
        background: isLight ? '#ffffff' : '#141414',
        boxShadow: isLight ? '0 2px 8px rgba(0,0,0,0.04)' : '0 2px 8px rgba(0,0,0,0.2)',
        transition: 'all 0.4s cubic-bezier(0.175, 0.885, 0.32, 1.275)',
        transform: 'scale(1)',
        overflow: 'hidden',
        position: 'relative'
      }}
      onMouseEnter={(e) => {
        if (!expanded) {
          e.currentTarget.style.transform = 'translateY(-2px) scale(1.002)';
          e.currentTarget.style.boxShadow = isLight ? '0 12px 24px rgba(0,0,0,0.08)' : '0 12px 24px rgba(0,0,0,0.2)';
          e.currentTarget.style.borderColor = isLight ? '#d9d9d9' : '#404040';
        }
      }}
      onMouseLeave={(e) => {
        if (!expanded) {
          e.currentTarget.style.transform = 'scale(1)';
          e.currentTarget.style.boxShadow = '0 2px 8px rgba(0,0,0,0.04)';
          e.currentTarget.style.borderColor = isLight ? '#d9d9d9' : '#303030';
        }
      }}
    >

      {/* 组头 */}
      <div
        onClick={() => setExpanded(!expanded)}
        style={{
          display: 'flex', alignItems: 'center', gap: 12,
          padding: '10px 16px', cursor: 'pointer',
          background: expanded ? (isLight ? '#fafafa' : '#1a1a1a') : 'transparent',
          borderBottom: expanded ? (isLight ? '1px solid #f0f0f0' : '1px solid #303030') : '1px solid transparent',
          transition: 'all 0.3s ease',
          userSelect: 'none',
        }}
      >
        <span style={{ 
          color: expanded ? (isLight ? '#000' : '#fff') : '#8c8c8c', 
          fontSize: 14, 
          transition: 'all 0.4s cubic-bezier(0.68, -0.55, 0.265, 1.55)', 
          transform: expanded ? 'rotate(90deg)' : 'rotate(0deg)',
          display: 'flex', alignItems: 'center', justifyContent: 'center',
          width: 24, height: 24, borderRadius: '50%',
          background: expanded ? (isLight ? 'rgba(0,0,0,0.06)' : 'rgba(255,255,255,0.1)') : 'transparent',
        }}>
          <RightOutlined />
        </span>

        {/* Logo */}
        <div style={{ display: 'flex', alignItems: 'center', gap: 16, flex: 1, minWidth: 0 }}>
          <div style={{ 
            padding: 4, borderRadius: 12, 
            background: isLight ? '#fff' : '#141414',
            boxShadow: isLight ? '0 2px 8px rgba(0,0,0,0.06)' : '0 2px 8px rgba(0,0,0,0.2)',
            border: isLight ? '1px solid #f0f0f0' : '1px solid #303030'
          }}>
            {renderModelLogo(group.children.find(m => m.logo)?.logo || firstChild.logo, firstChild.name || group.model_id)}
          </div>

          <div style={{ display: 'flex', flexDirection: 'column', gap: 2, minWidth: 0 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
              <span style={{ 
                fontFamily: 'var(--font-family, Inter, sans-serif)', 
                fontSize: 16, 
                fontWeight: 700, 
                color: 'var(--text-color, inherit)',
                letterSpacing: '-0.3px'
              }}>
                {group.model_id}
              </span>
              <span style={{
                fontSize: 12, fontWeight: 500, lineHeight: '20px',
                padding: '0 8px', borderRadius: 4,
                background: isLight ? '#f5f5f5' : '#1f1f1f', 
                color: isLight ? '#595959' : '#a6a6a6',
                border: isLight ? '1px solid #e8e8e8' : '1px solid #303030'
              }}>
                GMID: {getModelGmid(group.model_id)}
              </span>
              <span style={{
                fontSize: 12, fontWeight: 500, lineHeight: '20px',
                padding: '0 8px', borderRadius: 4,
                background: isLight ? '#f5f5f5' : '#1f1f1f', 
                color: isLight ? '#595959' : '#a6a6a6',
                border: isLight ? '1px solid #e8e8e8' : '1px solid #303030'
              }}>
                {t('ui_models.variants', { count: group.count })}
              </span>
            </div>


            {groupDesc && (
              <div 
                style={{ 
                  fontSize: 12, 
                  color: 'var(--text-secondary, #8c8c8c)', 
                  marginTop: 4, 
                  whiteSpace: 'nowrap', 
                  overflow: 'hidden', 
                  textOverflow: 'ellipsis', 
                  maxWidth: '500px'
                }}
                title={groupDesc}
              >
                {groupDesc}
              </div>
            )}
          </div>
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: 10, paddingRight: 8, flexShrink: 0 }} onClick={(e) => e.stopPropagation()}>
          <Tooltip title={t('ui_models.edit_group_description')}>
            <Button
              type="text"
              aria-label={t('ui_models.edit_group_description')}
              icon={<SettingOutlined style={{ fontSize: 16 }} />}
              onClick={(e) => {
                e.preventDefault();
                e.stopPropagation();
                onOpenGroupSettings?.(group);
              }}
              style={{ 
                display: 'flex', 
                alignItems: 'center', 
                justifyContent: 'center',
                width: 28,
                height: 28,
                borderRadius: '50%',
                color: isLight ? '#8c8c8c' : '#8c8c8c',
              }}
            />
          </Tooltip>
          {!isLibrary && (
            <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
              <Text type="secondary" style={{ fontSize: 12, lineHeight: '20px', whiteSpace: 'nowrap' }}>{t('common.active')}</Text>
              <Switch size="small" checked={group.children.every(m => m.is_active === 1)} onChange={(on) => applyGroupPatch({ is_active: on ? 1 : 0 })} />
            </div>
          )}
          {!isLibrary && (
            <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
              <Text type="secondary" style={{ fontSize: 12, lineHeight: '20px', whiteSpace: 'nowrap' }}>{t('models.enable_log_content')}</Text>
              <Switch size="small" checked={group.children.every(m => m.enable_log_content === 1)} onChange={(on) => applyGroupPatch({ enable_log_content: on ? 1 : 0 })} />
            </div>
          )}
        </div>
      </div>

      {/* 展开的子表 */}
      {expanded && (
        <div 
          className="slide-down-enter"
          style={{ 
            background: isLight ? '#fafafa' : '#0a0a0a',
            padding: '12px 0',
            boxShadow: 'inset 0 6px 12px -8px rgba(0, 0, 0, 0.1)',
            transformOrigin: 'top',
          }}
        >
          <style>{`
            @keyframes slideDownEnter {
              0% { opacity: 0; transform: translateY(-10px) scaleY(0.95); }
              100% { opacity: 1; transform: translateY(0) scaleY(1); }
            }
            .slide-down-enter {
              animation: slideDownEnter 0.4s cubic-bezier(0.16, 1, 0.3, 1) forwards;
            }
            .expanded-model-table .ant-table {
              background: transparent !important;
            }
            .expanded-model-table .ant-table-container {
              background: transparent !important;
              border-radius: 8px;
              overflow: hidden;
            }
            .expanded-model-table .ant-table-cell {
              background: transparent;
            }

            .expanded-model-table .ant-table-tbody > tr > td {
              border-bottom: 1px solid ${isLight ? 'rgba(0,0,0,0.04)' : 'rgba(255,255,255,0.04)'} !important;
              transition: background 0.3s;
            }
            .expanded-model-table .ant-table-tbody > tr:hover > td {
              background: ${isLight ? '#ffffff' : '#1f1f1f'} !important;
              box-shadow: ${isLight ? '0 2px 8px rgba(0,0,0,0.05)' : '0 2px 8px rgba(0,0,0,0.2)'};
            }
            .expanded-model-table .ant-table-tbody > tr:last-child > td {
              border-bottom: none !important;
            }
          `}</style>
          <Table
            className="expanded-model-table compact-table"
            dataSource={group.children}
            columns={columns}
            rowKey={modelRowKey}
            size="small"
            pagination={false}
            showHeader={false}
            tableLayout="fixed"
            style={{ marginBottom: 0 }}
            rowSelection={isBatchEditMode ? {
              selectedRowKeys,
              onChange: (newKeys: React.Key[]) => {
                if (setSelectedRowKeys) {
                  setSelectedRowKeys(prev => {
                    const currentGroupRowKeys = new Set(group.children.map(c => modelRowKey(c)));
                    const otherGroupKeys = prev.filter(k => !currentGroupRowKeys.has(String(k)));
                    return [...otherGroupKeys, ...newKeys];
                  });
                }
              }
            } : undefined}
          />
        </div>
      )}
    </div>
  );
};

const FeatureTagsSelect = ({ value = [], onChange, options = [] }: any) => {
  const { t } = useTranslation();
  const [inputValue, setInputValue] = useState('');
  
  const toggleOption = (opt: string) => {
    const next = value.includes(opt) ? value.filter((v: string) => v !== opt) : [...value, opt];
    onChange?.(next);
  };
  
  const handleAddCustom = (e: any) => {
    if (e.key === 'Enter' && inputValue.trim()) {
      e.preventDefault();
      const newTag = inputValue.trim();
      if (!value.includes(newTag)) {
        onChange?.([...value, newTag]);
      }
      setInputValue('');
    }
  };

  const removeCustom = (opt: string) => {
    onChange?.(value.filter((v: string) => v !== opt));
  };

  const customTags = value.filter((v: string) => !options.includes(v));

  return (
    <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
      {options.map((opt: string) => (
        <Tag.CheckableTag 
          key={opt}
          checked={value.includes(opt)} 
          onChange={() => toggleOption(opt)}
          style={{ 
            border: '1px solid', 
            borderColor: value.includes(opt) ? 'transparent' : 'var(--border-color, rgba(128,128,128,0.2))', 
            padding: '4px 12px', 
            fontSize: 13,
            lineHeight: '22px'
          }}
        >
          {localizeFeatureTag(opt, t)}
        </Tag.CheckableTag>
      ))}
      {customTags.map((opt: string) => (
        <Tag 
          key={opt} 
          closable 
          onClose={(e) => { e.preventDefault(); removeCustom(opt); }}
          color="blue"
          style={{ padding: '4px 12px', fontSize: 13, border: 'none', lineHeight: '22px' }}
        >
          {localizeFeatureTag(opt, t)}
        </Tag>
      ))}
      <Input 
        size="small" 
        style={{ width: 148, height: 32, borderRadius: 6 }} 
        placeholder={t('models.custom_feature_placeholder', '+ 自定义并回车')} 
        value={inputValue}
        onChange={e => setInputValue(e.target.value)}
        onKeyDown={handleAddCustom}
      />
    </div>
  );
};

const Models: React.FC = () => {
  const { t, i18n } = useTranslation();
  const tableContainerRef = useRef<HTMLDivElement>(null);
  const { page: currentPage, pageSize, setPage: setCurrentPage, onChange } = useListPager();

  const { settings } = useSettingsStore();
  const adminPath = settings?.site?.admin_path || 'admin';
  const [dialog, dialogContext] = Modal.useModal();
  const navigate = useNavigate();
  const location = useLocation();
  const { id: routeParamId } = useParams<{ id?: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const normalizedPath = location.pathname.replace(/\/$/, '');
  const isNewRoute = /\/models\/new$/.test(normalizedPath);
  const isLibraryEditRoute = /\/models\/library\/edit\/[^/]+$/.test(normalizedPath);
  const isEditRoute = /\/models\/edit\/[^/]+$/.test(normalizedPath);
  const routeEditId = (isEditRoute || isLibraryEditRoute) ? routeParamId : undefined;
  const isEditorOpen = isNewRoute || isEditRoute || isLibraryEditRoute;
  const { themeMode } = useThemeStore();
  const isLight = themeMode === 'light';
  const currencySymbol = '$';
  const auxiliaryCurrencies = useMemo(() => {
    const list = settings?.currency?.auxiliary_currencies;
    return Array.isArray(list) ? list.filter(c => c.enabled) : [];
  }, [settings?.currency?.auxiliary_currencies]);
  const [selectedCurrencyCode, setSelectedCurrencyCode] = useState<string>('');
  const [models, setModels] = useState<ModelModel[]>([]);
  const [loading, setLoading] = useState(true);
  const [showGroupsOnly, setShowGroupsOnly] = useState(false);
  const [editingModel, setEditingModel] = useState<ModelModel | null>(null);
  const [billingType, setBillingType] = useState('tokens');
  const [saving, setSaving] = useState(false);
  const [aliasEnabled, setAliasEnabled] = useState(false);  // 模型ID别名映射开关（本地UI状态）
  const [form] = Form.useForm();
  const screens = useBreakpoint();

  // Classification State
  const [allProviders, setAllProviders] = useState<any[]>([]);
  const [allApiProviders, setAllApiProviders] = useState<any[]>([]);
  const [allTypes, setAllTypes] = useState<any[]>([]);
  const [providersStats, setProvidersStats] = useState<any[]>([]);
  const [apiProvidersStats, setApiProvidersStats] = useState<any[]>([]);
  const [typesStats, setTypesStats] = useState<any[]>([]);
  const [allForwardRules, setAllForwardRules] = useState<any[]>([]);
  const [allBillingRules, setAllBillingRules] = useState<any[]>([]);
  const [selectedProvider, setSelectedProvider] = useState<number | null>(null);
  const [selectedApiProvider, setSelectedApiProvider] = useState<number | null>(null);
  const [selectedType, setSelectedType] = useState<number | null>(null);
  const [isProviderManagerVisible, setIsProviderManagerVisible] = useState(false);
  const [isApiProviderManagerVisible, setIsApiProviderManagerVisible] = useState(false);
  const [isTypeManagerVisible, setIsTypeManagerVisible] = useState(false);
  const [searchKeyword, setSearchKeyword] = useState('');
  const [sourceFilter, setSourceFilter] = useState<ModelSourceFilter>(() => (
    /\/models\/library\/edit\//.test(window.location.pathname) || new URLSearchParams(window.location.search).get('source') === 'library'
      ? 'library'
      : 'custom'
  ));
  const [publishingId, setPublishingId] = useState<string | null>(null);
  const [sourceCounts, setSourceCounts] = useState<{ custom: number; library: number } | null>(null);
  const [syncModalOpen, setSyncModalOpen] = useState(false);
  const [syncingMarketplace, setSyncingMarketplace] = useState(false);
  const [syncSourceUrl, setSyncSourceUrl] = useState('');
  const [syncSourceFormat, setSyncSourceFormat] = useState<'auto' | 'marketplace' | 'newapi'>('auto');
  const [syncExcludeArts, setSyncExcludeArts] = useState(true);
  const [syncIconsEnabled, setSyncIconsEnabled] = useState(true);
  const [syncBillingEnabled, setSyncBillingEnabled] = useState(true);
  const [syncForwardEnabled, setSyncForwardEnabled] = useState(true);
  const [syncOverwriteExisting, setSyncOverwriteExisting] = useState(true);
  const [syncResetDiscounts, setSyncResetDiscounts] = useState(false);
  const [groupDescModal, setGroupDescModal] = useState<ModelGroupInfo | null>(null);
  const [groupDescValue, setGroupDescValue] = useState('');
  const [groupDescSaving, setGroupDescSaving] = useState(false);
  const isLibrary = sourceFilter === 'library';
  const choiceTitles = {
    provider: t('models.select_provider'),
    api_provider: t('models.select_api_provider'),
    type: t('models.select_type'),
    billing_rule: t('models.select_billing_template'),
    forward_rules: t('models.mount_forward_rules'),
  };
  type ActiveRightPanel = keyof typeof choiceTitles;
  const [activeRightPanel, setActiveRightPanel] = useState<ActiveRightPanel>('provider');
  const mobileEditor = !(screens.md ?? window.innerWidth >= 768);
  const [choiceOpen, setChoiceOpen] = useState(false);
  const rulesQueryGuard = useRef(new QueryGuard());
  const [rulesLoading, setRulesLoading] = useState(false);
  function choiceProps(panel: ActiveRightPanel) {
    const active = activeRightPanel === panel && (!mobileEditor || choiceOpen);
    return {
      active,
      'aria-haspopup': mobileEditor ? 'dialog' as const : undefined,
      'aria-expanded': mobileEditor ? active : undefined,
      onClick: () => {
        setActiveRightPanel(panel);
        setChoiceOpen(mobileEditor);
      },
    };
  }
  const [billingTypeFilter, setBillingTypeFilter] = useState<string>('all');
  const [billingRuleFilter, setBillingRuleFilter] = useState<string>('all');
  const [billingSearchKeyword, setBillingSearchKeyword] = useState<string>('');
  const [forwardRuleSearchKeyword, setForwardRuleSearchKeyword] = useState<string>('');
  const [forwardRuleCategoryFilter, setForwardRuleCategoryFilter] = useState<string>('all');
  const [sortType, setSortType] = useState<string>('order_desc');
  const [recentlyAddedId, setRecentlyAddedId] = useState<number | null>(null);
  const [tableBillingTypeFilter, setTableBillingTypeFilter] = useState<string>('all');
  const [tableStatusFilter, setTableStatusFilter] = useState<string>('all');
  const modelsQueryGuard = useRef(new QueryGuard());
  const statsQueryGuard = useRef(new QueryGuard());
  const newFormReadyRef = useRef(false);
  const hydratedEditKeyRef = useRef<string | null>(null);
  const logoManuallyEditedRef = useRef(false);
  const [classificationsReady, setClassificationsReady] = useState(false);

  // 列表只按分类拉 /models；关键词本地筛
  const fetchModels = async () => {
    const signal = modelsQueryGuard.current.begin();
    setLoading(true);
    try {
      const params = buildClassificationParams(selectedProvider, selectedApiProvider, selectedType, sourceFilter);
      const resp = await (request.get('/models', { params, signal }) as unknown as Promise<{ data: ModelModel[] }>);
      if (!modelsQueryGuard.current.isCurrent(signal)) return;
      setModels(Array.isArray(resp?.data) ? resp.data : []);
    } catch (e) {
      if (isRequestAborted(e)) return;
      console.error(e);
      if (modelsQueryGuard.current.isCurrent(signal)) setModels([]);
    } finally {
      if (modelsQueryGuard.current.isCurrent(signal)) setLoading(false);
    }
  };

  // 分类角标交叉计数
  const fetchClassificationsStats = async () => {
    const signal = statsQueryGuard.current.begin();
    try {
      const params = buildClassificationParams(selectedProvider, selectedApiProvider, selectedType, sourceFilter);
      const resp = await (request.get('/classifications/stats', { params, signal }) as any);
      if (!statsQueryGuard.current.isCurrent(signal)) return;
      setProvidersStats([...(resp.providers || []), unclassifiedChip(resp.unclassified_providers)]);
      setApiProvidersStats([...(resp.api_providers || []), unclassifiedChip(resp.unclassified_api_providers)]);
      setTypesStats([...(resp.types || []), unclassifiedChip(resp.unclassified_types)]);
      const counts = resp.source_counts;
      if (counts) {
        setSourceCounts({
          custom: Number(counts.custom) || 0,
          library: Number(counts.library) || 0,
        });
      }
    } catch (e) {
      if (isRequestAborted(e)) return;
      console.error(e);
    }
  };

  const fetchAllClassifications = async () => {
    const signal = rulesQueryGuard.current.begin();
    setRulesLoading(true);
    try {
      const [provResp, apiProvResp, typeResp, rules, brs] = await Promise.all([
        request.get('/model-providers', { signal }) as Promise<any>,
        request.get('/model-api-providers', { signal }) as Promise<any>,
        request.get('/model-types', { signal }) as Promise<any>,
        request.get('/forward-rules', { signal }) as Promise<any>,
        request.get('/billing-rules', { signal }) as Promise<any>
      ]);
      if (signal.aborted) return null;
      const activeProviders = Array.isArray(provResp) ? provResp.filter(p => p.is_active) : [];
      const activeApiProviders = Array.isArray(apiProvResp) ? apiProvResp.filter(p => p.is_active) : [];
      const activeTypes = Array.isArray(typeResp) ? typeResp.filter(t => t.is_active) : [];
      setAllProviders(activeProviders);
      setAllApiProviders(activeApiProviders);
      setAllTypes(activeTypes);
      setAllForwardRules(Array.isArray(rules) ? rules.filter(r => r.is_active) : []);
      setAllBillingRules(Array.isArray(brs) ? brs.filter(b => b.is_active === 1) : []);
      return { providers: activeProviders, apiProviders: activeApiProviders, types: activeTypes };
    } catch (e) {
      if (!isRequestAborted(e)) console.error(e);
      return null;
    } finally {
      if (!signal.aborted) {
        setClassificationsReady(true);
        setRulesLoading(false);
      }
    }
  };
  const refreshRulesOnReturn = useRefreshOnReturn(isEditorOpen, fetchAllClassifications);

  useEffect(() => {
    setChoiceOpen(false);
    setBillingSearchKeyword('');
    setForwardRuleSearchKeyword('');
    setForwardRuleCategoryFilter('all');
  }, [normalizedPath]);
  const handleClassificationUpdate = async (kind: 'provider' | 'api_provider' | 'type') => {
    const fresh = await fetchAllClassifications();
    if (fresh) {
      if (kind === 'provider' && selectedProvider != null && selectedProvider > 0 && !fresh.providers.some((p: any) => p.id === selectedProvider)) {
        setSelectedProvider(null);
      }
      if (kind === 'api_provider' && selectedApiProvider != null && selectedApiProvider > 0 && !fresh.apiProviders.some((p: any) => p.id === selectedApiProvider)) {
        setSelectedApiProvider(null);
      }
      if (kind === 'type' && selectedType != null && selectedType > 0 && !fresh.types.some((tp: any) => tp.id === selectedType)) {
        setSelectedType(null);
      }
    }
    fetchClassificationsStats();
    fetchModels();
  };

  useEffect(() => {
    fetchModels();
    fetchClassificationsStats();
  }, [selectedProvider, selectedApiProvider, selectedType, sourceFilter]);

  useEffect(() => {
    setCurrentPage(1);
  }, [selectedProvider, selectedApiProvider, selectedType, searchKeyword, sourceFilter]);

  useEffect(() => {
    fetchAllClassifications();
    return () => {
      modelsQueryGuard.current.dispose();
      statsQueryGuard.current.dispose();
      rulesQueryGuard.current.dispose();
    };
  }, []);

  useEffect(() => {
    if (isEditorOpen) return;
    const src = searchParams.get('source') === 'library' ? 'library' : 'custom';
    setSourceFilter(src);
  }, [isEditorOpen, searchParams]);

  useEffect(() => {
    if (isLibraryEditRoute || (isEditRoute && searchParams.get('source') === 'library')) {
      setSourceFilter('library');
    }
  }, [isLibraryEditRoute, isEditRoute, searchParams]);

  const formatNumber = modelRateNumber(i18n.language);
  const formatPrice = (price: number | string | undefined | null) => {
    if (price === undefined || price === null || price === '') return '—';
    const num = Number(price);
    if (!Number.isFinite(num)) return String(price);
    const currency = auxiliaryCurrencies.find(c => c.code === selectedCurrencyCode);
    return currency && currency.exchange_rate > 0
      ? currency.symbol + formatNumber(num * currency.exchange_rate)
      : currencySymbol + formatNumber(num);
  };
  const handleCloseEditor = () => {
    navigate(modelListPath(adminPath, sourceFilter));
  };

  const initNewModelForm = () => {
    setEditingModel(null);
    setBillingType('tokens');
    setBillingTypeFilter('all');
    setBillingRuleFilter('all');
    setSaving(false);
    setAliasEnabled(false);
    setActiveRightPanel('provider');
    logoManuallyEditedRef.current = false;
    form.resetFields();
    form.setFieldsValue({
      is_active: true,
      enable_log_content: false,
      pre_deduction: 1,
      sort_order: 0,
      site_discount_enabled: true,
      site_discount: 1.0,
      global_discount_enabled: false,
      global_discount: 1.0,
    });
  };

  const handleAdd = () => {
    navigate(modelNewPath(adminPath));
  };

  const hydrateModelEditor = (record: ModelModel) => {
    setEditingModel(record);
    setBillingType('tokens');
    const matchedBr = allBillingRules.find((item) => item.id === record.billing_rule_id);
    setBillingTypeFilter(matchedBr?.billing_type || 'all');
    setBillingRuleFilter('all');
    setSaving(false);
    setActiveRightPanel('provider');
    const currentProvider = allProviders.find((item) => item.id === record.provider_id);
    logoManuallyEditedRef.current = Boolean(record.logo && (!currentProvider || currentProvider.logo !== record.logo));

    const ruleIds = readForwardIds(record.forward_rule_ids);

    let featureAttributes: string[] = [];
    try {
      if (record.feature_attributes) {
        const parsed = JSON.parse(record.feature_attributes);
        featureAttributes = Array.isArray(parsed) ? parsed.filter((item) => typeof item === 'string') : [];
      }
    } catch (e) { }
    const typeName = allTypes.find((item) => item.id === record.type_id)?.name || '';
    if (typeName.includes('图片')) featureAttributes = normalizeImageFeatureAttrs(featureAttributes);

    form.setFieldsValue({
      ...record,
      forward_rule_ids: ruleIds,
      feature_attributes: featureAttributes,
      sort_order: record.sort_order ?? 0,
      is_active: record.is_active === 1,
      enable_log_content: record.enable_log_content === 1,
      site_discount_enabled: record.site_discount_enabled === 1,
      pre_deduction: preDeduction(record.pre_deduction) ?? 0,
      site_discount: record.site_discount != null && Number(record.site_discount) > 0 ? Number(record.site_discount) : 1.0,
      global_discount_enabled: record.global_discount_enabled === 1,
      global_discount: record.global_discount != null && Number(record.global_discount) > 0 ? Number(record.global_discount) : 1.0,
      logo: record.logo || undefined,
      remark: record.remark,
      description: record.description,
    });
    setAliasEnabled(!!(record.model_id_alias && record.model_id_alias.length > 0));
  };

  const handleEdit = (record: ModelModel) => {
    navigate(modelEditPath(adminPath, record.mid || record.id, record.library_kind));
  };

  useEffect(() => {
    if (!isNewRoute) {
      newFormReadyRef.current = false;
      return;
    }
    if (newFormReadyRef.current) return;
    newFormReadyRef.current = true;
    initNewModelForm();
  }, [isNewRoute]);

  useEffect(() => {
    if (!routeEditId) {
      hydratedEditKeyRef.current = null;
      return;
    }
    if (loading || !classificationsReady) return;
    if (isLibraryEditRoute && sourceFilter !== 'library') return;
    if (isEditRoute && searchParams.get('source') === 'library' && sourceFilter !== 'library') return;
    const found = models.find((m) => {
      if (isLibraryEditRoute && m.library_kind !== 'catalog') return false;
      if (!isLibraryEditRoute && m.library_kind === 'catalog') return false;
      return m.mid && String(m.mid) === String(routeEditId);
    }) || models.find((m) => {
      if (isLibraryEditRoute && m.library_kind !== 'catalog') return false;
      if (!isLibraryEditRoute && m.library_kind === 'catalog') return false;
      return String(m.id) === String(routeEditId);
    });
    if (found) {
      const key = `${found.library_kind || 'listed'}-${found.mid || found.id}`;
      if (hydratedEditKeyRef.current === key) return;
      hydratedEditKeyRef.current = key;
      hydrateModelEditor(found);
    } else {
      if (selectedProvider !== null || selectedApiProvider !== null || selectedType !== null) {
        setSelectedProvider(null);
        setSelectedApiProvider(null);
        setSelectedType(null);
        return;
      }
      message.error(t('ui_models.missing'));
      handleCloseEditor();
    }
  }, [routeEditId, models, loading, classificationsReady, isLibraryEditRoute, isEditRoute, sourceFilter, searchParams, selectedProvider, selectedApiProvider, selectedType]);

  const isFromLibrary = (record: ModelModel) =>
    typeof record.library_mid === 'string' && record.library_mid.trim() !== '';

  const handleDelete = async (record: ModelModel) => {
    try {
      const url = modelWritePath(record);
      await request.delete(url);
      message.success(t('common.success'));
      fetchModels();
      fetchClassificationsStats();
      fetchAllClassifications();
    } catch (e) {
      console.error(e);
    }
  };

  const handlePublish = async (record: ModelModel) => {
    setPublishingId(modelRowKey(record));
    try {
      await request.post(modelWritePath(record, 'relist'));
      fetchModels();
      fetchClassificationsStats();
    } catch (e) {
      console.error(e);
    } finally {
      setPublishingId(null);
    }
  };

  const handleUnlist = async (record: ModelModel) => {
    setPublishingId(modelRowKey(record));
    try {
      await request.post(modelWritePath(record, 'unlist'));
      fetchModels();
      fetchClassificationsStats();
    } catch (e) {
      console.error(e);
    } finally {
      setPublishingId(null);
    }
  };

  const [copyTarget, setCopyTarget] = useState<ModelModel | null>(null);
  const [copyName, setCopyName] = useState('');
  const [copying, setCopying] = useState(false);
  const [copyError, setCopyError] = useState('');

  const openCopyModal = (record: ModelModel) => {
    setCopyTarget(record);
    setCopyError('');
    setCopyName(copyModelId(record.model_id, models.map(item => item.model_id)));
  };

  const handleCopy = async () => {
    if (!copyTarget || copying) return;
    if (!copyName.trim() || copyName.trim() === copyTarget.model_id) {
      setCopyError(t(copyName.trim() ? 'models.model_exists' : 'models.model_id_required'));
      return;
    }
    setCopying(true);
    try {
      await request.post(modelWritePath(copyTarget, 'copy'), { name: copyName.trim(), as_draft: true }, { handleConflictInline: true });
      message.success(t('models.copy_ok'));
      setCopyTarget(null);
      fetchModels();
      fetchClassificationsStats();
    } catch (e) {
      if (isAxiosError(e) && e.response?.status === 409) {
        const reason = e.response.data?.error;
        setCopyError(t(reason === 'model target changed' ? 'models.target_changed'
          : reason === 'model id already exists' ? 'models.model_exists' : 'common.action_failed'));
      }
    } finally {
      setCopying(false);
    }
  };

  const handleSave = async (values: any) => {
    if (saving) return;
    const preDeductionNum = preDeduction(values.pre_deduction);
    if (preDeductionNum === null) {
      form.setFields([{ name: 'pre_deduction', errors: [t('ui_models.pre_amount')] }]);
      return;
    }
    setSaving(true);
    try {
      values.pre_deduction = preDeductionNum;
      // Cleanup arrays internally managed
      values.is_active = values.is_active ? 1 : 0;
      values.enable_log_content = values.enable_log_content ? 1 : 0;
      const positiveRate = (v: unknown): number | null => {
        if (v == null || v === '') return null;
        const n = Number(v);
        return Number.isFinite(n) && n > 0 ? n : null;
      };
      const prevSiteDiscount = positiveRate(editingModel?.site_discount) ?? 1.0;
      const prevGlobalDiscount = positiveRate(editingModel?.global_discount) ?? 1.0;
      values.site_discount = positiveRate(values.site_discount) ?? (values.site_discount_enabled ? 1.0 : prevSiteDiscount);
      values.global_discount = positiveRate(values.global_discount) ?? (values.global_discount_enabled ? 1.0 : prevGlobalDiscount);
      // The relay uses the active positive multipliers. Preserve legacy
      // discount_schedule JSON on the server, including unknown extensions.
      delete values.discount_schedule;
      if (changedSurcharge(values, editingModel)) {
        const confirmed = await dialog.confirm({
          title: t('models.confirm_multiplier'),
          content: t('models.confirm_multiplier_body', { rate: modelMultiplier(values) }),
          okText: t('common.save'),
          cancelText: t('common.cancel'),
          okButtonProps: { danger: true },
        });
        if (!confirmed) return;
      }
      values.site_discount_enabled = values.site_discount_enabled ? 1 : 0;
      values.global_discount_enabled = values.global_discount_enabled ? 1 : 0;
      // The type picker can be unmounted while the form retains its selected features.
      values.feature_attributes = JSON.stringify(form.getFieldValue('feature_attributes') ?? []);
      values.sort_order = typeof values.sort_order === 'number' ? values.sort_order : (Number(values.sort_order) || 0);
      // 模型ID别名映射：开关关闭时清空值
      if (!aliasEnabled) {
        values.model_id_alias = '';
      }

      const payload = keepUnchangedRules(values, editingModel);
      const config = { handleConflictInline: true };
      if (editingModel) {
        await request.put(modelWritePath(editingModel), payload, config);
      } else {
        const created = await request.post('/models', payload, config) as ModelModel;
        setRecentlyAddedId(created?.id ?? null);
        setCurrentPage(1);
      }
      message.success(t('common.success'));
      handleCloseEditor();
      fetchModels();
      fetchClassificationsStats();
      fetchAllClassifications();
    } catch (e) {
      if (isAxiosError(e) && e.response?.status === 409) {
        if (e.response.data?.error === 'model target changed') {
          message.error(t('models.target_changed'));
          return;
        }
        const taken = e.response.data?.error === 'model id already exists';
        const name = taken ? 'model_id' : 'forward_rule_ids';
        form.setFields([{ name, errors: [t(taken ? 'models.model_exists' : 'models.check_active_rules')] }]);
        form.scrollToField(name, { block: 'center', focus: true });
        if (!taken) void fetchAllClassifications();
      } else {
        console.error(e);
      }
    } finally {
      setSaving(false);
    }
  };

  const handleUpdateRemark = async (record: ModelModel, remark: string) => {
    // 乐观更新：本地状态立刻变更，达到瞬时生效且页面绝无闪烁的绝佳体验
    setModels(prev => prev.map(m => modelRowKey(m) === modelRowKey(record) ? { ...m, remark } : m));
    try {
      await request.put(modelWritePath(record), { remark });
    } catch (e) {
      console.error(e);
      fetchModels();
    }
  };

  const handleUpdateSortOrder = async (record: ModelModel, sort_order: number) => {
    // 乐观更新：本地状态立刻变更，瞬时生效
    setModels(prev => prev.map(m => modelRowKey(m) === modelRowKey(record) ? { ...m, sort_order } : m));
    try {
      await request.put(modelWritePath(record), { sort_order });
    } catch (e) {
      console.error(e);
      fetchModels();
    }
  };

  // ===== 批量选择与编辑状态 Handler =====
  const [isBatchEditMode, setIsBatchEditMode] = useState<boolean>(false);
  const [selectedRowKeys, setSelectedRowKeys] = useState<React.Key[]>([]);
  const [batchLoading, setBatchLoading] = useState<boolean>(false);

  const getSelectedModels = (): ModelModel[] => {
    const keySet = new Set(selectedRowKeys.map(String));
    return models.filter(m => keySet.has(modelRowKey(m)));
  };

  const handleBatchUnlist = async () => {
    const targetModels = getSelectedModels();
    if (targetModels.length === 0) return;
    setBatchLoading(true);
    try {
      await finishModelWrites(
        targetModels.map(m => request.post(modelWritePath(m, 'unlist')))
      );
      setSelectedRowKeys([]);
      fetchModels();
      fetchClassificationsStats();
    } catch (e) {
      console.error(e);
      fetchModels();
    } finally {
      setBatchLoading(false);
    }
  };

  const handleBatchPublish = async () => {
    const targetModels = getSelectedModels();
    if (targetModels.length === 0) return;
    setBatchLoading(true);
    try {
      await finishModelWrites(
        targetModels.map(m => request.post(modelWritePath(m, 'relist')))
      );
      setSelectedRowKeys([]);
      fetchModels();
      fetchClassificationsStats();
    } catch (e) {
      console.error(e);
      fetchModels();
    } finally {
      setBatchLoading(false);
    }
  };

  const handleBatchChangeStatus = async (active: number) => {
    const targetModels = getSelectedModels();
    if (targetModels.length === 0) return;
    setBatchLoading(true);
    try {
      await finishModelWrites(
        targetModels.map(m => {
          const url = modelWritePath(m);
          return request.put(url, { is_active: active });
        })
      );
      message.success(t('common.success'));
      const targetRowKeySet = new Set(targetModels.map(modelRowKey));
      setModels(prev => prev.map(m => targetRowKeySet.has(modelRowKey(m)) ? { ...m, is_active: active } : m));
      fetchClassificationsStats();
    } catch (e) {
      console.error(e);
      fetchModels();
    } finally {
      setBatchLoading(false);
    }
  };

  const handleBatchChangeLogContent = async (enable: number) => {
    const targetModels = getSelectedModels();
    if (targetModels.length === 0) return;
    setBatchLoading(true);
    try {
      await finishModelWrites(
        targetModels.map(m => {
          const url = modelWritePath(m);
          return request.put(url, { enable_log_content: enable });
        })
      );
      message.success(t('common.success'));
      const targetRowKeySet = new Set(targetModels.map(modelRowKey));
      setModels(prev => prev.map(m => targetRowKeySet.has(modelRowKey(m)) ? { ...m, enable_log_content: enable } : m));
    } catch (e) {
      console.error(e);
      fetchModels();
    } finally {
      setBatchLoading(false);
    }
  };

  const handleBatchDelete = async () => {
    const targetModels = getSelectedModels();
    const deletable = isLibrary ? targetModels : targetModels.filter(m => !isFromLibrary(m));
    const kept = targetModels.length - deletable.length;
    if (deletable.length === 0) {
      if (kept > 0) {
        message.warning(t('ui_models.retire_library'));
      }
      return;
    }
    setBatchLoading(true);
    try {
      await finishModelWrites(
        deletable.map(m => {
          const url = modelWritePath(m);
          return request.delete(url);
        })
      );
      message.success(
        kept > 0
          ? t('ui_models.partial_delete', { removed: deletable.length, kept })
          : t('common.success')
      );
      const targetRowKeySet = new Set(deletable.map(modelRowKey));
      setModels(prev => prev.filter(m => !targetRowKeySet.has(modelRowKey(m))));
      setSelectedRowKeys([]);
      fetchClassificationsStats();
      fetchAllClassifications();
    } catch (e) {
      console.error(e);
      fetchModels();
    } finally {
      setBatchLoading(false);
    }
  };

  const getProviderName = (id?: number) => {
    const p = providersStats.find(p => p.id === id) || allProviders.find(p => p.id === id);
    return p ? localizeClassificationName(p, i18n.language, t) : null;
  };

  const getApiProviderName = (id?: number) => {
    const p = apiProvidersStats.find(p => p.id === id) || allApiProviders.find(p => p.id === id);
    return p ? localizeClassificationName(p, i18n.language, t) : null;
  };

  const getTypeName = (id?: number) => {
    const item = typesStats.find(tp => tp.id === id) || allTypes.find(tp => tp.id === id);
    return item ? localizeClassificationName(item, i18n.language, t) : null;
  };

  const colWidths = isLibrary
    ? [100, 200, 240, 130, 250, 96, 128]
    : [100, 200, 240, 130, 250, 96, 104, 128];
  const currentWidthsRef = useRef([...colWidths]);
  const libraryLayoutRef = useRef(isLibrary);
  if (libraryLayoutRef.current !== isLibrary) {
    libraryLayoutRef.current = isLibrary;
    currentWidthsRef.current = [...colWidths];
  }

  const handleResize = useMemo(() => {
    let animationFrameId: number | null = null;
    return (index: number, newWidth: number) => {
      if (animationFrameId !== null) {
        cancelAnimationFrame(animationFrameId);
      }
      animationFrameId = requestAnimationFrame(() => {
        const minWidth = index === 0 ? 60 : (index === 5 || index === 6) ? 60 : 80;
        const validWidth = Math.max(minWidth, newWidth);
        
        currentWidthsRef.current[index] = validWidth;
        const total = currentWidthsRef.current.reduce((a, b) => a + b, 0);

        if (tableContainerRef.current) {
          tableContainerRef.current.style.setProperty(`--col-width-${index}`, `${validWidth}px`);
          tableContainerRef.current.style.setProperty('--table-scroll-x', `${total}px`);
        }
      });
    };
  }, []);

  const tableComponents = useMemo(() => ({
    header: {
      cell: ResizableHeaderCell,
    },
  }), []);

  // ===== PC端鼠标左键按下拖拽滚动表格功能 =====
  useEffect(() => {
    const container = tableContainerRef.current;
    if (!container) return;

    let isDown = false;
    let startX: number;
    let scrollLeft: number;

    const handleMouseDown = (e: MouseEvent) => {
      // 避开可操作性子项（按钮、表单、复制图标、下拉菜单、拉伸触碰区、备注编辑按钮等）
      const target = e.target as HTMLElement;
      if (
        target.closest('button') || 
        target.closest('a') || 
        target.closest('input') || 
        target.closest('textarea') ||
        target.closest('.ant-typography-copy') ||
        target.closest('.resizable-trigger') ||
        target.closest('.ant-select') ||
        target.closest('.ant-table-filter-trigger') ||
        target.closest('.ant-table-column-sorters') ||
        target.closest('.ant-typography-edit') ||
        target.closest('.ant-typography-editable-single-line') ||
        target.closest('.model-remark-text') ||
        target.closest('.ant-switch') ||
        window.getSelection()?.toString()
      ) {
        return;
      }

      isDown = true;
      startX = e.pageX - container.offsetLeft;
      scrollLeft = container.scrollLeft;
    };

    const handleMouseLeave = () => {
      isDown = false;
    };

    const handleMouseUp = () => {
      isDown = false;
    };

    const handleMouseMove = (e: MouseEvent) => {
      if (!isDown) return;
      e.preventDefault();
      const x = e.pageX - container.offsetLeft;
      const walk = (x - startX) * 1.5; // 滚动速度倍率
      container.scrollLeft = scrollLeft - walk;
    };

    container.addEventListener('mousedown', handleMouseDown);
    container.addEventListener('mouseleave', handleMouseLeave);
    container.addEventListener('mouseup', handleMouseUp);
    container.addEventListener('mousemove', handleMouseMove);

    return () => {
      container.removeEventListener('mousedown', handleMouseDown);
      container.removeEventListener('mouseleave', handleMouseLeave);
      container.removeEventListener('mouseup', handleMouseUp);
      container.removeEventListener('mousemove', handleMouseMove);
    };
  }, [loading]);

  const columns = [
    {
      title: t('ui_models.model_mid'),
      dataIndex: 'mid',
      key: 'mid',
      width: 100,
      render: (text: string, record: ModelModel) => (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 2, minWidth: 0, maxWidth: '100%' }}>
          <div style={{ display: 'flex', alignItems: 'center', minWidth: 0, maxWidth: '100%' }}>
            <Text 
              className="monochrome-copy" 
              copyable={text ? { text: String(text) } : false} 
              style={{ 
                fontFamily: 'monospace', 
                fontSize: 12, 
                lineHeight: 1.2, 
                color: 'var(--text-secondary, #8c8c8c)',
                display: 'inline-flex',
                alignItems: 'center',
              }}
            >
              {text || '-'}
            </Text>
          </div>
          <div style={{ display: 'flex', alignItems: 'center', minWidth: 0, maxWidth: '100%' }}>
            <Text
              className="model-remark-text"
              type="secondary"
              style={{ 
                fontSize: 12, 
                width: '100%',
                color: record.remark ? undefined : 'var(--text-tertiary, #8c8c8c)',
                cursor: isLibrary ? 'default' : 'pointer',
              }}
              ellipsis={{ tooltip: record.remark || false }}
              editable={isLibrary ? undefined : {
                tooltip: false,
                text: record.remark || '',
                triggerType: ['icon', 'text'],
                onChange: (val) => handleUpdateRemark(record, val),
              }}
            >
              {record.remark || (isLibrary ? '-' : t('redemptions.add_remark'))}
            </Text>
          </div>
        </div>
      ),
    },
    {
      title: t('models.model_name'),
      dataIndex: 'name',
      key: 'name',
      width: 200,
      filterDropdown: ({ setSelectedKeys, confirm }: any) => (
        <div style={{ padding: 8 }}>
          <Radio.Group 
            onChange={(e) => {
              setRecentlyAddedId(null);
              setSortType(e.target.value);
              setSelectedKeys([e.target.value]);
              confirm();
            }} 
            value={sortType}
            style={{ display: 'flex', flexDirection: 'column', gap: 8 }}
          >
            <Radio value="order_desc">{t('ui_models.by_weight')}</Radio>
            <Radio value="name_asc">{t('ui_models.by_name_asc')}</Radio>
            <Radio value="name_desc">{t('ui_models.by_name_desc')}</Radio>
            <Radio value="time_desc">{t('ui_models.by_new')}</Radio>
            <Radio value="time_asc">{t('ui_models.by_old')}</Radio>
          </Radio.Group>
        </div>
      ),
      filterIcon: () => (
        <FilterOutlined style={{ color: sortType !== 'order_desc' ? '#1677ff' : undefined }} />
      ),
      render: (text: string, record: ModelModel) => {
        const providerName = record.provider_id ? getProviderName(record.provider_id) : null;
        const apiProviderName = record.api_provider_id ? getApiProviderName(record.api_provider_id) : null;
        const typeName = record.type_id ? getTypeName(record.type_id) : null;
        const parts = [providerName, apiProviderName, typeName].filter(Boolean);

        return (
          <div style={{ display: 'flex', alignItems: 'flex-start', gap: 8 }}>
            {renderModelLogo(record.logo, text || record.model_id)}
            <div style={{ display: 'flex', flexDirection: 'column', gap: 2, minWidth: 0, flex: 1 }}>
              <span 
                title={text}
                onClick={() => handleEdit(record)}
                style={{ fontWeight: 600, color: 'var(--text-color, inherit)', fontSize: 13, lineHeight: 1.2, wordBreak: 'break-all', cursor: 'pointer' }}
              >
                {text}
              </span>
              {!isLibrary && record.library_mid && (
                <Tag color="blue" style={{ margin: 0, fontSize: 10, lineHeight: '16px', padding: '0 5px', width: 'fit-content' }}>
                  {t('models.from_library')}
                </Tag>
              )}
              <div style={{ display: 'flex', alignItems: 'center', gap: 4, fontSize: 11, lineHeight: 1.2, color: 'var(--text-secondary, #8c8c8c)', whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                {parts.map((part, idx) => (
                  <React.Fragment key={idx}>
                    {idx > 0 && <span style={{ opacity: 0.3 }}>•</span>}
                    <span>{part}</span>
                  </React.Fragment>
                ))}
              </div>
            </div>
          </div>
        );
      },
    },
    {
      title: t('models.model_id'),
      dataIndex: 'model_id',
      key: 'model_id',
      width: 240,
      render: (text: string, record: ModelModel) => {
        let rules: { name: string; eid?: string }[] = [];
        try {
          if (record.forward_rule_ids) {
            const ruleIds = JSON.parse(record.forward_rule_ids);
            if (Array.isArray(ruleIds)) {
              rules = ruleIds.map((id: number) => {
                const r = allForwardRules.find(rule => rule.id === id);
                return r ? { name: r.name, eid: r.eid } : null;
              }).filter(Boolean) as { name: string; eid?: string }[];
            }
          }
        } catch (e) { }

        return (
          <Space direction="vertical" size={2} style={{ display: 'flex', width: '100%', overflow: 'hidden' }}>
            <div style={{ display: 'block', width: '100%', wordBreak: 'break-all', whiteSpace: 'normal' }}>
              <Text 
                className="monochrome-copy" 
                copyable={{ text: text }} 
                style={{ 
                  fontFamily: 'var(--font-family, Inter, sans-serif)', 
                  fontSize: 13, 
                  lineHeight: 1.2, 
                  color: 'var(--text-color, inherit)',
                  wordBreak: 'break-all',
                  whiteSpace: 'normal',
                  display: 'inline'
                }}
              >
                {text}
              </Text>
            </div>
            {rules.length > 0 && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 2, width: '100%' }}>
                {rules.map((rule, idx) => (
                  <div key={idx} style={{ display: 'flex', flexDirection: 'column', gap: 2, width: '100%' }}>
                    <div style={{ 
                      display: 'flex', alignItems: 'center', fontSize: 11, lineHeight: 1.2, color: 'var(--text-secondary, #595959)', 
                      width: 'fit-content', maxWidth: '100%'
                    }}>
                      <span style={{ flexShrink: 0 }}>{t('ui_models.bound')} </span>
                      <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', margin: '0 4px' }} title={rule.name}>
                        {rule.name}
                      </span>
                    </div>
                    {rule.eid && (
                      <div style={{ fontSize: 11, lineHeight: 1.2, color: 'var(--text-secondary, #8c8c8c)' }}>
                        EID: <span style={{ fontFamily: 'monospace' }}>{rule.eid}</span>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            )}
            {record.model_id_alias && (
              <div style={{ fontSize: 11, lineHeight: 1.2, color: 'var(--text-secondary, #8c8c8c)' }}>
                {t('ui_models.alias')} <span style={{ fontFamily: 'monospace' }}>{record.model_id_alias}</span>
              </div>
            )}
          </Space>
        );
      },
    },
    {
      title: t('models.billing_type'),
      key: 'billing_type',
      width: 130,
      filterDropdown: ({ setSelectedKeys, confirm }: any) => (
        <div style={{ padding: 8 }}>
          <Radio.Group 
            onChange={(e) => {
              setTableBillingTypeFilter(e.target.value);
              setSelectedKeys([e.target.value]);
              confirm();
            }} 
            value={tableBillingTypeFilter}
            style={{ display: 'flex', flexDirection: 'column', gap: 8 }}
          >
            <Radio value="all">{t('common.all')}</Radio>
            <Radio value="tokens">{t('models.type_tokens')}</Radio>
            <Radio value="requests">{t('models.type_requests')}</Radio>
            <Radio value="duration">{t('models.type_duration')}</Radio>
          </Radio.Group>
        </div>
      ),
      filterIcon: () => (
        <FilterOutlined style={{ color: tableBillingTypeFilter !== 'all' ? '#1677ff' : undefined }} />
      ),
      render: (_: any, record: ModelModel) => {
        const br = allBillingRules.find(b => b.id === record.billing_rule_id);
        const type = br ? br.billing_type : 'tokens';
        return (
          <Space direction="vertical" size={0} style={{ width: '100%', overflow: 'hidden' }}>
            <span style={{ fontSize: '11px', lineHeight: 1.2, margin: 0, color: 'var(--text-secondary, #595959)' }}>{t(`models.type_${type}`)}</span>
            {br && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 0, width: '100%', overflow: 'hidden' }}>
                <a
                  href={billingRulesEditPath(adminPath, br.pid || br.id)}
                  target="_blank"
                  rel="noreferrer"
                  title={br.name}
                  style={{
                    fontSize: '11px',
                    lineHeight: 1.2,
                    color: 'var(--text-secondary, #8c8c8c)',
                    textDecoration: 'underline',
                    display: 'block',
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                    maxWidth: '100%'
                  }}
                >
                  {br.name}
                </a>
                {br.pid && <Text type="secondary" style={{ fontSize: '11px', lineHeight: 1.2 }}>PID: {br.pid}</Text>}
              </div>
            )}
          </Space>
        );
      },
    },
    {
      title: t('models.rates'),
      key: 'rates',
      width: 250,
      render: (_: any, record: ModelModel) => {
        const br = allBillingRules.find((b: any) => b.id === record.billing_rule_id);
        if (!br) return <Text type="secondary" italic>{t('ui_models.unbound')}</Text>;

        return (
          <Space direction="vertical" size={0}>
            <RateDisplay rule={br} multiplier={modelMultiplier(record)} currencySymbol={currencySymbol} formatPrice={formatPrice} />
            {(record.pre_deduction ?? 0) > 0 && (
              <Text style={{ fontSize: 12, lineHeight: 1.5, color: 'var(--ui-muted)' }}>
                {t('models.pre_deduction_with_currency', { currency: selectedCurrencyCode || 'USD' })} {formatPrice(record.pre_deduction)}
              </Text>
            )}
          </Space>
        );
      }
    },
    {
      title: t('channels.order_label'),
      dataIndex: 'sort_order',
      key: 'sort_order',
      width: 96,
      align: 'center' as const,
      sorter: true,
      sortDirections: ['descend', 'ascend'] as ('descend' | 'ascend')[],
      sortOrder: sortType === 'order_desc' ? ('descend' as const) : sortType === 'order_asc' ? ('ascend' as const) : null,
      render: (val: number, record: ModelModel) => {
        const order = record.sort_order ?? 0;
        return (
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
            <Text
              editable={isLibrary ? undefined : {
                tooltip: false,
                text: String(order),
                onChange: (newVal) => {
                  const num = parseInt(newVal.trim(), 10);
                  handleUpdateSortOrder(record, isNaN(num) ? 0 : num);
                },
              }}
              style={{
                fontFamily: 'monospace',
                fontSize: 12,
                fontWeight: 600,
                padding: '2px 8px',
                borderRadius: 6,
                background: order > 0 ? 'rgba(59, 130, 246, 0.08)' : 'rgba(128, 128, 128, 0.06)',
                color: order > 0 ? '#2563eb' : 'var(--text-secondary, #8c8c8c)',
                border: order > 0 ? '1px solid rgba(59, 130, 246, 0.2)' : '1px solid rgba(128, 128, 128, 0.15)',
                cursor: 'pointer',
                transition: 'all 0.2s',
              }}
            >
              {order}
            </Text>
          </div>
        );
      },
    },
    ...(isLibrary ? [] : [{
      title: t('common.status'),
      dataIndex: 'is_active',
      key: 'is_active',
      width: 104,
      filterDropdown: ({ setSelectedKeys, confirm }: any) => (
        <div style={{ padding: 8 }}>
          <Radio.Group 
            onChange={(e) => {
              setTableStatusFilter(e.target.value);
              setSelectedKeys([e.target.value]);
              confirm();
            }} 
            value={tableStatusFilter}
            style={{ display: 'flex', flexDirection: 'column', gap: 8 }}
          >
            <Radio value="all">{t('common.all')}</Radio>
            <Radio value="active">{t('common.active')}</Radio>
            <Radio value="disabled">{t('common.disabled')}</Radio>
          </Radio.Group>
        </div>
      ),
      filterIcon: () => (
        <FilterOutlined style={{ color: tableStatusFilter !== 'all' ? '#1677ff' : undefined }} />
      ),
      render: (active: boolean, record: ModelModel) => (
        <Space direction="vertical" size={4} style={{ display: 'flex', alignItems: 'flex-start' }}>
          <span style={{
            display: 'inline-flex', alignItems: 'center', gap: 4,
            padding: '2px 6px', borderRadius: 4, fontSize: 12,
            background: active ? 'rgba(128,128,128,0.06)' : 'transparent',
            color: active ? 'var(--text-color, inherit)' : '#8c8c8c',
            border: active ? '1px solid rgba(128,128,128,0.15)' : '1px dashed rgba(128,128,128,0.3)'
          }}>
            <span style={{ width: 6, height: 6, borderRadius: '50%', background: active ? '#8c8c8c' : 'transparent', border: active ? 'none' : '1px solid #8c8c8c' }} />
            {active ? t('common.active') : t('common.disabled')}
          </span>
          {record.enable_log_content === 1 && (
            <span style={{
              display: 'inline-flex', alignItems: 'center',
              padding: '1px 6px', borderRadius: 4, fontSize: 10,
              background: 'var(--ui-tint)',
              color: 'var(--ui-accent)',
              border: '1px solid var(--ui-line)',
              fontWeight: 500,
              lineHeight: 1.2
            }}>
              {t('ui_models.context')}
            </span>
          )}
        </Space>
      ),
    }]),
    {
      title: t('common.actions'),
      key: 'actions',
      width: 168,
      render: (_: unknown, record: ModelModel) => (
        <Space size={4}>
          {isLibrary ? (
            <>
              <Button aria-label={t('common.edit')} icon={<EditOutlined />} onClick={() => handleEdit(record)} />
              <Tooltip title={t('models.copy_model')}>
                <Button aria-label={t('models.copy_model')} icon={<CopyOutlined />} onClick={() => openCopyModal(record)} />
              </Tooltip>
              <Tooltip title={t('models.publish_model')}>
                <Button
                  icon={<CloudUploadOutlined />}
                  loading={publishingId === modelRowKey(record)}
                  onClick={() => handlePublish(record)}
                />
              </Tooltip>
              <Popconfirm title={t('common.confirm_delete')} onConfirm={() => handleDelete(record)}>
                <Button aria-label={t('common.delete')} icon={<DeleteOutlined />} danger />
              </Popconfirm>
            </>
          ) : (
            <>
              <Button aria-label={t('common.edit')} icon={<EditOutlined />} onClick={() => handleEdit(record)} />
              <Tooltip title={t('models.copy_model')}>
                <Button aria-label={t('models.copy_model')} icon={<CopyOutlined />} onClick={() => openCopyModal(record)} />
              </Tooltip>
              <Tooltip title={t('models.unlist_model')}>
                <Button
                  icon={<CloudDownloadOutlined />}
                  loading={publishingId === modelRowKey(record)}
                  onClick={() => handleUnlist(record)}
                />
              </Tooltip>
              {!isFromLibrary(record) && (
                <Popconfirm title={t('common.confirm_delete')} onConfirm={() => handleDelete(record)}>
                  <Button aria-label={t('common.delete')} icon={<DeleteOutlined />} danger />
                </Popconfirm>
              )}
            </>
          )}
        </Space>
      ),
    },
  ];

  const resizableColumns = useMemo(() => {
    return columns.map((col: any, idx) => {
      const minWidth = idx === 0 ? 60 : (idx === 5 || idx === 6) ? 60 : 80;
      const colClassName = `col-idx-${idx}`;
      const existingClassName = col.className || '';
      const combinedClassName = existingClassName ? `${existingClassName} ${colClassName}` : colClassName;

      const baseCol = {
        ...col,
        className: combinedClassName,
        width: `var(--col-width-${idx}, ${colWidths[idx]}px)` as any,
        onCell: () => ({
          className: combinedClassName,
        }),
      };

      if (col.key === 'actions') {
        return baseCol;
      }
      return {
        ...baseCol,
        onHeaderCell: (column: any) => ({
          width: colWidths[idx],
          minWidth,
          className: combinedClassName,
          onResize: (e: any, { size }: any) => handleResize(idx, size.width),
        }),
      };
    });
  }, [colWidths, columns, handleResize]);

  const sortedModels = useMemo(() => {
    let list = [...models];

    const keyword = searchKeyword.trim();
    if (keyword) {
      const normGmid = normalizeGmidQuery(keyword);
      if (normGmid) {
        list = list.filter(m => getModelGmid(m.original_id || '') === normGmid);
      } else {
        list = list.filter(m => modelMatchesKeyword(m, keyword));
      }
    }

    if (tableBillingTypeFilter !== 'all') {
      list = list.filter(m => {
        const br = allBillingRules.find(b => b.id === m.billing_rule_id);
        const type = br ? br.billing_type : 'tokens';
        return type === tableBillingTypeFilter;
      });
    }

    if (!isLibrary && tableStatusFilter !== 'all') {
      const active = tableStatusFilter === 'active' ? 1 : 0;
      list = list.filter(m => m.is_active === active);
    }

    list.sort((a, b) => {
      if (recentlyAddedId != null) {
        if (a.id === recentlyAddedId) return -1;
        if (b.id === recentlyAddedId) return 1;
      }
      if (sortType === 'order_desc') {
        const diff = (b.sort_order ?? 0) - (a.sort_order ?? 0);
        if (diff !== 0) return diff;
        return b.id - a.id;
      }
      if (sortType === 'order_asc') {
        const diff = (a.sort_order ?? 0) - (b.sort_order ?? 0);
        if (diff !== 0) return diff;
        return a.id - b.id;
      }
      if (sortType === 'name_desc') {
        return (b.name || '').localeCompare(a.name || '', 'zh', { sensitivity: 'base', numeric: true });
      }
      if (sortType === 'name_asc') {
        return (a.name || '').localeCompare(b.name || '', 'zh', { sensitivity: 'base', numeric: true });
      }
      if (sortType === 'time_asc') {
        return a.id - b.id;
      }
      if (sortType === 'time_desc') {
        return b.id - a.id;
      }
      const diff = (b.sort_order ?? 0) - (a.sort_order ?? 0);
      if (diff !== 0) return diff;
      return b.id - a.id;
    });
    return list;
  }, [models, searchKeyword, sortType, tableBillingTypeFilter, tableStatusFilter, allBillingRules, recentlyAddedId, isLibrary]);

  // ===== 获取所有真实模型组 =====
  const allModelGroups = useMemo(() => {
    const map = new Map<string, ModelModel[]>();
    const order: string[] = [];
    sortedModels.forEach(m => {
      if (m.original_id && m.original_id.trim() !== '') {
        const key = m.original_id;
        if (!map.has(key)) {
          order.push(key);
          map.set(key, []);
        }
        map.get(key)!.push(m);
      }
    });
    return order
      .map(key => ({
        key,
        model_id: key,
        children: map.get(key)!,
        count: map.get(key)!.length,
        type: 'group' as const,
      }))
      .filter(g => g.count > 1);
  }, [sortedModels]);

  // ===== 获取总条数（用于分页） =====
  const totalCount = useMemo(() => {
    return showGroupsOnly ? allModelGroups.length : sortedModels.length;
  }, [showGroupsOnly, allModelGroups.length, sortedModels.length]);

  // ===== 扁平模型分页切片 =====
  const pagedModels = useMemo(() => {
    if (showGroupsOnly) return [];
    const startIndex = (currentPage - 1) * pageSize;
    return sortedModels.slice(startIndex, startIndex + pageSize);
  }, [sortedModels, currentPage, pageSize, showGroupsOnly]);

  // ===== 按 original_id / model_id 分组逻辑 =====
  const displayGroups = useMemo(() => {
    if (showGroupsOnly) {
      const startIndex = (currentPage - 1) * pageSize;
      return allModelGroups.slice(startIndex, startIndex + pageSize);
    }

    const map = new Map<string, ModelModel[]>();
    const order: string[] = [];
    pagedModels.forEach(m => {
      const key = m.original_id || m.model_id || `__no_id_${m.id}`;
      if (!map.has(key)) {
        order.push(key);
        map.set(key, []);
      }
      map.get(key)!.push(m);
    });
    const groupedData = order.map(key => ({
      key,
      model_id: key.startsWith('__no_id_') ? '' : key,
      children: map.get(key)!,
      count: map.get(key)!.length,
    }));

    const result: any[] = [];
    let currentSingles: any[] = [];
    groupedData.forEach(g => {
      if (g.count === 1) {
        currentSingles.push(g.children[0]);
      } else {
        if (currentSingles.length > 0) {
          result.push({ type: 'singles', children: currentSingles });
          currentSingles = [];
        }
        result.push({ type: 'group', ...g });
      }
    });
    if (currentSingles.length > 0) {
      result.push({ type: 'singles', children: currentSingles });
    }
    return result;
  }, [pagedModels, showGroupsOnly, allModelGroups, currentPage, pageSize]);

  // ===== 当前页模型 ID 集合（全选时仅全选当前页） =====
  const currentPageModelIds = useMemo(() => {
    if (showGroupsOnly) {
      const startIndex = (currentPage - 1) * pageSize;
      const pagedGroups = allModelGroups.slice(startIndex, startIndex + pageSize);
      return pagedGroups.flatMap(g => g.children.map(m => modelRowKey(m)));
    }
    return pagedModels.map(m => modelRowKey(m));
  }, [showGroupsOnly, currentPage, pageSize, allModelGroups, pagedModels]);

  useEffect(() => {
    setCurrentPage(1);
  }, [tableBillingTypeFilter, tableStatusFilter, showGroupsOnly]);

  const hasActiveFilters =
    selectedProvider !== null ||
    selectedApiProvider !== null ||
    selectedType !== null ||
    searchKeyword.trim() !== '' ||
    tableBillingTypeFilter !== 'all' ||
    (!isLibrary && tableStatusFilter !== 'all');

  const resetAllFilters = () => {
    setSelectedProvider(null);
    setSelectedApiProvider(null);
    setSelectedType(null);
    setSearchKeyword('');
    setTableBillingTypeFilter('all');
    setTableStatusFilter('all');
    setCurrentPage(1);
  };

  const handleHeaderTableChange = (_pagination: any, _filters: any, sorter: any) => {
    if (sorter && sorter.columnKey === 'sort_order') {
      setRecentlyAddedId(null);
      setSortType(sorter.order === 'ascend' ? 'order_asc' : 'order_desc');
    }
  };

  // 防御性校准：当数据被删除或过滤导致总页数变小，且 currentPage 大于最大页数时，自动校准页码
  useEffect(() => {
    const maxPage = Math.ceil(totalCount / pageSize);
    if (maxPage > 0 && currentPage > maxPage) {
      setCurrentPage(maxPage);
    }
  }, [totalCount, pageSize, currentPage]);

  return (
    <Card variant="borderless" style={{ width: '100%', minWidth: 0 }}>
      {dialogContext}
      <style>{`
        .monochrome-copy .ant-typography-copy {
          color: var(--text-secondary, #8c8c8c) !important;
          transition: color 0.3s;
        }
        .monochrome-copy .ant-typography-copy:hover {
          color: ${isLight ? '#262626' : '#d9d9d9'} !important;
        }
        .header-only-table .ant-table-tbody {
          display: none !important;
        }
        .header-only-table .ant-table-placeholder {
          display: none !important;
        }
        
        /* 让 table 总是充满 100% 宽度，但通过 min-width 强制阻挡在各列最小拉伸宽度之和 */
        .compact-table .ant-table table {
          width: 100% !important;
          min-width: var(--table-scroll-x, 1170px) !important;
          table-layout: fixed !important;
        }
        
        /* 强制每一列的宽度使用对应的 CSS 变量，确保即使内容较长也会被剪切/折行，而非撑开 */
        .compact-table .col-idx-0 {
          width: var(--col-width-0, 100px) !important;
          min-width: var(--col-width-0, 100px) !important;
          max-width: var(--col-width-0, 100px) !important;
          overflow: hidden !important;
        }
        .compact-table .col-idx-1 {
          width: var(--col-width-1, 200px) !important;
          min-width: var(--col-width-1, 200px) !important;
          max-width: var(--col-width-1, 200px) !important;
          overflow: hidden !important;
        }
        .compact-table .col-idx-2 {
          width: var(--col-width-2, 240px) !important;
          min-width: var(--col-width-2, 240px) !important;
          max-width: var(--col-width-2, 240px) !important;
          overflow: hidden !important;
        }
        .compact-table .col-idx-3 {
          width: var(--col-width-3, 130px) !important;
          min-width: var(--col-width-3, 130px) !important;
          max-width: var(--col-width-3, 130px) !important;
          overflow: hidden !important;
        }
        .compact-table .col-idx-4 {
          width: var(--col-width-4, 250px) !important;
          min-width: var(--col-width-4, 250px) !important;
          overflow: hidden !important;
        }
        .compact-table .col-idx-5 {
          width: var(--col-width-5, 96px) !important;
          min-width: var(--col-width-5, 96px) !important;
          max-width: var(--col-width-5, 96px) !important;
          overflow: hidden !important;
        }
        .compact-table .col-idx-6 {
          width: var(--col-width-6, 104px) !important;
          min-width: var(--col-width-6, 104px) !important;
          max-width: var(--col-width-6, 104px) !important;
          overflow: hidden !important;
        }
        .compact-table .col-idx-7 {
          width: var(--col-width-7, 128px) !important;
          min-width: var(--col-width-7, 128px) !important;
          max-width: var(--col-width-7, 128px) !important;
          overflow: hidden !important;
        }
        

        
        /* 拖拽指示条 hover 高亮效果：只显示单条右侧蓝色竖线，解决双竖线显示冗余问题 */
        .resizable-trigger {
          transition: background-color 0.2s;
        }
        /* 针对 PC 端滚动容器，强制美化并永久显现水平滚动条 */
        .table-scroll-container::-webkit-scrollbar {
          height: 8px !important;
          background-color: transparent;
        }
        .table-scroll-container::-webkit-scrollbar-thumb {
          background-color: ${isLight ? 'rgba(0,0,0,0.18)' : 'rgba(255,255,255,0.18)'} !important;
          border-radius: 4px !important;
        }
        .table-scroll-container::-webkit-scrollbar-thumb:hover {
          background-color: ${isLight ? 'rgba(0,0,0,0.3)' : 'rgba(255,255,255,0.3)'} !important;
        }
        .table-scroll-container::-webkit-scrollbar-track {
          background-color: transparent;
        }
      `}</style>
      {!isEditorOpen ? (
        <>
        <div style={{ display: 'flex', flexDirection: screens.xs ? 'column' : 'row', justifyContent: 'space-between', marginBottom: 12, gap: 12 }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 16, flexWrap: 'wrap' }}>
            <Title level={4} style={{ margin: 0, fontSize: screens.xs ? 18 : 20, fontWeight: 600 }}>{t('models.title')}</Title>
            <Space size={8} wrap align="center">
              <Text type="secondary" style={{ fontSize: 13, whiteSpace: 'nowrap' }}>{t('models.source_category')}</Text>
              <Segmented
                value={sourceFilter}
                onChange={(val) => {
                  const next = val as ModelSourceFilter;
                  setSourceFilter(next);
                  setModels([]);
                  setIsBatchEditMode(false);
                  setSelectedRowKeys([]);
                  setTableStatusFilter('all');
                  setSearchParams(next === 'library' ? { source: 'library' } : {}, { replace: true });
                }}
                options={[
                  {
                    label: (
                      <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                        {t('models.source_custom')}
                        {sourceCounts && (
                          <span style={{ opacity: 0.65, fontSize: 12, fontVariantNumeric: 'tabular-nums' }}>{sourceCounts.custom}</span>
                        )}
                      </span>
                    ),
                    value: 'custom',
                  },
                  {
                    label: (
                      <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                        {t('models.source_system')}
                        {sourceCounts && (
                          <span style={{ opacity: 0.65, fontSize: 12, fontVariantNumeric: 'tabular-nums' }}>{sourceCounts.library}</span>
                        )}
                      </span>
                    ),
                    value: 'library',
                  },
                ]}
              />
            </Space>
          </div>
          <Space className="catalog-actions" wrap size={6}>
            <Input
              prefix={<SearchOutlined />}
              placeholder={t('models.list_search')}
              allowClear
              value={searchKeyword}
              onChange={e => setSearchKeyword(e.target.value)}
              style={{ width: 240 }}
            />
            {hasActiveFilters && (
              <Button icon={<CloseOutlined />} onClick={resetAllFilters}>
                {t('models.reset_filters', '重置筛选')}
              </Button>
            )}
            {auxiliaryCurrencies.length > 0 && (
              <Select 
                value={selectedCurrencyCode} 
                onChange={setSelectedCurrencyCode}
                style={{ width: 140 }}
                options={[
                  { value: '', label: 'USD ($)' },
                  ...auxiliaryCurrencies.map(c => ({ value: c.code, label: `${c.code} (${c.symbol})` }))
                ]}
              />
            )}
            <Button
              icon={showGroupsOnly ? <UnorderedListOutlined /> : <FolderOutlined />}
              onClick={() => setShowGroupsOnly(!showGroupsOnly)}
            >
              {showGroupsOnly ? t('models.view_all_models') : t('models.view_groups')}
            </Button>
            <Button
              icon={<CheckSquareOutlined />}
              type={isBatchEditMode ? 'primary' : 'default'}
              danger={isBatchEditMode}
              onClick={() => {
                setIsBatchEditMode(!isBatchEditMode);
                if (isBatchEditMode) setSelectedRowKeys([]);
              }}
            >
              {isBatchEditMode ? t('common.exit_selection') : t('common.edit_selection')}
            </Button>
            {!isLibrary && (
              <>
                <Button icon={<SyncOutlined />} onClick={() => setSyncModalOpen(true)}>
                  {t('models.sync_catalog')}
                </Button>
                <Button type="primary" icon={<PlusOutlined />} onClick={handleAdd}>{t('models.add_model')}</Button>
              </>
            )}
          </Space>
        </div>
        {isLibrary && (
          <Text type="secondary" style={{ display: 'block', marginBottom: 12, fontSize: 13 }}>
            {t('models.library_hint')}
          </Text>
        )}

      <ClassificationFilter
        providers={providersStats}
        apiProviders={apiProvidersStats}
        types={typesStats}
        selectedProvider={selectedProvider}
        selectedApiProvider={selectedApiProvider}
        selectedType={selectedType}
        onProviderChange={setSelectedProvider}
        onApiProviderChange={setSelectedApiProvider}
        onTypeChange={setSelectedType}
        onManageProviders={() => setIsProviderManagerVisible(true)}
        onManageApiProviders={() => setIsApiProviderManagerVisible(true)}
        onManageTypes={() => setIsTypeManagerVisible(true)}
      />

      {isBatchEditMode && (
        <div style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          flexWrap: 'wrap',
          gap: 8,
          padding: '8px 14px',
          marginBottom: 12,
          borderRadius: 8,
          backgroundColor: isLight ? '#e6f4ff' : '#111b26',
          border: isLight ? '1px solid #91caff' : '1px solid #154173',
          transition: 'all 0.3s ease'
        }}>
          <Space wrap size={10} style={{ alignItems: 'center' }}>
            <Button
              size="small"
              onClick={() => {
                setSelectedRowKeys(prev => Array.from(new Set([...prev, ...currentPageModelIds])));
              }}
            >
              {t('common.select_all')}
            </Button>
            <Button
              size="small"
              disabled={selectedRowKeys.length === 0}
              onClick={() => setSelectedRowKeys([])}
            >
              {t('assets.cancel_selection')}
            </Button>
            <Text strong style={{ fontSize: 13, color: isLight ? '#0958d9' : '#1677ff', marginLeft: 4 }}>
              {t('ui_models.selected', { count: selectedRowKeys.length })}
            </Text>
          </Space>

          <Space wrap size={8}>
            <Button
              size="small"
              type="primary"
              icon={<CheckCircleOutlined />}
              disabled={selectedRowKeys.length === 0}
              loading={batchLoading}
              onClick={() => handleBatchChangeStatus(1)}
            >
              {t('ui_models.enable')}
            </Button>
            <Button
              size="small"
              icon={<StopOutlined />}
              disabled={selectedRowKeys.length === 0}
              loading={batchLoading}
              onClick={() => handleBatchChangeStatus(0)}
            >
              {t('ui_models.disable')}
            </Button>
            <Button
              size="small"
              icon={<FileTextOutlined />}
              disabled={selectedRowKeys.length === 0}
              loading={batchLoading}
              onClick={() => handleBatchChangeLogContent(1)}
            >
              {t('ui_models.log_on')}
            </Button>
            <Button
              size="small"
              icon={<FileOutlined />}
              disabled={selectedRowKeys.length === 0}
              loading={batchLoading}
              onClick={() => handleBatchChangeLogContent(0)}
            >
              {t('ui_models.log_off')}
            </Button>
            {isLibrary ? (
              <Button
                size="small"
                type="primary"
                icon={<CloudUploadOutlined />}
                disabled={selectedRowKeys.length === 0}
                loading={batchLoading}
                onClick={handleBatchPublish}
              >
                {t('models.relist_model')}
              </Button>
            ) : (
              <Button
                size="small"
                icon={<CloudDownloadOutlined />}
                disabled={selectedRowKeys.length === 0}
                loading={batchLoading}
                onClick={handleBatchUnlist}
              >
                {t('models.unlist_model')}
              </Button>
            )}
            <Popconfirm
              title={t('ui_models.confirm_delete')}
              description={t('ui_models.delete_warning', { count: selectedRowKeys.length })}
              onConfirm={handleBatchDelete}
              okText={t('assets.confirm_delete')}
              cancelText={t('common.cancel')}
              okButtonProps={{ danger: true, loading: batchLoading }}
              disabled={selectedRowKeys.length === 0}
            >
              <Button
                size="small"
                danger
                type="primary"
                icon={<DeleteOutlined />}
                disabled={selectedRowKeys.length === 0}
                loading={batchLoading}
              >
                {t('assets.batch_delete')}
              </Button>
            </Popconfirm>
          </Space>
        </div>
      )}

      {screens.xs ? (
        <MobileCardList
          dataSource={pagedModels}
          loading={loading}
          rowKey={modelRowKey}
          pagination={listPagination({
            current: currentPage,
            pageSize,
            total: totalCount,
            onChange,
          })}
          renderCard={(record: any) => {
            const br = allBillingRules.find((b: any) => b.id === record.billing_rule_id);
            const billingTypeVal = br ? br.billing_type : 'tokens';
            const colors: Record<string, string> = { tokens: 'cyan', requests: 'orange', duration: 'purple' };
            return (
              <MobileCard
                title={
                  <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                    {isBatchEditMode && (
                      <Checkbox
                        checked={selectedRowKeys.includes(modelRowKey(record))}
                        onChange={(e) => {
                          const key = modelRowKey(record);
                          if (e.target.checked) {
                            setSelectedRowKeys(prev => [...prev, key]);
                          } else {
                            setSelectedRowKeys(prev => prev.filter(k => k !== key));
                          }
                        }}
                      />
                    )}
                    {record.logo && (
                      <SmartSvgIcon src={`/assets/icons/lobe/${record.logo}.svg`} alt="" style={{ width: 24, height: 24, objectFit: 'contain', borderRadius: 4 }} onError={e => { (e.target as HTMLImageElement).style.display = 'none'; }} />
                    )}
                    <div>
                      <Text strong>{record.name}</Text>
                      <div style={{ marginTop: 4 }}>
                        {!!record.provider_id && <Tag color="default" style={{ fontSize: 10 }}>{getProviderName(record.provider_id)}</Tag>}
                        {!!record.type_id && <Tag color="blue" style={{ fontSize: 10 }}>{getTypeName(record.type_id)}</Tag>}
                      </div>
                    </div>
                  </div>
                }
                extra={
                  <Space size={4}>
                    {!isLibrary && record.library_mid && <Tag color="blue">{t('models.from_library')}</Tag>}
                    {!isLibrary && (
                      <Tag color={record.is_active ? 'success' : 'error'}>{record.is_active ? t('common.active') : t('common.disabled')}</Tag>
                    )}
                  </Space>
                }
              >
                <CardRow label={t('ui_models.model_mid')}>
                  <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-start', gap: 4, maxWidth: '100%', minWidth: 0 }}>
                    <Tag color="purple" style={{ fontFamily: 'monospace', fontSize: 11, margin: 0, marginLeft: -7 }}>{record.mid || '-'}</Tag>
                    <div style={{ display: 'flex', alignItems: 'center', marginLeft: 1, maxWidth: '100%', minWidth: 0 }}>
                      <Text
                        className="model-remark-text"
                        type="secondary"
                        style={{ 
                          fontSize: 11, 
                          color: record.remark ? undefined : 'var(--text-tertiary, #8c8c8c)',
                          cursor: isLibrary ? 'default' : 'pointer',
                        }}
                        ellipsis={{ tooltip: record.remark || false }}
                        editable={isLibrary ? undefined : {
                          tooltip: false,
                          text: record.remark || '',
                          triggerType: ['icon', 'text'],
                          onChange: (val) => handleUpdateRemark(record, val),
                        }}
                      >
                        {record.remark || (isLibrary ? '-' : t('redemptions.add_remark'))}
                      </Text>
                    </div>
                  </div>
                </CardRow>
                <CardRow label={t('models.model_id')}>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                    <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 4 }}>
                      <Tag color="blue" style={{ fontSize: 11, width: 'fit-content', maxWidth: '100%', margin: 0, whiteSpace: 'normal', wordBreak: 'break-all' }}>{record.model_id}</Tag>
                      {record.model_id_alias && (
                        <Text style={{ fontSize: 11, color: 'var(--text-secondary, #8c8c8c)' }}>({record.model_id_alias})</Text>
                      )}
                    </div>
                    {(() => {
                      let rules: { name: string; eid?: string }[] = [];
                      try {
                        if (record.forward_rule_ids) {
                          const ruleIds = JSON.parse(record.forward_rule_ids);
                          if (Array.isArray(ruleIds)) {
                            rules = ruleIds.map((id: number) => {
                              const r = allForwardRules.find(rule => rule.id === id);
                              return r ? { name: r.name, eid: r.eid } : null;
                            }).filter(Boolean) as { name: string; eid?: string }[];
                          }
                        }
                      } catch (e) { }
                      if (rules.length > 0) {
                        return (
                          <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                            {rules.map((rule, idx) => (
                              <div key={idx} style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                                <div style={{ fontSize: 12, color: 'var(--ui-accent)' }}>{rule.name}</div>
                                {rule.eid && (
                                  <div style={{ fontSize: 11, color: 'var(--text-secondary, #8c8c8c)' }}>
                                    EID: <span style={{ fontFamily: 'monospace' }}>{rule.eid}</span>
                                  </div>
                                )}
                              </div>
                            ))}
                          </div>
                        );
                      }
                      return null;
                    })()}
                  </div>
                </CardRow>
                <CardRow label={t('models.billing_type')}>
                  <Space direction="vertical" size={4}>
                    <Tag color={colors[billingTypeVal]} style={{ margin: 0 }}>{t(`models.type_${billingTypeVal}`)}</Tag>
                    {br && (
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                        <a
                          href={billingRulesEditPath(adminPath, br.pid || br.id)}
                          target="_blank"
                          rel="noreferrer"
                          style={{ fontSize: 11, color: 'var(--text-secondary, #8c8c8c)', textDecoration: 'underline' }}
                        >
                          {br.name}
                        </a>
                        {br.pid && <Text type="secondary" style={{ fontSize: 11 }}>PID: {br.pid}</Text>}
                      </div>
                    )}
                  </Space>
                </CardRow>
                <CardRow label={t('models.rates')}>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 4, alignItems: 'flex-end' }}>
                    {br ? <RateDisplay rule={br} multiplier={modelMultiplier(record)} currencySymbol={currencySymbol} formatPrice={formatPrice} /> : <Text type="secondary" italic>{t('ui_models.unbound')}</Text>}
                  </div>
                </CardRow>
                {(record.pre_deduction ?? 0) > 0 && (
                  <CardRow label={t('models.pre_deduction_with_currency', { currency: selectedCurrencyCode || 'USD' })}>
                    <Text style={{ fontSize: 12, color: 'var(--ui-muted)' }}>
                      {formatPrice(record.pre_deduction)}
                    </Text>
                  </CardRow>
                )}
                <CardRow label={t('channels.order_label')}>
                  <div style={{ display: 'flex', alignItems: 'center' }}>
                    <Text
                      editable={isLibrary ? undefined : {
                        tooltip: false,
                        text: String(record.sort_order ?? 0),
                        onChange: (val) => {
                          const num = parseInt(val.trim(), 10);
                          handleUpdateSortOrder(record, isNaN(num) ? 0 : num);
                        },
                      }}
                      style={{
                        fontFamily: 'monospace',
                        fontSize: 12,
                        fontWeight: 600,
                        color: (record.sort_order ?? 0) > 0 ? '#1677ff' : undefined,
                      }}
                    >
                      {record.sort_order ?? 0}
                    </Text>
                  </div>
                </CardRow>
                <CardActions>
                  {isLibrary ? (
                    <>
                      <Button size="small" aria-label={t('common.edit')} icon={<EditOutlined />} onClick={() => handleEdit(record)} />
                      <Button size="small" aria-label={t('models.copy_model')} icon={<CopyOutlined />} onClick={() => openCopyModal(record)} />
                      <Button
                        size="small"
                        icon={<CloudUploadOutlined />}
                        loading={publishingId === modelRowKey(record)}
                        onClick={() => handlePublish(record)}
                      >
                        {t('models.publish_model')}
                      </Button>
                      <Popconfirm title={t('common.confirm_delete')} onConfirm={() => handleDelete(record)}>
                        <Button size="small" aria-label={t('common.delete')} icon={<DeleteOutlined />} danger />
                      </Popconfirm>
                    </>
                  ) : (
                    <>
                      <Button size="small" aria-label={t('common.edit')} icon={<EditOutlined />} onClick={() => handleEdit(record)} />
                      <Button size="small" aria-label={t('models.copy_model')} icon={<CopyOutlined />} onClick={() => openCopyModal(record)} />
                      <Button
                        size="small"
                        icon={<CloudDownloadOutlined />}
                        loading={publishingId === modelRowKey(record)}
                        onClick={() => handleUnlist(record)}
                      >
                        {t('models.unlist_model')}
                      </Button>
                      {!isFromLibrary(record) && (
                        <Popconfirm title={t('common.confirm_delete')} onConfirm={() => handleDelete(record)}>
                          <Button size="small" aria-label={t('common.delete')} icon={<DeleteOutlined />} danger />
                        </Popconfirm>
                      )}
                    </>
                  )}
                </CardActions>
              </MobileCard>
            );
          }}
        />
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12, width: '100%', minWidth: 0 }}>
          <div 
            ref={tableContainerRef}
            className="table-scroll-container"
            style={{ 
              width: '100%', 
              maxWidth: '100%',
              overflowX: 'auto',
              '--col-width-0': `${currentWidthsRef.current[0]}px`,
              '--col-width-1': `${currentWidthsRef.current[1]}px`,
              '--col-width-2': `${currentWidthsRef.current[2]}px`,
              '--col-width-3': `${currentWidthsRef.current[3]}px`,
              '--col-width-4': `${currentWidthsRef.current[4]}px`,
              '--col-width-5': `${currentWidthsRef.current[5]}px`,
              '--col-width-6': `${currentWidthsRef.current[6]}px`,
              '--col-width-7': `${currentWidthsRef.current[7]}px`,
              '--table-scroll-x': `${currentWidthsRef.current.reduce((a, b) => a + b, 0)}px`
            } as React.CSSProperties}
          >
            <div style={{ minWidth: 'var(--table-scroll-x, 1170px)', display: 'flex', flexDirection: 'column', gap: 0 }}>
              {loading ? (
                <Table className="compact-table" dataSource={[]} columns={resizableColumns} loading rowKey="id" tableLayout="fixed" onChange={handleHeaderTableChange} />
              ) : displayGroups.length === 0 ? (
                <Table className="compact-table" dataSource={[]} columns={resizableColumns} rowKey="id" tableLayout="fixed" onChange={handleHeaderTableChange} />
              ) : (
                <>
                  {displayGroups.length > 0 && (
                    <div style={{ marginBottom: 12 }}>
                      <Table
                        className="compact-table header-only-table"
                        dataSource={[]}
                        columns={resizableColumns}
                        components={tableComponents}
                        onChange={handleHeaderTableChange}
                        rowKey="id"
                        size="small"
                        tableLayout="fixed"
                        pagination={false}
                        style={{ marginBottom: 0 }}
                      />
                    </div>
                  )}
                  {displayGroups.map((item, index) => {
                    if (item.type === 'singles') {
                      return (
                        <div
                          key={`singles-${index}`}
                          style={{
                            marginBottom: 12,
                          }}
                        >
                          <Table
                            className="compact-table"
                            dataSource={item.children}
                            columns={resizableColumns}
                            rowKey={modelRowKey}
                            size="small"
                            pagination={false}
                            showHeader={false}
                            tableLayout="fixed"
                            style={{ marginBottom: 0 }}
                            rowSelection={isBatchEditMode ? {
                              selectedRowKeys,
                              onChange: (newKeys: React.Key[]) => {
                                const currentSinglesRowKeys = new Set(item.children.map((c: any) => modelRowKey(c)));
                                setSelectedRowKeys(prev => {
                                  const otherKeys = prev.filter(k => !currentSinglesRowKeys.has(String(k)));
                                  return [...otherKeys, ...newKeys];
                                });
                              }
                            } : undefined}
                          />
                        </div>
                      );
                    }
                    // 多个相同 model_id 的模型分组展示
                    return (
                      <GroupedModelTable
                        key={item.key}
                        group={item}
                        columns={resizableColumns}
                        isLight={isLight}
                        forceCollapsed={showGroupsOnly}
                        onRefresh={fetchModels}
                        setModels={setModels}
                        isBatchEditMode={isBatchEditMode}
                        selectedRowKeys={selectedRowKeys}
                        setSelectedRowKeys={setSelectedRowKeys}
                        isLibrary={isLibrary}
                        onOpenGroupSettings={(grp) => {
                          setGroupDescModal(grp);
                          setGroupDescValue(grp.children[0]?.description || '');
                        }}
                      />
                    );
                  })}
                </>
              )}
            </div>
          </div>
          
          {!loading && totalCount > 0 && (
            <div style={{ display: 'flex', justifyContent: 'flex-end', padding: '0 8px' }}>
              <ListPagination
                current={currentPage}
                pageSize={pageSize}
                total={totalCount}
                onChange={onChange}
                size={screens.xs ? 'small' : undefined}
              />
            </div>
          )}
        </div>
      )}
      </>
      ) : (
        <div className="model-editor">
          <div className="model-editor-header">
            <Title level={3} style={{ margin: 0 }}>
              {editingModel ? t('models.edit_model') : t('models.add_model')}
            </Title>
            <Space>
              <Button disabled={saving} onClick={handleCloseEditor}>{t('common.cancel', '取消')}</Button>
              <Button
                type="primary"
                loading={saving}
                onClick={() => form.submit()}
              >
                {t('models.save_model', '保存模型')}
              </Button>
            </Space>
          </div>
          <div style={{ width: '100%' }}>
            <Form 
              form={form} 
              layout="vertical" 
              onFinish={handleSave} 
              scrollToFirstError={{ behavior: 'auto', block: 'center', focus: true }}
              initialValues={{ is_active: true, enable_log_content: 0, pre_deduction: 1 }}
            >

              <Row gutter={24}>
                {/* 左侧基本配置栏 */}
                <Col xs={24} md={10} xl={10}>
                  <div className="model-main-pane">
                    <Form.Item name="name" label={<Text strong>{t('models.model_name')}</Text>} rules={[{ required: true }]} style={{ marginBottom: 12 }}>
                      <Input placeholder="e.g. GPT-4o" />
                    </Form.Item>
                    
                    <Form.Item name="model_id" label={<Text strong>{t('models.model_request_id_label', `${t('models.model_id')}(模型请求ID)`)}</Text>} rules={[{ required: true, whitespace: true, message: t('models.model_id_required') }]} style={{ marginBottom: 12 }}>
                      <Input readOnly={Boolean(editingModel)} placeholder="e.g. gpt-4o" />
                    </Form.Item>

                    {/* 模型ID别名映射 */}
                    <div style={{ marginBottom: 12, padding: '8px 12px', borderRadius: 6, border: '1px solid var(--border-color, #f0f0f0)', background: isLight ? '#fafafa' : 'rgba(255,255,255,0.02)' }}>
                      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: aliasEnabled ? 8 : 0 }}>
                        <Text style={{ fontSize: 13 }}>{t('models.alias_mapping', '模型ID别名映射')}</Text>
                        <Switch size="small" checked={aliasEnabled} onChange={(checked) => { setAliasEnabled(checked); if (!checked) form.setFieldsValue({ model_id_alias: '' }); }} />
                      </div>
                      {aliasEnabled && (
                        <>
                          <Form.Item name="model_id_alias" style={{ marginBottom: 4 }}>
                            <Input placeholder={t('models.alias_placeholder', '填写真实的上游模型ID，如 Kling@3.0')} />
                          </Form.Item>
                          <div style={{ fontSize: 11, color: 'var(--text-secondary, #8c8c8c)' }}>
                            {t('models.alias_hint', '渠道的模型映射优先级最高。只有渠道未设置映射时，才会使用此处的模型别名。')}
                          </div>
                        </>
                      )}
                    </div>
                    
                    <Form.Item name="original_id" label={<Text strong>{t('models.original_id_label', '模型原始ID(把所有的相同的模型合并显示)')}</Text>} style={{ marginBottom: 12 }} extra={<span style={{ fontSize: 11, color: 'var(--text-secondary, #8c8c8c)' }}>{t('models.original_id_hint', '如果不填，默认使用模型请求ID合并。')}</span>}>
                      <Input placeholder="e.g. gpt-4o" />
                    </Form.Item>
                    
                    <Form.Item noStyle shouldUpdate={(prevValues, currentValues) => prevValues.model_id !== currentValues.model_id || prevValues.original_id !== currentValues.original_id}>
                      {({ getFieldValue }) => {
                        if (editingModel) return null;
                        const currentModelId = getFieldValue('model_id')?.trim();
                        if (models.some(m => m.model_id === currentModelId)) return null;
                        const currentOriginalId = getFieldValue('original_id')?.trim();
                        const targetId = currentOriginalId || currentModelId;
                        if (targetId) {
                          const existingCount = models.filter(m => (m.original_id || m.model_id) === targetId).length;
                          if (existingCount > 0) {
                            return (
                              <div role="status" style={{ marginBottom: 12, fontSize: 12, color: "var(--ant-color-text-secondary)" }}>
                                {t('models.original_id_merge_tip', { id: targetId, count: existingCount, defaultValue: `该 ID (${targetId}) 已有 ${existingCount} 个模型，新模型将在模型中心中与其自动归为同组显示。` })}
                              </div>
                            );
                          }
                        }
                        return null;
                      }}
                    </Form.Item>

                    <Row gutter={10}>
                      <Col span={12}>
                        <Form.Item name="provider_id" className="model-chooser">
                          <ModelChoice label={t('models.provider')} {...choiceProps('provider')}
                            renderValue={id => {
                              const item = allProviders.find(p => p.id === id);
                              return item && localizeClassificationName(item, i18n.language, t);
                            }}
                          />
                        </Form.Item>
                      </Col>
                      <Col span={12}>
                        <Form.Item name="api_provider_id" className="model-chooser">
                          <ModelChoice label={t('models.api_provider')} {...choiceProps('api_provider')}
                            renderValue={id => {
                              const item = allApiProviders.find(p => p.id === id);
                              return item && localizeClassificationName(item, i18n.language, t);
                            }}
                          />
                        </Form.Item>
                      </Col>
                    </Row>

                    <Form.Item
                      name="logo"
                      label={<Text strong>{t('models.model_logo', '模型 Logo')}</Text>}
                      style={{ marginBottom: 12 }}
                      getValueFromEvent={(icon) => icon?.name ?? ''}
                    >
                      <IconPicker
                        onChange={(icon) => {
                          logoManuallyEditedRef.current = Boolean(icon?.name);
                        }}
                        placeholder={t('models.select_model_icon', '选择模型图标')}
                      />
                    </Form.Item>

                    <Form.Item name="description" label={<Text strong>{t('models.model_desc_label', '模型简介')}</Text>} style={{ marginBottom: 12 }}>
                      <Input.TextArea placeholder={t('models.model_desc_placeholder', '模型简介，可以在前台展示给用户')} rows={1} />
                    </Form.Item>

                    <Form.Item name="remark" label={<Text strong>{t('models.internal_remark', '内部备注')}</Text>} style={{ marginBottom: 12 }}>
                      <Input.TextArea placeholder={t('models.internal_remark_placeholder', '内部备注信息，仅管理员可见')} rows={1} />
                    </Form.Item>



                    <div style={{ marginBottom: 16 }}>
                      <Text strong style={{ display: 'block', marginBottom: 8 }}>{t('models.association_settings', '关联设置')}</Text>

                      <Form.Item name="type_id" className="model-chooser" rules={[
                        { required: true, message: t('models.type_required') },
                      ]}>
                        <ModelChoice label={t('models.type')} required {...choiceProps('type')}
                          renderValue={id => {
                            const item = allTypes.find(p => p.id === id);
                            return item && localizeClassificationName(item, i18n.language, t);
                          }}
                        />
                      </Form.Item>
                      <Form.Item name="billing_rule_id" className="model-chooser" rules={[
                        { required: true, message: t('models.billing_rule_required') },
                      ]}>
                        <ModelChoice label={t('models.billing_template')} required {...choiceProps('billing_rule')}
                          renderValue={id => {
                            const rule = allBillingRules.find(r => r.id === id);
                            return rule ? <>{rule.name} {rule.pid && <small>PID {rule.pid}</small>}</>
                              : <Text type="danger">{t('models.billing_template_invalid')}</Text>;
                          }}
                        />
                      </Form.Item>
                      <Form.Item name="forward_rule_ids" className="model-chooser" rules={[
                        { required: true, type: 'array', min: 1, message: t('models.forward_rule_required') },
                      ]}>
                        <ModelChoice label={t('models.mount_forward_rules')} required {...choiceProps('forward_rules')}
                          renderValue={id => {
                            const rule = allForwardRules.find(r => r.id === id);
                            return rule ? <>{rule.name} {rule.eid && <small>EID {rule.eid}</small>}</> : <Text type="danger">#{id} · {t('common.disabled')}</Text>;
                          }}
                        />
                      </Form.Item>
                    </div>

                    <Row gutter={16}>
                       <Col span={12}>
                           <Form.Item name="sort_order" label={<Text strong>{t('models.sort_order', '页面排序')}</Text>} initialValue={0} extra={<span style={{ fontSize: 11, color: 'var(--text-secondary, #8c8c8c)' }}>{t('models.sort_order_hint', '数值越大在列表中显示越靠前')}</span>}>
                              <InputNumber style={{ width: '100%' }} precision={0} placeholder={t('models.sort_order_placeholder', '越大越靠前')} />
                           </Form.Item>
                       </Col>
                       <Col span={12}>
                         <Form.Item
                           name="pre_deduction"
                           label={<Text strong>{t('models.pre_deduction_with_currency', { currency: 'USD' })}</Text>}
                           rules={[{ validator: async (_, value) => {
                             if (preDeduction(value) === null) throw new Error(t('ui_models.pre_amount'));
                           } }]}
                         >
                           <InputNumber stringMode style={{ width: '100%' }} step={0.01} placeholder="1" />
                         </Form.Item>
                       </Col>
                       <Col span={12}>
                           <Form.Item name="is_active" htmlFor={undefined} label={<Text strong>{t('common.status')}</Text>} valuePropName="checked" initialValue={true}>
                              <Switch />
                           </Form.Item>
                       </Col>
                       <Col span={12}>
                           <Form.Item name="enable_log_content" htmlFor={undefined} label={<Text strong>{t('models.enable_log_content', '记录上下文')}</Text>} valuePropName="checked" initialValue={false}>
                              <Switch />
                           </Form.Item>
                       </Col>
                    </Row>
                    <ModelMultipliers legacy={editingModel?.discount_schedule} />
                  </div>
                </Col>

                {/* 右侧交互选择栏 */}
                <Col xs={24} md={14} xl={14}>
                  <EditorOptions
                    mobile={mobileEditor}
                    open={choiceOpen}
                    title={choiceTitles[activeRightPanel]}
                    onClose={() => setChoiceOpen(false)}
                  >
                    <Form.Item shouldUpdate noStyle>
                      {() => {
                        if (activeRightPanel === 'provider') {
                          return (
                            <div style={{ animation: 'fadeIn 0.2s' }}>
                              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 12 }}>
                                <Title level={4} style={{ margin: 0 }}>{t('models.select_provider', '选择官方服务商')}</Title>
                                <Button type="dashed" size="small" onClick={() => setIsProviderManagerVisible(true)}>{t('models.manage_providers', '管理官方服务商')}</Button>
                              </div>
                              <Row gutter={[6, 6]}>
                                <Col xs={6} sm={4} md={3}>
                                  <button type="button" className="model-choice-option" aria-pressed={!form.getFieldValue('provider_id')}
                                    onClick={() => {
                                      const nextValues: Record<string, any> = { provider_id: null };
                                      if (!logoManuallyEditedRef.current) {
                                        nextValues.logo = '';
                                      }
                                      form.setFieldsValue(nextValues);
                                      setChoiceOpen(false);
                                    }}
                                    style={{
                                      aspectRatio: '1 / 1',
                                      padding: '6px 4px',
                                      borderRadius: 6,
                                      cursor: 'pointer',
                                      border: !form.getFieldValue('provider_id') ? '1.5px solid var(--ui-accent)' : '1px solid var(--ui-border)',
                                      background: !form.getFieldValue('provider_id') ? 'var(--ui-tint)' : 'var(--ui-panel)',
                                      display: 'flex',
                                      flexDirection: 'column',
                                      alignItems: 'center',
                                      justifyContent: 'center',
                                      gap: 4,
                                      transition: 'border-color .16s, background-color .16s'
                                    }}
                                  >
                                    <CloseOutlined style={{ fontSize: 16, color: 'var(--text-secondary)' }} />
                                    <span style={{ fontWeight: !form.getFieldValue('provider_id') ? 600 : 400, fontSize: 11, color: 'var(--text-secondary)', textAlign: 'center' }}>{t('models.clear_selection', '清除选择')}</span>
                                  </button>
                                </Col>
                                {allProviders.map(p => {
                                  const selected = form.getFieldValue('provider_id') === p.id;
                                  const label = localizeClassificationName(p, i18n.language, t);
                                  return (
                                    <Col xs={6} sm={4} md={3} key={p.id}>
                                      <button type="button" className="model-choice-option" aria-pressed={selected}
                                        onClick={() => {
                                          const nextValues: Record<string, any> = { provider_id: p.id };
                                          if (!logoManuallyEditedRef.current) {
                                            nextValues.logo = p.logo ?? '';
                                          }
                                          form.setFieldsValue(nextValues);
                                          setChoiceOpen(false);
                                        }}
                                        style={{
                                          aspectRatio: '1 / 1',
                                          padding: '6px 4px',
                                          borderRadius: 6,
                                          cursor: 'pointer',
                                          border: selected ? '1.5px solid var(--ui-accent)' : '1px solid var(--ui-border)',
                                          background: selected ? 'var(--ui-tint)' : 'var(--ui-panel)',
                                          display: 'flex',
                                          flexDirection: 'column',
                                          alignItems: 'center',
                                          justifyContent: 'center',
                                          gap: 4,
                                          transition: 'border-color .16s, background-color .16s'
                                        }}
                                      >
                                        {p.logo ? (
                                          <SmartSvgIcon src={`/assets/icons/lobe/${p.logo}.svg`} alt="" style={{ width: 20, height: 20, flexShrink: 0, objectFit: 'contain' }} onError={e => { (e.target as HTMLImageElement).style.display = 'none'; }} />
                                        ) : (
                                          <div style={{ width: 20, height: 20, borderRadius: 4, flexShrink: 0, background: 'rgba(128,128,128,0.15)', display: 'flex', alignItems: 'center', justifyContent: 'center', fontSize: 11, fontWeight: 600 }}>{(p.name_en || p.name).charAt(0)}</div>
                                        )}
                                        <span title={label} style={{ fontWeight: selected ? 600 : 400, fontSize: 11.5, textAlign: 'center', width: '100%', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{label}</span>
                                      </button>
                                    </Col>
                                  );
                                })}
                              </Row>
                            </div>
                          );
                        }


                        if (activeRightPanel === 'api_provider') {
                          return (
                            <div style={{ animation: 'fadeIn 0.2s' }}>
                              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 12 }}>
                                <Title level={4} style={{ margin: 0 }}>{t('models.select_api_provider', '选择API服务商')}</Title>
                                <Button type="dashed" size="small" onClick={() => setIsApiProviderManagerVisible(true)}>{t('models.manage_api_providers', '管理API服务商')}</Button>
                              </div>
                              <Row gutter={[6, 6]}>
                                <Col xs={6} sm={4} md={3}>
                                  <button type="button" className="model-choice-option" aria-pressed={!form.getFieldValue('api_provider_id')}
                                    onClick={() => { form.setFieldsValue({ api_provider_id: null }); setChoiceOpen(false); }}
                                    style={{
                                      aspectRatio: '1 / 1',
                                      padding: '6px 4px',
                                      borderRadius: 6,
                                      cursor: 'pointer',
                                      border: form.getFieldValue('api_provider_id') === null ? '1.5px solid var(--ui-accent)' : '1px solid var(--ui-border)',
                                      background: form.getFieldValue('api_provider_id') === null ? 'var(--ui-tint)' : 'var(--ui-panel)',
                                      display: 'flex',
                                      flexDirection: 'column',
                                      alignItems: 'center',
                                      justifyContent: 'center',
                                      gap: 4,
                                      transition: 'border-color .16s, background-color .16s'
                                    }}
                                  >
                                    <CloseOutlined style={{ fontSize: 16, color: 'var(--text-secondary)' }} />
                                    <span style={{ fontSize: 11, fontWeight: form.getFieldValue('api_provider_id') === null ? 600 : 400, color: 'var(--text-secondary)', textAlign: 'center' }}>{t('models.clear_selection', '清除选择')}</span>
                                  </button>
                                </Col>
                                {allApiProviders.map(p => {
                                  const selected = form.getFieldValue('api_provider_id') === p.id;
                                  const label = localizeClassificationName(p, i18n.language, t);
                                  return (
                                    <Col xs={6} sm={4} md={3} key={p.id}>
                                      <button type="button" className="model-choice-option" aria-pressed={selected}
                                        onClick={() => { form.setFieldsValue({ api_provider_id: p.id }); setChoiceOpen(false); }}
                                        style={{
                                          aspectRatio: '1 / 1',
                                          padding: '6px 4px',
                                          borderRadius: 6,
                                          cursor: 'pointer',
                                          border: selected ? '1.5px solid var(--ui-accent)' : '1px solid var(--ui-border)',
                                          background: selected ? 'var(--ui-tint)' : 'var(--ui-panel)',
                                          display: 'flex',
                                          flexDirection: 'column',
                                          alignItems: 'center',
                                          justifyContent: 'center',
                                          gap: 4,
                                          transition: 'border-color .16s, background-color .16s'
                                        }}
                                      >
                                        {p.logo ? (
                                          <SmartSvgIcon src={`/assets/icons/lobe/${p.logo}.svg`} alt="" style={{ width: 20, height: 20, flexShrink: 0, objectFit: 'contain' }} onError={e => { (e.target as HTMLImageElement).style.display = 'none'; }} />
                                        ) : (
                                          <div style={{ width: 20, height: 20, borderRadius: 4, flexShrink: 0, background: 'rgba(128,128,128,0.15)', display: 'flex', alignItems: 'center', justifyContent: 'center', fontSize: 11, fontWeight: 600 }}>{(p.name_en || p.name).charAt(0)}</div>
                                        )}
                                        <div title={label} style={{ fontSize: 11.5, fontWeight: selected ? 600 : 400, textAlign: 'center', width: '100%', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                          {label}
                                        </div>
                                      </button>
                                    </Col>
                                  );
                                })}
                              </Row>
                            </div>
                          );
                        }

                        if (activeRightPanel === 'type') {
                          return (
                            <div style={{ animation: 'fadeIn 0.2s' }}>
                              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 12 }}>
                                <Title level={4} style={{ margin: 0 }}>{t('models.select_type', '选择模型类型')}</Title>
                                <Button type="dashed" size="small" onClick={() => setIsTypeManagerVisible(true)}>{t('models.manage_types', '管理类型')}</Button>
                              </div>
                              <Row gutter={[6, 6]}>
                                {allTypes.map(item => {
                                  const selected = form.getFieldValue('type_id') === item.id;
                                  const sysIcon = renderTypeSystemIcon(item.name_en || item.name, 18);
                                  const label = localizeClassificationName(item, i18n.language, t);
                                  return (
                                    <Col xs={6} sm={4} md={3} key={item.id}>
                                      <button type="button" className="model-choice-option" aria-pressed={selected}
                                        onClick={() => {
                                          if (form.getFieldValue('type_id') !== item.id) {
                                            form.setFieldsValue({ type_id: item.id, feature_attributes: [] });
                                          }
                                        }}
                                        style={{
                                          aspectRatio: '1 / 1',
                                          padding: '6px 4px',
                                          borderRadius: 6,
                                          cursor: 'pointer',
                                          border: selected ? '1.5px solid var(--ui-accent)' : '1px solid var(--ui-border)',
                                          background: selected ? 'var(--ui-tint)' : 'var(--ui-panel)',
                                          display: 'flex',
                                          flexDirection: 'column',
                                          alignItems: 'center',
                                          justifyContent: 'center',
                                          gap: 4,
                                          transition: 'border-color .16s, background-color .16s'
                                        }}
                                      >
                                        {sysIcon ? (
                                          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', width: 20, height: 20, color: selected ? 'var(--ui-accent)' : (isLight ? 'rgba(0,0,0,0.7)' : 'rgba(255,255,255,0.8)') }}>
                                            {sysIcon}
                                          </div>
                                        ) : item.logo ? (
                                          <SmartSvgIcon src={`/assets/icons/lobe/${item.logo}.svg`} alt="" style={{ width: 20, height: 20, flexShrink: 0, objectFit: 'contain' }} onError={e => { (e.target as HTMLImageElement).style.display = 'none'; }} />
                                        ) : (
                                          <div style={{ width: 20, height: 20, borderRadius: 4, flexShrink: 0, background: 'rgba(128,128,128,0.15)', display: 'flex', alignItems: 'center', justifyContent: 'center', fontSize: 11, fontWeight: 600 }}>{(item.name_en || item.name).charAt(0)}</div>
                                        )}
                                        <span title={label} style={{ fontWeight: selected ? 600 : 400, fontSize: 11.5, textAlign: 'center', width: '100%', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{label}</span>
                                      </button>
                                    </Col>
                                  );
                                })}
                              </Row>

                              {/* 二级功能属性选择 */}
                              <Form.Item noStyle shouldUpdate={(prev, cur) => prev.type_id !== cur.type_id}>
                                {({ getFieldValue }) => {
                                  const typeId = getFieldValue('type_id');
                                  if (!typeId) return null; // 只有选择了类型才显示

                                  const typeObj = allTypes.find(tp => tp.id === typeId);
                                  let options: {label: string, value: string}[] = [];

                                  if (typeObj && typeObj.default_features) {
                                    try {
                                      const defaultFeatures = JSON.parse(typeObj.default_features);
                                      if (Array.isArray(defaultFeatures)) {
                                        const values = defaultFeatures.filter((v) => typeof v === 'string');
                                        const list = (typeObj.name || '').includes('图片') ? imageFeatureOptions(values) : values;
                                        options = list.map(v => ({ label: v, value: v }));
                                      }
                                    } catch (e) {
                                      console.error("Failed to parse default_features:", e);
                                    }
                                  }
                                  return (
                                    <div style={{ marginTop: 24, padding: '16px', background: isLight ? '#fff' : 'rgba(255,255,255,0.02)', borderRadius: 8, border: isLight ? '1px solid #e5e4e7' : '1px solid #303030' }}>
                                      <div style={{ marginBottom: 12, display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
                                        <Text strong>{t('models.secondary_features_title', '二级功能属性选择')}</Text>
                                        <Space size={8}>
                                          {options.length > 0 && (
                                            <>
                                              <Button
                                                type="link"
                                                size="small"
                                                style={{ padding: 0, height: 'auto', fontSize: 12 }}
                                                onClick={() => form.setFieldsValue({ feature_attributes: options.map(o => o.value) })}
                                              >
                                                {t('models.select_all_default', '全选默认')}
                                              </Button>
                                              <Button
                                                type="link"
                                                size="small"
                                                style={{ padding: 0, height: 'auto', fontSize: 12 }}
                                                onClick={() => form.setFieldsValue({ feature_attributes: [] })}
                                              >
                                                {t('common.clear', '清空')}
                                              </Button>
                                            </>
                                          )}
                                          <Text type="secondary" style={{ fontSize: 12 }}>{t('models.custom_feature_hint', '支持自定义输入添加')}</Text>
                                        </Space>
                                      </div>
                                      <Form.Item name="feature_attributes" style={{ marginBottom: 0 }}>
                                        <FeatureTagsSelect options={options.map(o => o.value)} />
                                      </Form.Item>
                                    </div>
                                  );
                                }}
                              </Form.Item>

                            </div>
                          );
                        }

                        if (activeRightPanel === 'billing_rule') {
                          const filteredBillingRules = allBillingRules.filter(b => {
                            const matchType = billingTypeFilter === 'all' || b.billing_type === billingTypeFilter;
                            const matchRule = billingTypeFilter === 'all' || billingRuleFilter === 'all'
                              || (billingRuleFilter === 'claude' ? isClaudeRule(b) : (billingRuleFilter === 'standard' ? (b.billing_rule === 'standard' && !isClaudeRule(b)) : b.billing_rule === billingRuleFilter));
                            const matchKeyword = !billingSearchKeyword || b.name.toLowerCase().includes(billingSearchKeyword.toLowerCase());
                            return matchType && matchRule && matchKeyword;
                          });

                          return (
                            <div style={{ animation: 'fadeIn 0.2s' }}>
                              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 10, gap: 8, flexWrap: 'wrap' }}>
                                {!mobileEditor && <Title level={4} style={{ margin: 0 }}>{t('models.select_billing_template', '选择计费基础定价模板')}</Title>}
                                <Input
                                  placeholder={t('models.search_template_placeholder', '搜索模板名称...')}
                                  prefix={<SearchOutlined style={{ color: 'var(--text-secondary)' }} />}
                                  style={{ flex: '1 1 160px', minWidth: 0 }}
                                  value={billingSearchKeyword}
                                  onChange={e => setBillingSearchKeyword(e.target.value)}
                                  allowClear
                                />
                                <ReloadChoices loading={rulesLoading} onReload={fetchAllClassifications} />
                              </div>
                              <div style={{ marginBottom: 8 }}>
                                <div style={{ color: 'var(--text-secondary)', fontSize: 12, lineHeight: '18px', marginBottom: 4 }}>
                                  <span style={{ color: '#ff4d4f', marginRight: 3, fontFamily: 'SimSun, sans-serif' }}>*</span>{t('models.billing_type_label', '计费类型')}
                                </div>
                                <Radio.Group
                                  value={billingTypeFilter}
                                  onChange={e => {
                                    setBillingTypeFilter(e.target.value);
                                    setBillingRuleFilter('all');
                                  }}
                                  buttonStyle="solid"
                                  size="small"
                                >
                                  <Radio.Button value="all" style={{ fontSize: 11.5, paddingInline: 8, height: 22, lineHeight: '20px' }}>{t('common.all', '全部')}</Radio.Button>
                                  <Radio.Button value="tokens" style={{ fontSize: 11.5, paddingInline: 8, height: 22, lineHeight: '20px' }}>{t('models.billing_type_tokens', 'Token计费')}</Radio.Button>
                                  <Radio.Button value="requests" style={{ fontSize: 11.5, paddingInline: 8, height: 22, lineHeight: '20px' }}>{t('models.billing_type_requests', '按次计费')}</Radio.Button>
                                  <Radio.Button value="duration" style={{ fontSize: 11.5, paddingInline: 8, height: 22, lineHeight: '20px' }}>{t('models.billing_type_duration', '时长计费')}</Radio.Button>
                                </Radio.Group>
                              </div>
                              {billingTypeFilter !== 'all' && (
                                <div style={{ marginBottom: 10 }}>
                                  <div style={{ color: 'var(--text-secondary)', fontSize: 12, lineHeight: '18px', marginBottom: 4 }}>
                                    <span style={{ color: '#ff4d4f', marginRight: 3, fontFamily: 'SimSun, sans-serif' }}>*</span>
                                    {billingTypeFilter === 'tokens'
                                      ? t('models.token_billing_rule_label', 'token计费规则')
                                      : billingTypeFilter === 'requests'
                                        ? t('models.request_billing_rule_label', '按次计费规则')
                                        : t('models.duration_billing_rule_label', '时长计费规则')}
                                  </div>
                                  <Radio.Group
                                    value={billingRuleFilter}
                                    onChange={e => setBillingRuleFilter(e.target.value)}
                                    buttonStyle="solid"
                                    size="small"
                                    style={{ display: 'flex', flexWrap: 'wrap', rowGap: 4 }}
                                  >
                                    <Radio.Button value="all" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('common.all', '全部')}</Radio.Button>
                                    {billingTypeFilter === 'tokens' && (
                                      <>
                                        <Radio.Button value="standard" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_standard')}</Radio.Button>
                                        <Radio.Button value="claude" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_claude', 'Claude 计费')}</Radio.Button>
                                        <Radio.Button value="kimi_chat" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_kimi_cache', 'Kimi 缓存')}</Radio.Button>
                                        <Radio.Button value="multimodal" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_multimodal')}</Radio.Button>
                                        <Radio.Button value="gpt_billing" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_gpt_image', 'GPT图片计费')}</Radio.Button>
                                        <Radio.Button value="tiered" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_tiered')}</Radio.Button>
                                        <Radio.Button value="doubao_chat" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_doubao_chat', '豆包聊天阶梯')}</Radio.Button>
                                        <Radio.Button value="seedance2.0" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_seedance2', 'Seedance 2 规则')}</Radio.Button>
                                        <Radio.Button value="seedance1.5pro" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_seedance15', 'Seedance 1.5 规则')}</Radio.Button>
                                        <Radio.Button value="seedance1.0" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_seedance1', 'Seedance 1 规则')}</Radio.Button>
                                        <Radio.Button value="glm_5_3" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>glm 5.3</Radio.Button>
                                      </>
                                    )}
                                    {billingTypeFilter === 'requests' && (
                                      <>
                                        <Radio.Button value="fixed" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_fixed_rate', '固定费率')}</Radio.Button>
                                        <Radio.Button value="per_image" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_per_image', '按张收费')}</Radio.Button>
                                        <Radio.Button value="image_resolution" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_image_resolution', '分辨率 K')}</Radio.Button>
                                        <Radio.Button value="image_resolution_io" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_image_resolution_io', '分辨率 K(双向)')}</Radio.Button>
                                        <Radio.Button value="image_size_pixel" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_image_size_pixel', '分辨率像素')}</Radio.Button>
                                        <Radio.Button value="vidu_image" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_vidu_image', 'Vidu 图片')}</Radio.Button>
                                        <Radio.Button value="volc_seedream_pro" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_volc_seedream_pro', '火山 Seedream 5.0 Pro')}</Radio.Button>
                                        <Radio.Button value="characters" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_characters', '字符计费')}</Radio.Button>
                                      </>
                                    )}
                                    {billingTypeFilter === 'duration' && (
                                      <>
                                        <Radio.Button value="standard" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_fixed_duration', '固定时长')}</Radio.Button>
                                        <Radio.Button value="video_resolution" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_video_resolution', '分辨率阶梯')}</Radio.Button>
                                        <Radio.Button value="minimax_h3" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_minimax_h3', 'MiniMax (秒价+参考图)')}</Radio.Button>
                                        <Radio.Button value="video_seconds_io" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_video_seconds_io', '双向秒价 + 参考图')}</Radio.Button>
                                        <Radio.Button value="video_seconds_ref" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_video_seconds_ref', '双向秒价 + 参考视频')}</Radio.Button>
                                        <Radio.Button value="fal_ref_video" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>fal H3-MAX</Radio.Button>
                                        <Radio.Button value="video_quality" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_video_quality', '画质与帧率')}</Radio.Button>
                                        <Radio.Button value="kling_video" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_kling_video', '可灵视频')}</Radio.Button>
                                        <Radio.Button value="kling4_video" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_kling4_video', '可灵 4.0 视频')}</Radio.Button>
                                        <Radio.Button value="vidu_video" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_vidu_video', 'Vidu 视频')}</Radio.Button>
                                        <Radio.Button value="volc_audio_gen" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_volc_audio_gen', '火山音频生成')}</Radio.Button>
                                        {allBillingRules.some(b => b.billing_rule === 'volc_enhance_cascade') && (
                                          <Radio.Button value="volc_enhance_cascade" style={{ fontSize: 11.5, paddingInline: 7, height: 22, lineHeight: '20px' }}>{t('models.rule_volc_enhance_cascade', '火山级联封装')}</Radio.Button>
                                        )}
                                      </>
                                    )}
                                  </Radio.Group>
                                </div>
                              )}
                              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                                {filteredBillingRules.length > 0 ? filteredBillingRules.map(b => {
                                  const selected = form.getFieldValue('billing_rule_id') === b.id;
                                  return (
                                    <button type="button" className="model-choice-option" aria-pressed={selected}
                                      key={b.id}
                                      onClick={() => { form.setFieldsValue({ billing_rule_id: b.id }); setChoiceOpen(false); }}
                                      style={{
                                        padding: '7px 12px',
                                        borderRadius: 6,
                                        cursor: 'pointer',
                                        border: selected ? '1.5px solid var(--ui-accent)' : '1px solid var(--ui-border)',
                                        background: selected ? 'var(--ui-tint)' : 'var(--ui-panel)',
                                        display: 'flex',
                                        justifyContent: 'space-between',
                                        alignItems: 'center',
                                        transition: 'border-color .16s, background-color .16s'
                                      }}
                                    >
                                      <div style={{ display: 'flex', flexDirection: 'column', gap: 4, flex: 1, overflow: 'hidden' }}>
                                        <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                                          <span style={{ fontWeight: selected ? 600 : 500, fontSize: 13.5, color: selected ? 'var(--ui-accent)' : 'inherit' }}>{b.name}</span>
                                          {b.pid && <Tag color="blue" variant="filled" style={{ margin: 0, fontSize: 10, padding: '0 4px', lineHeight: '16px' }}>PID: {b.pid}</Tag>}
                                          <Tag color={b.billing_type === 'tokens' ? 'green' : (b.billing_type === 'requests' ? 'orange' : 'purple')} variant="filled" style={{ margin: 0, fontSize: 10, padding: '0 4px', lineHeight: '16px' }}>
                                            {b.billing_type === 'tokens'
                                              ? t('models.billing_tag_tokens', '按Token')
                                              : b.billing_type === 'requests'
                                                ? t('models.billing_tag_requests', '按次')
                                                : t('models.billing_tag_duration', '按时长')}
                                          </Tag>
                                        </div>
                                        <div style={{ background: isLight ? 'rgba(0,0,0,0.025)' : 'rgba(255,255,255,0.03)', padding: '3px 8px', borderRadius: 4, fontSize: 11.5, lineHeight: '1.4' }}>
                                          <RateDisplay rule={b} currencySymbol={currencySymbol} formatPrice={formatPrice} />
                                        </div>
                                      </div>
                                      <div style={{
                                        width: 16,
                                        height: 16,
                                        borderRadius: '50%',
                                        border: selected ? '4.5px solid var(--ui-accent)' : (isLight ? '1px solid #d9d9d9' : '1px solid rgba(255,255,255,0.2)'),
                                        background: selected ? '#fff' : 'transparent',
                                        transition: 'border-color .16s, background-color .16s',
                                        flexShrink: 0,
                                        marginLeft: 12
                                      }} />
                                    </button>
                                  );
                                }) : (
                                  <Empty description={t('models.no_matching_billing_templates')} style={{ margin: '40px 0' }}>
                                    {!rulesLoading && !allBillingRules.length && (
                                      <Button
                                        href={billingRulesNewPath(adminPath)}
                                        target="_blank"
                                        rel="noopener"
                                        onClick={refreshRulesOnReturn}
                                      >
                                        {t('models.create_billing_rule')}
                                      </Button>
                                    )}
                                  </Empty>
                                )}
                              </div>
                            </div>
                          );
                        }

                        if (activeRightPanel === 'forward_rules') {
                          const val = readForwardIds(form.getFieldValue('forward_rule_ids'));
                          const categories = Array.from(new Set(allForwardRules.map(r => r.category).filter(Boolean)));

                          const filteredForwardRules = allForwardRules.filter(r => {
                            const matchCategory = forwardRuleCategoryFilter === 'all' || r.category === forwardRuleCategoryFilter;
                            if (!matchCategory) return false;
                            if (!forwardRuleSearchKeyword) return true;
                            const keyword = forwardRuleSearchKeyword.toLowerCase();
                            return (
                              r.name.toLowerCase().includes(keyword) ||
                              (r.eid && String(r.eid).toLowerCase().includes(keyword)) ||
                              (r.category && String(r.category).toLowerCase().includes(keyword))
                            );
                          });

                          return (
                            <div style={{ animation: 'fadeIn 0.2s' }}>
                              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 10, gap: 8, flexWrap: 'wrap' }}>
                                {!mobileEditor && <Title level={4} style={{ margin: 0 }}>{t('models.mount_forward_rules', '挂载转发规则组合')}</Title>}
                                <Input
                                  placeholder={t('models.search_name_or_eid', '搜索名称或 EID...')}
                                  prefix={<SearchOutlined style={{ color: 'var(--text-secondary)' }} />}
                                  style={{ flex: '1 1 160px', minWidth: 0 }}
                                  value={forwardRuleSearchKeyword}
                                  onChange={e => setForwardRuleSearchKeyword(e.target.value)}
                                  allowClear
                                />
                                <ReloadChoices loading={rulesLoading} onReload={fetchAllClassifications} />
                              </div>
                              <div className="forward-selections">
                                <p>{t('models.forward_priority')}</p>
                                {val.map((id, index) => {
                                  const rule = allForwardRules.find(item => item.id === id);
                                  const name = rule?.name ?? ('#' + id + ' · ' + t('common.disabled'));
                                  return (
                                    <button
                                      key={id} type="button" aria-label={t('common.remove') + ' · ' + name}
                                      data-missing={!rule}
                                      onClick={() => form.setFieldValue('forward_rule_ids', toggleForwardId(val, id))}
                                    >
                                      {index + 1}. {name} <CloseOutlined />
                                    </button>
                                  );
                                })}
                              </div>
                              {categories.length > 0 && (
                                <div style={{ marginBottom: 12, display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
                                  <span style={{ color: 'var(--text-secondary)', fontSize: 13, flexShrink: 0 }}>
                                    {t('models.category_label', '所属分类')}
                                  </span>
                                  <Radio.Group
                                    value={forwardRuleCategoryFilter}
                                    onChange={e => setForwardRuleCategoryFilter(e.target.value)}
                                    buttonStyle="solid"
                                    size="small"
                                  >
                                    <Radio.Button value="all">{t('common.all', '全部')}</Radio.Button>
                                    {categories.map(cat => (
                                       <Radio.Button key={String(cat)} value={String(cat)}>{localizeClassificationName({ name: String(cat) }, i18n.language, t)}</Radio.Button>
                                    ))}
                                  </Radio.Group>
                                </div>
                              )}
                              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                                {filteredForwardRules.length > 0 ? filteredForwardRules.map(r => {
                                  const isSelected = val.includes(r.id);
                                  return (
                                    <button type="button" className="model-choice-option" aria-pressed={isSelected}
                                      key={r.id}
                                      onClick={() => {
                                        form.setFieldValue('forward_rule_ids', toggleForwardId(val, r.id));
                                      }}
                                      style={{
                                        padding: '6px 12px',
                                        borderRadius: 6,
                                        cursor: 'pointer',
                                        border: isSelected ? '1.5px solid var(--ui-accent)' : '1px solid var(--ui-border)',
                                        background: isSelected ? 'var(--ui-tint)' : 'var(--ui-panel)',
                                        display: 'flex',
                                        justifyContent: 'space-between',
                                        alignItems: 'center',
                                        minHeight: 36,
                                        transition: 'border-color .16s, background-color .16s'
                                      }}
                                    >
                                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, overflow: 'hidden', flex: 1, marginRight: 12 }}>
                                        {r.eid && (
                                          <Tag color="blue" variant="filled" style={{ margin: 0, fontSize: 11, padding: '0 5px', lineHeight: '18px', flexShrink: 0 }}>
                                            EID: {r.eid}
                                          </Tag>
                                        )}
                                        {r.category && (
                                          <Tag color="purple" variant="filled" style={{ margin: 0, fontSize: 10, padding: '0 5px', lineHeight: '18px', flexShrink: 0 }}>
                                            {localizeClassificationName({ name: r.category }, i18n.language, t)}
                                          </Tag>
                                        )}
                                        <span style={{ fontWeight: isSelected ? 600 : 500, fontSize: 13.5, color: isSelected ? 'var(--ui-accent)' : 'inherit', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                          {r.name}
                                        </span>
                                      </div>
                                      <span className="rule-order">{isSelected ? val.indexOf(r.id) + 1 : null}</span>
                                    </button>
                                  );
                                }) : (
                                  <Empty description={t('models.no_matching_forward_rules')} style={{ margin: '40px 0' }}>
                                    {!rulesLoading && !allForwardRules.length && (
                                      <Button
                                        href={forwardRulesNewPath(adminPath)}
                                        target="_blank"
                                        rel="noopener"
                                        onClick={refreshRulesOnReturn}
                                      >
                                        {t('models.create_forward_rule')}
                                      </Button>
                                    )}
                                  </Empty>
                                )}
                              </div>
                            </div>
                          );
                        }


                        return (
                          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', height: '100%', color: 'var(--text-secondary)' }}>
                            <Space direction="vertical" align="center" size={16}>
                              <div style={{ fontSize: 48, opacity: 0.2 }}>👈</div>
                              <span>{t('models.click_left_item_hint', '请在左侧点击配置项，以在此处查看更多选项')}</span>
                            </Space>
                          </div>
                        );
                      }}
                    </Form.Item>
                  </EditorOptions>
                </Col>
              </Row>
            </Form>
          </div>
      </div>
      )}

      <Modal
        title={t('ui_models.edit_group_description')}
        open={Boolean(groupDescModal)}
        onCancel={() => {
          if (!groupDescSaving) setGroupDescModal(null);
        }}
        confirmLoading={groupDescSaving}
        okText={t('common.save')}
        cancelText={t('common.cancel')}
        onOk={async () => {
          if (!groupDescModal) return;
          setGroupDescSaving(true);
          const targetGroup = groupDescModal;
          const nextDesc = groupDescValue;
          const childrenKeys = new Set(targetGroup.children.map((c) => modelRowKey(c)));
          setModels((prev) =>
            prev.map((m) => (childrenKeys.has(modelRowKey(m)) ? { ...m, description: nextDesc } : m)),
          );
          try {
            await finishModelWrites(
              targetGroup.children.map((m) =>
                request.put(modelWritePath(m), {
                  description: nextDesc,
                }),
              ),
            );
            message.success(t('common.success'));
            setGroupDescModal(null);
          } catch (err) {
            console.error('Model group update failed', err);
            message.error(t('common.action_failed'));
            await fetchModels();
          } finally {
            setGroupDescSaving(false);
          }
        }}
        destroyOnHidden
        centered
        width={500}
      >
        {groupDescModal && (
          <div style={{ padding: '12px 0' }}>
            <div style={{ marginBottom: 8 }}>
              <Text type="secondary">
                {t('ui_models.group_applies', { name: groupDescModal.model_id, id: getModelGmid(groupDescModal.model_id), count: groupDescModal.count })}
              </Text>
            </div>
            <Input.TextArea
              rows={4}
              value={groupDescValue}
              onChange={(e) => setGroupDescValue(e.target.value)}
              placeholder={t('ui_models.group_placeholder')}
              maxLength={1000}
              showCount
            />
          </div>
        )}
      </Modal>

      <Modal
        title={t('ui_models.sync')}
        open={syncModalOpen}
        onCancel={() => { if (!syncingMarketplace) setSyncModalOpen(false); }}
        onOk={async () => {
          const url = syncSourceUrl.trim();
          if (!url) {
            message.warning(t('ui_models.sync_url_required'));
            return;
          }
          setSyncingMarketplace(true);
          try {
            const resp: any = await request.post('/models/sync-marketplace', {
              source_url: url,
              source_format: syncSourceFormat,
              exclude_self_developed: syncExcludeArts,
              sync_icons: syncIconsEnabled,
              sync_billing_rules: syncBillingEnabled,
              sync_forward_rules: syncForwardEnabled,
              overwrite_existing: syncOverwriteExisting,
              reset_existing_discounts: syncResetDiscounts,
            }, { timeout: 60000 });
            const d = resp?.data || {};
            message.success(
              <>
              {t('ui_models.sync_result', { total: d.deduplicated_models ?? 0, created: d.created_models ?? 0, updated: d.updated_models ?? 0, skipped: d.skipped_arts_models ?? 0 })}
                <br />
                {t('ui_models.sync_items', { brands: d.synced_providers ?? 0, icons: d.synced_icons ?? 0, rules: (d.created_billing_rules ?? 0) + (d.reused_billing_rules ?? 0) })}
              </>
            );
            setSyncModalOpen(false);
            await Promise.all([fetchAllClassifications(), fetchClassificationsStats(), fetchModels()]);
          } catch (e: any) {
            message.error(e?.response?.data?.message || e?.response?.data?.error || e?.message || t('common.action_failed'));
          } finally {
            setSyncingMarketplace(false);
          }
        }}
        confirmLoading={syncingMarketplace}
        okButtonProps={{ disabled: !syncSourceUrl.trim() }}
        okText={t('ui_models.sync_start')}
        cancelText={t('common.cancel')}
        destroyOnHidden
        centered
        width={520}
      >
        <Space direction="vertical" style={{ width: '100%', padding: '8px 0' }} size={12}>
          <Alert
            type="info"
            showIcon
            message={t('ui_models.sync_help')}
          />
          <div>
            <Text strong style={{ display: 'block', marginBottom: 6 }}>{t('ui_models.sync_url')}</Text>
            <Input
              value={syncSourceUrl}
              onChange={(e) => setSyncSourceUrl(e.target.value)}
              placeholder="https://example.com/models"
                aria-label={t('ui_models.sync_url')}
              disabled={syncingMarketplace}
            />
          </div>
          <div>
            <Text strong style={{ display: 'block', marginBottom: 6 }}>{t('ui_models.sync_type')}</Text>
            <Select
              value={syncSourceFormat}
              onChange={setSyncSourceFormat}
              disabled={syncingMarketplace}
              style={{ width: '100%' }}
              options={[
                { value: 'auto', label: t('ui_models.sync_auto') },
                { value: 'marketplace', label: 'LAIAI / TKEAPI (/api/v1/marketplace/public)' },
                { value: 'newapi', label: 'NewAPI / mux.la (/api/pricing)' },
              ]}
            />
          </div>
          <Checkbox checked={syncExcludeArts} onChange={(e) => setSyncExcludeArts(e.target.checked)} disabled={syncingMarketplace}>
            {t('ui_models.sync_exclude')}
          </Checkbox>
          <Checkbox checked={syncIconsEnabled} onChange={(e) => setSyncIconsEnabled(e.target.checked)} disabled={syncingMarketplace}>
            {t('ui_models.sync_icons')}
            {(syncSourceFormat === 'newapi' || syncSourceUrl.toLowerCase().includes('/pricing')) && (
              <Text type="secondary" style={{ fontSize: 12, marginLeft: 6 }}>{t('ui_models.sync_local_icons')}</Text>
            )}
          </Checkbox>
          <Checkbox checked={syncBillingEnabled} onChange={(e) => setSyncBillingEnabled(e.target.checked)} disabled={syncingMarketplace}>
            {t('ui_models.sync_billing')}
          </Checkbox>
          <Checkbox checked={syncForwardEnabled} onChange={(e) => setSyncForwardEnabled(e.target.checked)} disabled={syncingMarketplace}>
            {t('ui_models.sync_forward')}
          </Checkbox>
          <Checkbox checked={syncOverwriteExisting} onChange={(e) => setSyncOverwriteExisting(e.target.checked)} disabled={syncingMarketplace}>
            {t('ui_models.sync_existing')}
          </Checkbox>
          <Checkbox checked={syncResetDiscounts} onChange={(e) => setSyncResetDiscounts(e.target.checked)} disabled={syncingMarketplace}>
            {t('ui_models.sync_reset')}
          </Checkbox>
        </Space>
      </Modal>

      <Modal
        title={t('models.copy_model')}
        open={!!copyTarget}
        onCancel={() => { if (!copying) setCopyTarget(null); }}
        onOk={handleCopy}
        confirmLoading={copying}
        okText={t('common.confirm')}
        cancelText={t('common.cancel')}
        destroyOnHidden
        centered
        width={460}
      >
        <div style={{ padding: '8px 0' }}>
          <Text type="secondary">{t('models.copy_as_draft')}</Text>
          <Input
            style={{ marginTop: 12 }}
            value={copyName}
            aria-label={t('models.model_request_id_label')}
            status={copyError ? 'error' : undefined}
            onChange={e => { setCopyName(e.target.value); setCopyError(''); }}
            aria-invalid={!!copyError}
            aria-describedby={copyError ? 'copy-model-error' : undefined}
            placeholder={t('models.model_request_id_label')}
            onPressEnter={handleCopy}
          />
          {copyError && <div id="copy-model-error" role="alert"><Text type="danger">{copyError}</Text></div>}
        </div>
      </Modal>

      <ClassificationManager
        type="api_provider"
        visible={isApiProviderManagerVisible}
        onClose={() => setIsApiProviderManagerVisible(false)}
        onUpdate={() => handleClassificationUpdate('api_provider')}
      />

      <ClassificationManager
        type="provider"
        visible={isProviderManagerVisible}
        onClose={() => setIsProviderManagerVisible(false)}
        onUpdate={() => handleClassificationUpdate('provider')}
      />
      
      <ClassificationManager
        type="type"
        visible={isTypeManagerVisible}
        onClose={() => setIsTypeManagerVisible(false)}
        onUpdate={() => handleClassificationUpdate('type')}
      />
    </Card>
  );
};

export default Models;
