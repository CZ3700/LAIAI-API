import { useState } from 'react';
import { Button, Input, InputNumber, Select, Switch } from 'antd';
import { useTranslation } from 'react-i18next';
import {
  canonicalRatio, cascadeEnabled, cascadeRatios, cascadeSettings, changeTier, resolutions,
  toggleCascade, updateConfig, type RuleConfig, type TierKey,
} from './cascadeConfig';

const options = (names: string[]) => names.map(value => ({ value, label: value }));
const commonRatios = ['16:9', '9:16', '1:1', '4:3', '3:4', '21:9'];
const scenes = ['aigc', 'common', 'ugc', 'short_series', 'old_film'];

type Props = { config: RuleConfig; onChange: (config: RuleConfig) => void };

export default function CascadeFields({ config, onChange }: Props) {
  const { t } = useTranslation();
  const label = (key: string) => t('ui_models.' + key);
  const [res, setRes] = useState('720p');
  const [ratio, setRatio] = useState('');
  const [custom, setCustom] = useState('');
  const [previous, setPrevious] = useState<RuleConfig | null>(null);
  const enabled = cascadeEnabled(config);
  const v2 = config.cascade_version === 2;
  const tier = ratio ? res + '@' + ratio : res;
  const settings = cascadeSettings(config, tier);
  const ratios = new Set([...commonRatios, ...cascadeRatios(config, res), ...(ratio ? [ratio] : [])]);
  const specific = (field: TierKey) => settings.explicit.has(field);
  const write = (field: TierKey, value: unknown) => onChange(changeTier(config, tier, field, value));
  const set = (field: string, value: unknown) => onChange(updateConfig(config, field, value));
  const limitKey = v2 ? 'res_concurrency' : 'res_limit';
  const showTier = !ratio || v2;
  const customRatio = canonicalRatio(custom);
  const selectRatio = (value: string) => {
    setRatio(value);
    setCustom('');
  };

  function switchSection(next: boolean) {
    if (next && previous) {
      onChange({ ...previous, ...config, is_cascade: true });
    } else {
      if (!next) {
        const rest = toggleCascade(config, false);
        setPrevious(Object.fromEntries(Object.entries(config).filter(([key]) => !(key in rest))));
      }
      onChange(toggleCascade(config, next));
    }
  }

  function resetTier() {
    let next = config;
    for (const field of settings.explicit) next = changeTier(next, tier, field, undefined);
    onChange(next);
  }

  return (
    <section className="rule-section" aria-label={label('cascade')}>
      <div className="rule-heading">
        <strong>{label('cascade')}{enabled && <small>MediaKit · {v2 ? 'V2' : 'V1'}</small>}</strong>
        <Switch aria-label={label('cascade')} checked={enabled} onChange={switchSection} />
      </div>
      {!enabled && previous && <p className="rule-caption">{label('remove_cascade')}</p>}
      {enabled && <>
        <p className="rule-caption">{label(v2 ? 'cascade_help' : 'legacy_help')}</p>
        <div className="rule-pair">
          <label>{label('scene')}
            <Select aria-label={label('scene')} value={String(config.res_scene || 'aigc')}
              options={scenes.map(value => ({ value, label: label('scene_' + value) }))}
              onChange={value => set('res_scene', value)} />
          </label>
          {v2 ? (
            <label>{label('timeout')}
              <InputNumber min={1} max={10080} precision={0} controls={false} placeholder="10"
                value={Number(config.s2_timeout_mins) || null} onChange={value => set('s2_timeout_mins', value)} />
            </label>
          ) : (
            <label>{label('fallback')}
              <Select allowClear aria-label={label('fallback')} placeholder={label('no_fallback')}
                value={String(config.res_limit_fallback || '') || undefined}
                options={options(resolutions)} onChange={value => set('res_limit_fallback', value)} />
            </label>
          )}
        </div>
        <div className="rule-tiers" role="group" aria-label={label('target_res')}>
          {resolutions.map(name => (
            <button key={name} type="button" aria-pressed={res === name}
              onClick={() => { setRes(name); selectRatio(''); }}>
              {name}
              <small>×{cascadeSettings(config, name).multiplier}</small>
            </button>
          ))}
        </div>
        <div className="rule-pair">
          <label>{label('ratio')}
            <Select aria-label={label('ratio')} value={ratio}
              options={[{ value: '', label: label('any_ratio') }, ...options([...ratios])]}
              onChange={selectRatio} />
          </label>
          <label>{label('custom_ratio')}
            <div className="rule-ratio-add">
              <Input placeholder="2:3" value={custom} onChange={e => setCustom(e.target.value)}
                onPressEnter={event => { event.preventDefault(); if (customRatio) selectRatio(customRatio); }} />
              <Button disabled={!customRatio} onClick={() => selectRatio(customRatio)}>{t('common.add')}</Button>
            </div>
          </label>
        </div>
        <div className="rule-heading rule-subhead">
          <code>{tier}</code>
          <Button type="text" disabled={settings.explicit.size === 0} onClick={resetTier}>{label('reset_tier')}</Button>
        </div>
        <div className="rule-pair">
          {showTier && <>
            <label>{label('multiplier')}
              <InputNumber controls={false} step={0.05}
                placeholder={String(settings.multiplier)} value={specific('res_mul') ? settings.multiplier : null}
                onChange={value => write('res_mul', value)} />
            </label>
            <label>{label('base_res')}
              <Select value={settings.base} aria-label={label('base_res')} options={options(resolutions)}
                onChange={value => write('res_base', value)} />
            </label>
          </>}
          {v2 && <label>{label('short_side')}
            <InputNumber controls={false} min={1} max={16384} precision={0} placeholder={String(settings.pixels)}
              value={specific('res_short_edge_px') ? settings.pixels : null}
              onChange={value => write('res_short_edge_px', value)} />
          </label>}
          <label>{label('concurrency')}
            <InputNumber controls={false} min={1} precision={0}
              placeholder={settings.concurrency ? String(settings.concurrency) : label('no_limit')}
              value={specific(limitKey) ? settings.concurrency : null} onChange={value => write(limitKey, value)} />
          </label>
          {showTier && <>
            <label>{label('enhance_mode')}
              <Select aria-label={label('enhance_mode')} value={settings.mode}
                disabled={!settings.enhance || settings.base === res}
                options={['standard', 'fast', 'pro', 'ai'].map(value => ({ value, label: label('tier_' + value) }))}
                onChange={value => write('res_enhance', value)} />
            </label>
            <div className="rule-heading">
              <span>{label('enhance')}</span>
              <Switch checked={settings.enhance} aria-label={label('enhance')}
                onChange={value => write('res_enhance_enabled', value)} />
            </div>
          </>}
        </div>
        {showTier && <p className="rule-caption">
          {label(settings.enhance && settings.base !== res ? 'tier_help' : 'tier_direct')}
        </p>}
      </>}
    </section>
  );
}
