import { useState } from 'react';
import { Button, Popover, Spin } from 'antd';
import { ReloadOutlined, SettingOutlined, SlidersOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { usePlayground2026 } from '../context/Playground2026Context';
import { DynamicSchemeParams } from '../components/DynamicSchemeParams';
import { formatHomeParamSummary } from '../components/homeModeConfig';
import { ModelPickerCompactPanel, ProviderMark } from '../components/StudioPopovers';
import { pgApi } from '../services/pg2026Api';
import { mediaError, wasCanceled } from '../services/mediaResults';
import type { useStudioModel } from './useStudioModel';
import './media.css';

type Selection = ReturnType<typeof useStudioModel>;

export function ModelField({ selection, disabled }: { selection: Selection; disabled?: boolean }) {
  const { t } = useTranslation('studio');
  const [open, setOpen] = useState(false);
  const { favoriteModelMids, toggleFavoriteModel, loadingConfig } = usePlayground2026();
  const { model, models, select, missing } = selection;
  if (!model) return loadingConfig ? <Spin /> : <p className="pgm-hint" role="status">{t('media.noModel')}</p>;
  return <div className="pgm-stack">
    <Popover open={open && !disabled} onOpenChange={setOpen} trigger="click" placement="bottomLeft" arrow={false}
      classNames={{ root: 'pg26-pop-reset' }}
      content={<ModelPickerCompactPanel models={models} activeModel={model} favoriteMids={favoriteModelMids}
        title={t('media.selectModel')} onSelectModel={mid => { select(mid); setOpen(false); }}
        onToggleFavorite={toggleFavoriteModel} onClose={() => setOpen(false)} />}>
      <button type="button" className="pgm-model" aria-label={t('media.selectModel') + ' · ' + model.name}
        disabled={disabled} aria-expanded={open}>
        <ProviderMark name={model.provider_name} modelId={model.model_id} size={20} />
        <span>{model.name}</span><SlidersOutlined />
      </button>
    </Popover>
    {missing && <p className="pgm-warning" role="alert">{t('media.modelUnavailable')}</p>}
  </div>;
}

export function ParameterField({ selection, disabled }: { selection: Selection; disabled?: boolean }) {
  const { t } = useTranslation('studio');
  const { model, values, mode, ready, failed, save, reset, retry, patch } = selection;
  if (!model) return null;
  const params = model.params || [];
  if (!params.length && !model.image_special_params?.enabled) return null;
  return <details className="pgm-parameters" open={failed || undefined}>
    <summary>
      <SettingOutlined /> {t('media.settings')}
      <span>{ready && formatHomeParamSummary(mode, model, values).text}</span>
    </summary>
    {failed && <div role="alert" className="pgm-warning">{t('media.presetLoadFailed')} <Button type="link" size="small" onClick={retry}>{t('media.retry')}</Button></div>}
    {!ready ? <Spin /> : <fieldset className="pgm-fields" disabled={disabled}>
      <DynamicSchemeParams model={model} effectiveParams={params} values={values} onChange={patch} />
      <div className="pgm-row">
        <Button size="small" type="text" icon={<ReloadOutlined />} onClick={reset}>{t('media.reset')}</Button>
        <Button size="small" onClick={save}>{t('media.savePreset')}</Button>
      </div>
    </fieldset>}
  </details>;
}

export function PromptField({ selection, value, onChange, modality, disabled }: {
  selection: Selection; value: string; onChange: (value: string) => void; modality: 'image' | 'video'; disabled: boolean;
}) {
  const { t } = useTranslation('studio');
  const { getSessionSignal, promptOptimizeEnabled, errorMappings } = usePlayground2026();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const canOptimize = promptOptimizeEnabled && selection.model &&
    selection.model.prompt_optimize_enabled !== false;
  const optimize = async () => {
    setBusy(true);
    setError('');
    try {
      const result = await pgApi.optimizePrompt({ prompt: value.trim(), modality }, getSessionSignal());
      if (!result.optimized_prompt?.trim()) throw new Error();
      onChange(result.optimized_prompt);
    } catch (e) {
      if (!wasCanceled(e)) setError(mediaError(e, t('media.optimizeFailed'), errorMappings));
    } finally {
      setBusy(false);
    }
  };
  return <div className="pgm-stack">
    <div className="pgm-row">
      <label htmlFor="pgm-prompt">{t('media.prompt')}</label>
      {canOptimize && <Button type="link" size="small" loading={busy} disabled={disabled || !value.trim()} onClick={optimize}>
        {t('media.optimize')}
      </Button>}
    </div>
    <textarea id="pgm-prompt" rows={5} className="pgm-input" value={value} disabled={busy || disabled}
      onChange={event => { setError(''); onChange(event.target.value); }}
      placeholder={modality === 'image' ? t('media.imagePrompt') : t('media.videoPrompt')} />
    {error && <p className="pgm-warning" role="alert">{error}</p>}
  </div>;
}
