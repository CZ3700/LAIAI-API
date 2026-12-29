import { useId, useState, type Dispatch, type ReactNode, type SetStateAction } from 'react';
import { Form, Input, InputNumber, Pagination, Select, Switch } from 'antd';
import { useTranslation } from 'react-i18next';
import { limitNames, setAlias, setTargetAlias, validLimit } from '../channelRuntime';

export type ChannelModelChoice = { key: string; model: string; name: string };
type RuleChoice = { value: number; label: string; disabled?: boolean };
type ModelValues<T> = Record<string, T>;
type Setter<T> = Dispatch<SetStateAction<ModelValues<T>>>;

export function LimitFields() {
  const { t } = useTranslation();
  return (
    <details className="channel-limits" data-limit-fields="">
      <summary>{t('ui_channels.limit_section')}</summary>
      <div className="channel-field-grid">
        <Form.Item name="priority" label={t('channels.priority')} initialValue={0}>
          <InputNumber precision={0} />
        </Form.Item>
        <Form.Item name="weight" label={t('channels.weight')} initialValue={1}>
          <InputNumber min={1} precision={0} />
        </Form.Item>
      </div>
      <p className="channel-help">{t('ui_channels.limit_description')}</p>
      <div className="channel-field-grid">
        {limitNames.map(key => {
          const count = key === 'max_concurrent';
          return (
            <Form.Item key={key} name={['limits', key]} label={t('ui_channels.' + key)}
              validateTrigger="onBlur" rules={[{
                async validator(_, value) {
                  if (!validLimit(key, value)) {
                    throw new Error(t(count ? 'ui_channels.limit_invalid_count' : 'ui_channels.limit_invalid_duration'));
                  }
                },
              }]}>
              <Input inputMode={count ? 'numeric' : 'text'} placeholder={t('ui_channels.limit_inherit')}
                autoComplete="off" spellCheck={false} allowClear />
            </Form.Item>
          );
        })}
      </div>
    </details>
  );
}

// Large catalogs only mount controls for the visible page. Drafts belong to the
// editor, so filtering, paging and closing the mobile sheet are non-destructive.
function ModelFields({ choices, render }: {
  choices: ChannelModelChoice[];
  render: (choice: ChannelModelChoice) => ReactNode;
}) {
  const { t } = useTranslation();
  const [search, setSearch] = useState('');
  const [page, setPage] = useState(1);
  const size = 8;
  const term = search.trim().toLowerCase();
  const filtered = term ? choices.filter(({ key, model, name }) =>
    [key, model, name].some(value => value.toLowerCase().includes(term))) : choices;
  const current = Math.min(page, Math.max(1, Math.ceil(filtered.length / size)));
  if (!choices.length) return <p className="channel-help">{t('ui_channels.select_model_first')}</p>;
  return (
    <>
      {(choices.length > size || search) && (
        <Input allowClear type="search" value={search} aria-label={t('models.search_name_or_id')}
          placeholder={t('models.search_name_or_id')} onChange={event => {
            setPage(1);
            setSearch(event.target.value);
          }} />
      )}
      {!filtered.length && <p className="channel-help">{t('models.no_match_in_picker')}</p>}
      {filtered.slice((current - 1) * size, current * size).map(choice => (
        <section key={choice.key} className="channel-model-choice">
          <strong>{choice.name}</strong>
          {choice.name !== choice.model && <code>{choice.model}</code>}
          {render(choice)}
        </section>
      ))}
      <Pagination simple={{ readOnly: true }} hideOnSinglePage showSizeChanger={false}
        total={filtered.length} current={current} pageSize={size} onChange={setPage} />
    </>
  );
}

interface RuleEditorProps {
  choices: ChannelModelChoice[];
  forward: RuleChoice[];
  billing: RuleChoice[];
  modelForward: ModelValues<number>;
  modelBilling: ModelValues<number>;
  setModelForward: Setter<number>;
  setModelBilling: Setter<number>;
}

function bindRule(set: Setter<number>, model: string, value?: number) {
  set(previous => {
    const next = { ...previous };
    if (value) next[model] = value;
    else delete next[model];
    return next;
  });
}

