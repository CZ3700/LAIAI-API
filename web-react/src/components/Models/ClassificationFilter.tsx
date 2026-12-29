import React, { useId, useState } from 'react';
import { Button, Select, Tooltip } from 'antd';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ListFilter, Settings2 } from 'lucide-react';
import type { ClassificationCount } from '../../types';
import SmartSvgIcon from '../SmartSvgIcon';
import { localizeClassificationName } from '../../utils/language';
import './classificationFilter.css';

interface ClassificationFilterProps {
  providers: ClassificationCount[];
  apiProviders?: ClassificationCount[];
  types: ClassificationCount[];
  selectedProvider: number | null;
  selectedApiProvider?: number | null;
  selectedType: number | null;
  onProviderChange: (id: number | null) => void;
  onApiProviderChange?: (id: number | null) => void;
  onTypeChange: (id: number | null) => void;
  onManageProviders?: () => void;
  onManageApiProviders?: () => void;
  onManageTypes?: () => void;
  compact?: boolean;
  hideEmpty?: boolean;
}

const ClassificationFilter: React.FC<ClassificationFilterProps> = ({
  providers,
  apiProviders,
  types,
  selectedProvider,
  selectedApiProvider,
  selectedType,
  onProviderChange,
  onApiProviderChange,
  onTypeChange,
  onManageProviders,
  onManageApiProviders,
  onManageTypes,
  compact = false,
  hideEmpty = false,
}) => {
  const { t, i18n } = useTranslation();
  const panelId = useId();
  const [expanded, setExpanded] = useState(false);
  const active: string[] = [];

  const filter = (
    label: string,
    items: ClassificationCount[],
    selected: number | null,
    onSelect: (id: number | null) => void,
    onManage?: () => void,
  ) => {
    if (hideEmpty && !items.length) return null;
    const options = items.map(item => {
      const name = localizeClassificationName(item, i18n.language, t);
      if (item.id === selected && selected !== null) active.push(name);
      return {
        value: item.id ?? 0,
        label: name,
        search: [name, item.name, item.name_en].filter(Boolean).join(' ').toLocaleLowerCase(),
        count: item.count,
        logo: item.logo,
      };
    });
    const all = {
      value: -1,
      label: t('common.all'),
      search: t('common.all').toLocaleLowerCase(),
      count: items.reduce((sum, item) => sum + item.count, 0),
      logo: undefined,
    };
    // Preserve configured order within each group. Zero-count options are
    // still selectable, including the unclassified category (id 0).
    options.sort((a, b) => Number(a.count === 0) - Number(b.count === 0));
    return (
      <div className="classification-field">
        <span className="classification-name">{label}</span>
        <Select
          aria-label={label}
          value={selected ?? -1}
          allowClear={selected != null}
          options={[all, ...options]}
          showSearch={{ filterOption: (q, option) => !!option?.search.includes(q.trim().toLocaleLowerCase()) }}
          onChange={id => onSelect(id == null || id === -1 ? null : id)}
          optionRender={({ data }) => (
            <span className="classification-choice">
              {data.logo && <SmartSvgIcon src={`/assets/icons/lobe/${data.logo}.svg`} alt="" style={{ width: 16, height: 16 }} />}
              <span>{data.label}</span>
              <small>{data.count}</small>
            </span>
          )}
        />
        {onManage && (
          <Tooltip title={t('common.manage')}>
            <Button type="text" aria-label={t('common.manage') + ' · ' + label} icon={<Settings2 size={16} />} onClick={onManage} />
          </Tooltip>
        )}
      </div>
    );
  };

  const fields = (
    <>
      {filter(t('models.provider'), providers, selectedProvider, onProviderChange, onManageProviders)}
      {apiProviders && onApiProviderChange && filter(t('models.api_provider'), apiProviders, selectedApiProvider ?? null, onApiProviderChange, onManageApiProviders)}
      {filter(t('models.type'), types, selectedType, onTypeChange, onManageTypes)}
    </>
  );

  return (
    <div className="classification-filter" data-compact={compact}>
      <button type="button" className="classification-trigger" aria-expanded={expanded} aria-controls={panelId} onClick={() => setExpanded(!expanded)}>
        <ListFilter size={16} />
        {t('common.filters')}
        <span>{active.join(' · ') || t('common.all')}</span>
        <ChevronDown size={15} />
      </button>
      <div id={panelId} className="classification-fields" data-expanded={expanded}>{fields}</div>
    </div>
  );
};

export default ClassificationFilter;
