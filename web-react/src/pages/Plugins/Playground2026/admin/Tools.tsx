import { useState } from 'react';
import { Button, Input, InputNumber, Select, Switch, Table, Tooltip } from 'antd';
import { ChevronDown, ChevronUp, Plus, Search, SlidersHorizontal, Trash2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import {
  moveUserNavModule, patchUserNavModule, USER_NAV_TITLE_MAX, userNavModuleDef,
} from '../../components/scheme/userNavModules';
import { applyModelChange, currentOverride, endpoints, promptSelection, type ModelRow, type Override } from './settings';
import type { Panel } from './StudioSettings';
import { useSchemeTitle } from './useSchemeTitle';
import { ModelSettings } from './ModelSettings';

export function ModelBindings({ config, update }: Panel) {
  const { t } = useTranslation('studio');
  const [search, setSearch] = useState('');
  const [kind, setKind] = useState<string>();
  const [editing, setEditing] = useState<ModelRow>();
  const kinds = new Map(config.schemes.map(s => [s.id, s.type]));
  const title = useSchemeTitle();
  const choices = config.schemes.map(s => ({ value: s.id, label: title(s) + ' · ' + s.id }));
  const query = search.trim().toLowerCase();
  const rows = config.models.filter(row =>
    (!kind || kinds.get(row.scheme_id) === kind) &&
    [row.mid, row.display_name, row.model, row.provider_name].some(text => text?.toLowerCase().includes(query)));
  const patch = (row: ModelRow, change: Override) => update(applyModelChange(config, row, change));
  return (
    <>
      <div className="studio-settings-bar">
        <Input prefix={<Search size={15} />} allowClear placeholder={t('admin.search')} aria-label={t('admin.search')}
          value={search} onChange={event => setSearch(event.target.value)} />
        <Select allowClear aria-label={t('admin.type')} placeholder={t('admin.all')} value={kind}
          onChange={setKind} options={Object.keys(endpoints).map(key => ({ value: key, label: t('shell.' + key) }))} />
      </div>
      <Table<ModelRow> className="studio-admin-table" rowKey="mid" size="small" dataSource={rows}
        pagination={{ pageSize: 15, showSizeChanger: false, hideOnSinglePage: true }}
        columns={[
          {
            title: t('admin.models'),
            render: (_, row) => (
              <div>
                <div className="studio-model-label">
                  <strong>{row.display_name}</strong>
                  <Button type="text" icon={<SlidersHorizontal size={15} />} onClick={() => setEditing(row)}
                    title={t('admin.modelSettings')} aria-label={t('admin.modelSettings') + ' · ' + row.model} />
                </div>
                <code>{row.model}{row.model !== row.mid ? ' · ' + row.mid : ''}</code>
                <small>{row.provider_name}</small>
              </div>
            ),
          },
          {
            title: t('admin.scheme'), width: '28%',
            render: (_, row) => (
              <Select className="studio-full" aria-label={t('admin.scheme') + ' · ' + row.model}
                value={row.scheme_id} options={choices} status={kinds.has(row.scheme_id) ? undefined : 'warning'}
                showSearch={{ optionFilterProp: 'label' }} onChange={scheme_id => patch(row, { scheme_id })} />
            ),
          },
          {
            title: t('admin.weight'), width: 104,
            render: (_, row) => (
              <label className="studio-mini">
                <span>{t('admin.weight')}</span>
                <InputNumber aria-label={t('admin.weight') + ' · ' + row.model} precision={0}
                  value={row.sort_order} onChange={value => patch(row, { sort_order: value ?? 0 })} />
              </label>
            ),
          },
          ...(['enabled', 'is_default', 'prompt_optimize_enabled'] as const).map((key, index) => {
            const label = t(['admin.visible', 'admin.default', 'admin.prompt'][index]);
            return {
              title: label,
              width: index === 2 ? 115 : 86,
              render: (_: unknown, row: ModelRow) => {
                if (index === 2 && !['image', 'video'].includes(kinds.get(row.scheme_id) ?? '')) return null;
                const checked = key === 'prompt_optimize_enabled'
                  ? currentOverride(config, row)[key] ?? true : row[key];
                return (
                  <label className="studio-mini">
                    <span>{label}</span>
                    <Switch aria-label={label + ' · ' + row.model} checked={checked}
                      disabled={index === 2 && !config.prompt_optimize.enabled}
                      onChange={value => patch(row, { [key]: value })} />
                  </label>
                );
              },
            };
          }),
        ]} />
      {editing && <ModelSettings config={config} row={editing} close={() => setEditing(undefined)}
        apply={change => { patch(editing, change); setEditing(undefined); }} />}
    </>
  );
}

export function NavigationSettings({ config, update }: Panel) {
  const { t } = useTranslation('studio');
  const modules = config.user_nav_modules;
  const move = (index: number, direction: 'up' | 'down') =>
    update({ user_nav_modules: moveUserNavModule(modules, index, direction) });
  return (
    <div className="studio-nav-list">
      <div className="studio-nav-row studio-nav-head">
        <span>{t('admin.navigation')}</span>
        <span>{t('admin.customName')}</span>
        <span>{t('admin.visible')}</span>
        <span>{t('admin.order')}</span>
      </div>
      {modules.map((item, index) => {
        const original = userNavModuleDef(item.id);
        const label = t(original.i18nKey, original.defaultTitle);
        const change = (patch: Partial<typeof item>) =>
          update({ user_nav_modules: patchUserNavModule(modules, item.id, patch) });
        return (
          <div key={item.id} className="studio-nav-row">
            <strong>{label}</strong>
            <Input allowClear aria-label={t('admin.customName') + ' · ' + label}
              maxLength={USER_NAV_TITLE_MAX} value={item.title === original.defaultTitle ? '' : item.title}
              placeholder={label} onChange={event => change({ title: event.target.value })} />
            <Switch checked={item.enabled} aria-label={t('admin.visible') + ' · ' + label}
              onChange={enabled => change({ enabled })} />
            <div>
              {item.id !== 'home' && <>
                <Tooltip title={t('admin.earlier')}>
                  <Button type="text" aria-label={t('admin.earlier') + ' · ' + label} icon={<ChevronUp size={17} />}
                    disabled={index <= 1} onClick={() => move(index, 'up')} />
                </Tooltip>
                <Tooltip title={t('admin.later')}>
                  <Button type="text" aria-label={t('admin.later') + ' · ' + label} icon={<ChevronDown size={17} />}
                    disabled={index + 1 === modules.length} onClick={() => move(index, 'down')} />
                </Tooltip>
              </>}
            </div>
          </div>
        );
      })}
    </div>
  );
}

export function PromptSettings({ config, update }: Panel) {
  const { t } = useTranslation('studio');
  const prompt = config.prompt_optimize;
  const patch = (values: Partial<typeof prompt>) => update({ prompt_optimize: { ...prompt, ...values } });
  const { options, current, missing } = promptSelection(config);
  return (
    <div className="studio-settings-grid">
      <label className="studio-toggle-row">
        <strong>{t('admin.enablePrompt')}</strong>
        <Switch aria-label={t('admin.enablePrompt')} checked={prompt.enabled} onChange={enabled => patch({ enabled })} />
      </label>
      <label>
        {t('admin.textModel')}
        <Select className="studio-full" allowClear showSearch={{ optionFilterProp: 'label' }}
          placeholder={t('admin.automatic')} aria-label={t('admin.textModel')}
          value={current || undefined} options={options} status={missing ? 'warning' : undefined}
          onChange={value => patch({ model_id: value || '' })} />
        {missing && <small role="alert">{t('admin.missingModel')}</small>}
      </label>
      <label>
        {t('admin.system')}
        <Input.TextArea autoSize={{ minRows: 6, maxRows: 16 }} value={prompt.system_prompt}
          onChange={event => patch({ system_prompt: event.target.value })} />
      </label>
    </div>
  );
}

export function ErrorRules({ config, update }: Panel) {
  const { t } = useTranslation('studio');
  const rules = config.error_mappings;
  return (
    <>
      <div className="studio-settings-bar">
        <Button icon={<Plus size={16} />} onClick={() => update({ error_mappings: [{ pattern: '', message: '' }, ...rules] })}>
          {t('admin.addRule')}
        </Button>
      </div>
      {rules.map((rule, index) => (
        <div className="studio-error-rule" key={index}>
          {(['pattern', 'code', 'message'] as const).map(key => (
            <Input key={key} value={rule[key] ?? ''} placeholder={t('admin.' + key)}
              aria-label={t('admin.' + key) + ' ' + (index + 1)}
              onChange={event => update({ error_mappings: rules.map((other, i) =>
                i === index ? { ...other, [key]: event.target.value } : other) })} />
          ))}
          <Button type="text" danger icon={<Trash2 size={15} />} aria-label={t('shell.delete') + ' ' + (index + 1)}
            onClick={() => update({ error_mappings: rules.filter((_, i) => i !== index) })} />
        </div>
      ))}
    </>
  );
}