export function RuleEditor({ choices, forward, billing, modelForward, modelBilling, setModelForward, setModelBilling }: RuleEditorProps) {
  const { t } = useTranslation();
  const form = Form.useFormInstance();
  const defaultRule = Form.useWatch('default_forward_rule_id', form);
  const heading = useId();
  return (
    <section className="channel-options channel-editor-panel" aria-labelledby={heading}>
      <h3 id={heading}>{t('channels.policy_overrides')}</h3>
      <p className="channel-help">{t('ui_channels.rule_for_channel')}</p>
      <div className="channel-field">
        <span>{t('ui_channels.default_rule')}</span>
        <Select showSearch optionFilterProp="label" aria-label={t('ui_channels.default_rule')}
          value={Number(defaultRule || 0)} onChange={value => form.setFieldValue('default_forward_rule_id', value)}
          options={[{ value: 0, label: t('ui_channels.model_forwarding') }, ...forward]} />
      </div>
      <ModelFields choices={choices} render={({ model }) => (
        <div className="channel-field-grid">
          <div className="channel-field">
            <span>{t('ui_channels.protocol_override')}</span>
            <Select showSearch allowClear optionFilterProp="label" aria-label={t('ui_channels.protocol_override') + ' · ' + model}
              placeholder={t('ui_channels.inherit_rule')} value={modelForward[model] || undefined}
              onChange={value => bindRule(setModelForward, model, value)} options={forward} />
          </div>
          <div className="channel-field">
            <span>{t('ui_channels.billing_override')}</span>
            <Select showSearch allowClear optionFilterProp="label" aria-label={t('ui_channels.billing_override') + ' · ' + model}
              placeholder={t('ui_channels.inherit_billing')} value={modelBilling[model] || undefined}
              onChange={value => bindRule(setModelBilling, model, value)} options={billing} />
          </div>
        </div>
      )} />
    </section>
  );
}

type Aliases = ModelValues<string>;
interface AliasEditorProps {
  choices: ChannelModelChoice[];
  targets: { id: number; name: string }[] | null;
  enabled: boolean;
  onEnable: (checked: boolean) => void;
  aliases: Aliases;
  targetAliases: ModelValues<Aliases>;
  setAliases: Setter<string>;
  setTargetAliases: Setter<Aliases>;
}

export function AliasEditor({ choices, targets, enabled, onEnable, aliases, targetAliases, setAliases, setTargetAliases }: AliasEditorProps) {
  const { t } = useTranslation();
  const heading = useId();
  // Keep an existing rule's input mounted while its value is cleared or replaced.
  const [savedKeys] = useState(() => {
    const selected = new Set(choices.flatMap(item => [item.key, item.model]));
    return Object.keys(targets ? targetAliases : aliases).filter(key => !selected.has(key));
  });
  const selected = new Set(choices.flatMap(item => [item.key, item.model]));
  const extraRules = savedKeys.filter(key => !selected.has(key)).map(key => ({
    key, model: key, name: t('ui_channels.other_mapping'),
  }));
  return (
    <section className="channel-options channel-editor-panel" aria-labelledby={heading}>
      <div className="channel-model-toggle">
        <h3 id={heading}>{t('ui_channels.alias_mapping')}</h3>
        <Switch aria-label={t('channels.mapping_title')} checked={enabled} onChange={onEnable} />
      </div>
      <p className="channel-help">
        {!enabled ? t('ui_channels.mapping_disabled') : extraRules.length ? t('ui_channels.rules_hint')
          : targets ? t('ui_channels.ha_mapping_hint') : t('ui_channels.mapping_hint')}
      </p>
      {enabled && (targets?.length === 0
        ? <p className="channel-help">{t('ui_channels.select_ha_first')}</p>
        : <ModelFields choices={[...choices, ...extraRules]} render={({ key, model }) => targets ? (
          <div className="channel-field-grid">
            {targets.map(({ id, name }) => (
              <label className="channel-field" key={id}>
                <span>{name}</span>
                <Input allowClear autoComplete="off" spellCheck={false} aria-label={model + ' · ' + name}
                  value={targetAliases[key]?.[id] ?? ''} placeholder={model}
                  onChange={event => {
                    const value = event.target.value;
                    setTargetAliases(previous => setTargetAlias(previous, key, String(id), value));
                  }} />
              </label>
            ))}
          </div>
        ) : (
          <Input allowClear autoComplete="off" spellCheck={false}
            aria-label={t('ui_channels.alias_mapping') + ' · ' + model}
            value={aliases[key] ?? ''} placeholder={model}
            onChange={event => {
              const value = event.target.value;
              setAliases(previous => setAlias(previous, key, value));
            }} />
        )} />)}
    </section>
  );
}
