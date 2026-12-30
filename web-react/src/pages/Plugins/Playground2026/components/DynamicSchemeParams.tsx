import { useTranslation } from 'react-i18next';
import React, { useMemo } from 'react';
import { Input, InputNumber, Select, Slider, Switch } from 'antd';
import type { PlaygroundModel, SchemeParam } from '../../components/scheme/types';
import {
  clampEditedPixel,
  composeImageSpecialValues,
  imageSpecialHasControls,
  imageSpecialParamKeys,
  isCustomSizeEnabled,
  isSmartRatio,
  lookupPixelSize,
  parseImageSpecialState,
} from '../../components/scheme/imageSpecialParams';
import {
  durationStops,
  formatChoiceLabel,
  formatParamHint,
  formatParamLabel,
  isDurationParam,
  snapDuration,
} from '../../components/scheme/schemeParamUtils';
import { AspectRatioGrid } from './StudioPopovers';

interface DynamicSchemeParamsProps {
  model?: PlaygroundModel;
  effectiveParams: SchemeParam[];
  values: Record<string, any>;
  onChange: (patch: Record<string, any>) => void;
}

const RATIO_KEYS = new Set(['ratio', 'aspect_ratio']);

export const DynamicSchemeParams: React.FC<DynamicSchemeParamsProps> = ({
  model,
  effectiveParams,
  values,
  onChange,
}) => {
  const { t } = useTranslation('studio');
  const imgCfg = model?.image_special_params;
  const hasImgSpecial = imageSpecialHasControls(imgCfg);

  const imgState = useMemo(() => {
    if (!hasImgSpecial || !imgCfg) return null;
    return parseImageSpecialState(values, imgCfg);
  }, [hasImgSpecial, imgCfg, values]);

  const { primaryParams, groupedEntries } = useMemo(() => {
    const skip = new Set(hasImgSpecial ? imageSpecialParamKeys(imgCfg) : []);
    const primary: SchemeParam[] = [];
    const groups = new Map<string, SchemeParam[]>();

    for (const p of effectiveParams) {
      if (!p?.key || skip.has(p.key)) continue;
      const g = (p.group || '').trim();
      if (!g) {
        primary.push(p);
      } else {
        const list = groups.get(g) || [];
        list.push(p);
        groups.set(g, list);
      }
    }
    return {
      primaryParams: primary,
      groupedEntries: Array.from(groups.entries()),
    };
  }, [effectiveParams, hasImgSpecial, imgCfg]);

  const updateImgSpecial = (patch: Partial<NonNullable<typeof imgState>>) => {
    if (!imgCfg || !imgState) return;
    const next = { ...imgState, ...patch, sizeOmitted: false };
    if (!patch.customPixels && patch.ratio !== undefined) {
      next.customPixels = false;
      if (isSmartRatio(next.ratio)) {
        next.width = 0;
        next.height = 0;
      } else {
        const px = lookupPixelSize(next.resolution, next.ratio, imgCfg.image_size?.size_map);
        const m = px?.match(/^(\d+)x(\d+)$/);
        if (m) {
          next.width = Number(m[1]);
          next.height = Number(m[2]);
        }
      }
    }
    if (!patch.customPixels && patch.resolution !== undefined && !isSmartRatio(next.ratio)) {
      next.customPixels = false;
      const px = lookupPixelSize(next.resolution, next.ratio, imgCfg.image_size?.size_map);
      const m = px?.match(/^(\d+)x(\d+)$/);
      if (m) {
        next.width = Number(m[1]);
        next.height = Number(m[2]);
      }
    }
    onChange(composeImageSpecialValues(next, imgCfg));
  };

  const renderImgSpecialBlock = () => {
    if (!hasImgSpecial || !imgCfg || !imgState) return null;
    const ratioOpts = imgCfg.aspect_ratio?.options || [];
    const normalizedRatioOpts = ratioOpts.map((o) => (o === 'auto' ? 'smart' : o));
    const currentRatio = imgState.sizeOmitted
      ? ''
      : isSmartRatio(imgState.ratio)
        ? 'smart'
        : imgState.ratio;
    const resoOpts = imgCfg.resolution?.options || [];
    const showCustom = isCustomSizeEnabled(imgCfg);
    const smartActive = !imgState.customPixels && isSmartRatio(imgState.ratio);

    const handleCustomEdge = (dimension: 'width' | 'height', raw: number | null) => {
      if (raw == null || !Number.isFinite(raw) || raw <= 0) return;
      const fallbackEdge = dimension === 'width' ? 1024 : 1024;
      const currentW = imgState.width > 0 ? imgState.width : 1024;
      const currentH = imgState.height > 0 ? imgState.height : 1024;
      const paired = dimension === 'width' ? currentH : currentW;
      const clamped = clampEditedPixel({
        value: raw,
        paired,
        dimension,
        custom: imgCfg.image_size?.custom,
      });
      const nextW = dimension === 'width' ? clamped : currentW || fallbackEdge;
      const nextH = dimension === 'height' ? clamped : currentH || fallbackEdge;
      onChange(
        composeImageSpecialValues(
          { ...imgState, width: nextW, height: nextH, customPixels: true, sizeOmitted: false },
          imgCfg,
        ),
      );
    };

    return (
      <div className="pg26-dyn-section">
        {imgCfg.aspect_ratio?.enabled && normalizedRatioOpts.length > 0 && (
          <div>
            <div className="pg26-dyn-label-row">
              <span className="pg26-dyn-label">{t('params.param_ratio')}</span>
              {imgCfg.required === false && (
                <button
                  type="button"
                  aria-pressed={Boolean(imgState.sizeOmitted)}
                  className={`pg26-dyn-pill pg26-dyn-pill-sm ${imgState.sizeOmitted ? 'is-active' : ''}`}
                  onClick={() => {
                    const sizeKey = imgCfg.image_size?.key || 'size';
                    const ratioKey = imgCfg.aspect_ratio?.key || 'ratio';
                    const resoKey = imgCfg.resolution?.key || 'resolution';
                    onChange({ [sizeKey]: null, [ratioKey]: null, [resoKey]: null });
                  }}
                >
                  {t('params.param_unspecified')}
                </button>
              )}
            </div>
            <AspectRatioGrid
              options={normalizedRatioOpts}
              value={currentRatio}
              onChange={(val) =>
                updateImgSpecial({
                  ratio: val === 'smart' ? 'auto' : val,
                  customPixels: false,
                })
              }
            />
          </div>
        )}

        {imgCfg.resolution?.enabled && resoOpts.length > 0 && (
          <div>
            <div className="pg26-dyn-label-row">
              <span className="pg26-dyn-label">{t('params.param_resolution')}</span>
            </div>
            <div className="pg26-dyn-pill-group">
              {resoOpts.map((r) => {
                const active = !imgState.sizeOmitted && !imgState.customPixels && imgState.resolution === r;
                return (
                  <button
                    key={r}
                    type="button"
                    aria-pressed={Boolean(active)}
                    className={`pg26-dyn-pill ${active ? 'is-active' : ''}`}
                    onClick={() => updateImgSpecial({ resolution: r, customPixels: false })}
                  >
                    {r}
                  </button>
                );
              })}
            </div>
          </div>
        )}

        {showCustom && (
          <div>
            <div className="pg26-dyn-label-row">
              <span className="pg26-dyn-label">{t('params.param_size')}</span>
              {imgState.customPixels && (
                <span className="pg26-dyn-meta">{t('params.customPixels')}</span>
              )}
            </div>
            <div className="pg26-px-inputs">
              <InputNumber
                aria-label={t('params.width')}
                size="small"
                min={64}
                max={8192}
                step={imgCfg.image_size?.custom?.step || 16}
                prefix={<span className="pg26-px-prefix">W</span>}
                placeholder="--"
                value={smartActive || imgState.sizeOmitted ? null : imgState.width || null}
                onChange={(v) => handleCustomEdge('width', typeof v === 'number' ? v : null)}
                style={{ width: '100%' }}
              />
              <span className="pg26-px-sep">×</span>
              <InputNumber
                aria-label={t('params.height')}
                size="small"
                min={64}
                max={8192}
                step={imgCfg.image_size?.custom?.step || 16}
                prefix={<span className="pg26-px-prefix">H</span>}
                placeholder="--"
                value={smartActive || imgState.sizeOmitted ? null : imgState.height || null}
                onChange={(v) => handleCustomEdge('height', typeof v === 'number' ? v : null)}
                style={{ width: '100%' }}
              />
            </div>
          </div>
        )}
      </div>
    );
  };

  const renderParamControl = (param: SchemeParam) => {
    const key = param.key;
    const lowerKey = key.toLowerCase();
    const label = formatParamLabel(param);
    const rawHint = formatParamHint(param);
    const hint =
      model?.scheme_type !== 'image' &&
      lowerKey === 'resolution' &&
      !param.hint &&
      !param.description
        ? undefined
        : rawHint;
    const optional = param.required === false;
    const rawVal = values[key];
    const isOmitted = optional && rawVal === null;
    const currentVal = isOmitted ? null : rawVal !== undefined ? rawVal : param.default;

    // 1. Aspect Ratio grid
    if (RATIO_KEYS.has(lowerKey) && Array.isArray(param.options) && param.options.length > 0) {
      const opts = param.options.map((o) => String(o));
      const strVal = isOmitted ? '' : String(currentVal ?? opts[0]);
      const locked = opts.length === 1;
      return (
        <div key={key}>
          <div className="pg26-dyn-label-row">
            <span className="pg26-dyn-label">{label}</span>
            {optional && !locked && (
              <button
                type="button"
                aria-pressed={Boolean(isOmitted)}
                className={`pg26-dyn-pill pg26-dyn-pill-sm ${isOmitted ? 'is-active' : ''}`}
                onClick={() => onChange({ [key]: null })}
              >
                {t('params.param_unspecified')}
              </button>
            )}
          </div>
          {locked ? (
            <div className="pg26-dyn-pill-group">
              <button type="button" className="pg26-dyn-pill is-active" disabled style={{ cursor: 'default' }}>
                {opts[0] === 'adaptive' ? t('params.aspect_adaptive') : opts[0]}
              </button>
            </div>
          ) : (
            <AspectRatioGrid
              options={opts}
              value={strVal}
              onChange={(val) => onChange({ [key]: val })}
            />
          )}
          {hint && <div className="pg26-dyn-hint">{hint}</div>}
        </div>
      );
    }

    // 2. Duration slider + numeric input
    if (isDurationParam(param) && !param.options?.length && param.min != null && param.max != null) {
      const stops = durationStops(param);
      const min = stops[0] ?? param.min;
      const max = stops.at(-1) ?? param.max;
      const numVal = typeof currentVal === 'number' ? currentVal : Number(currentVal);
      const snapped = Number.isFinite(numVal)
        ? snapDuration(numVal, stops.length ? stops : [min, max])
        : (typeof param.default === 'number' ? param.default : min);
      const displayText = isOmitted
        ? t('params.param_unspecified')
        : snapped === -1
          ? t('params.smart_duration')
          : `${snapped}s`;

      return (
        <div key={key}>
          <div className="pg26-dyn-label-row">
            <span className="pg26-dyn-label">
              {label} · <strong className="pg26-dyn-val">{displayText}</strong>
            </span>
            {optional && (
              <button
                type="button"
                aria-pressed={Boolean(isOmitted)}
                className={`pg26-dyn-pill pg26-dyn-pill-sm ${isOmitted ? 'is-active' : ''}`}
                onClick={() => onChange({ [key]: isOmitted ? (param.default ?? min) : null })}
              >
                {t('params.param_unspecified')}
              </button>
            )}
          </div>
          <div className="pg26-dyn-slider-row">
            <div style={{ flex: 1, minWidth: 0 }}>
              <Slider
                ariaLabelForHandle={label}
                min={min}
                max={max}
                step={param.step || 1}
                disabled={isOmitted}
                value={snapped}
                tooltip={{ open: false }}
                onChange={(v) => onChange({ [key]: snapDuration(v, stops) })}
              />
            </div>
            <InputNumber
              aria-label={label}
              size="small"
              min={min}
              max={max}
              step={param.step || 1}
              disabled={isOmitted}
              value={snapped}
              suffix="s"
              style={{ width: 74 }}
              onChange={(v) => {
                if (typeof v === 'number' && Number.isFinite(v)) {
                  onChange({ [key]: snapDuration(v, stops) });
                }
              }}
            />
          </div>
          <div className="pg26-dyn-range-labels">
            <span>{min === -1 ? t('params.smart_duration') : `${min}s`}</span>
            <span>{max}s</span>
          </div>
          {hint && <div className="pg26-dyn-hint">{hint}</div>}
        </div>
      );
    }

    // 3. Switch
    if (param.type === 'switch') {
      const checked = Boolean(currentVal);
      return (
        <div key={key} className="pg26-dyn-switch-row">
          <div style={{ minWidth: 0, flex: 1 }}>
            <div className="pg26-dyn-row-label">{label}</div>
            {hint && <div className="pg26-dyn-hint" style={{ marginTop: 2 }}>{hint}</div>}
          </div>
          <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6, flexShrink: 0 }}>
            {optional && (
              <button
                type="button"
                aria-pressed={Boolean(isOmitted)}
                className={`pg26-dyn-pill pg26-dyn-pill-sm ${isOmitted ? 'is-active' : ''}`}
                onClick={() => onChange({ [key]: isOmitted ? Boolean(param.default) : null })}
              >
                {t('params.param_unspecified')}
              </button>
            )}
            <Switch
              aria-label={label}
              size="small"
              disabled={isOmitted}
              checked={checked}
              onChange={(v) => onChange({ [key]: v })}
            />
          </div>
        </div>
      );
    }

    // 4. Select dropdown
    if ((param.type === 'select' || (isDurationParam(param) && param.type !== 'radio')) && Array.isArray(param.options) && param.options.length > 0) {
      const selectOpts = [
        ...(optional ? [{ label: t('params.param_unspecified'), value: '__PG_NULL__' }] : []),
        ...param.options.map((opt) => ({
          label: formatChoiceLabel(param, opt),
          value: String(opt),
        })),
      ];
      const mappedValue = isOmitted
        ? '__PG_NULL__'
        : currentVal !== undefined && currentVal !== null
          ? String(currentVal)
          : undefined;
      return (
        <div key={key} className="pg26-dyn-inline-row">
          <div style={{ minWidth: 0, flex: 1 }}>
            <div className="pg26-dyn-row-label">{label}</div>
            {hint && <div className="pg26-dyn-hint" style={{ marginTop: 2 }}>{hint}</div>}
          </div>
          <Select
            aria-label={label}
            size="small"
            value={mappedValue}
            options={selectOpts}
            style={{ width: 144, maxWidth: '55%', flexShrink: 0 }}
            onChange={(val) => {
              if (val === '__PG_NULL__') {
                onChange({ [key]: null });
                return;
              }
              const original = param.options!.find((o) => String(o) === val);
              onChange({ [key]: original !== undefined ? original : val });
            }}
          />
        </div>
      );
    }

    // 5. Radio pill group (size grid for WxH arrays)
    if (param.type === 'radio' && Array.isArray(param.options) && param.options.length > 0) {
      const isSizeGrid = lowerKey === 'size' && param.options.length > 4;
      const inGroup = Boolean((param.group || '').trim());
      return (
        <div key={key} className={inGroup && !isSizeGrid ? 'pg26-dyn-inline-row' : undefined}>
          <div className={inGroup && !isSizeGrid ? undefined : 'pg26-dyn-label-row'} style={{ flexShrink: 0 }}>
            <span className={inGroup && !isSizeGrid ? 'pg26-dyn-row-label' : 'pg26-dyn-label'}>{label}</span>
          </div>
          <div className={isSizeGrid ? 'pg26-dyn-size-grid' : 'pg26-dyn-pill-group'}>
            {optional && (
              <button
                type="button"
                aria-pressed={Boolean(isOmitted)}
                className={`pg26-dyn-pill ${isOmitted ? 'is-active' : ''}`}
                onClick={() => onChange({ [key]: null })}
              >
                {t('params.param_unspecified')}
              </button>
            )}
            {param.options.map((opt) => {
              const active = !isOmitted && String(currentVal) === String(opt);
              return (
                <button
                  key={String(opt)}
                  type="button"
                  aria-pressed={Boolean(active)}
                  className={`pg26-dyn-pill ${active ? 'is-active' : ''}`}
                  onClick={() => onChange({ [key]: opt })}
                >
                  {formatChoiceLabel(param, opt)}
                </button>
              );
            })}
          </div>
          {hint && <div className="pg26-dyn-hint">{hint}</div>}
        </div>
      );
    }

    // 6. Slider / Number
    if (param.type === 'slider' || param.type === 'number') {
      const min = param.min ?? 0;
      const max = param.max ?? 100;
      const step = param.step ?? 1;
      const num = typeof currentVal === 'number' ? currentVal : Number(currentVal);
      const val = Number.isFinite(num) ? num : (typeof param.default === 'number' ? param.default : min);
      return (
        <div key={key}>
          <div className="pg26-dyn-label-row">
            <span className="pg26-dyn-label">{label}</span>
            <span className="pg26-dyn-val">
              {val}
              {param.unit ? param.unit : ''}
            </span>
          </div>
          <div className="pg26-dyn-slider-row">
            <div style={{ flex: 1, minWidth: 0 }}>
              <Slider
                ariaLabelForHandle={label}
                min={min}
                max={max}
                step={step}
                value={val}
                tooltip={{ open: false }}
                onChange={(v) => onChange({ [key]: v })}
              />
            </div>
            <InputNumber
              aria-label={label}
              size="small"
              min={min}
              max={max}
              step={step}
              value={val}
              style={{ width: 68 }}
              onChange={(v) => {
                if (typeof v === 'number' && Number.isFinite(v)) {
                  onChange({ [key]: Math.min(max, Math.max(min, v)) });
                }
              }}
            />
          </div>
          {hint && <div className="pg26-dyn-hint">{hint}</div>}
        </div>
      );
    }

    // 7. Text input fallback
    return (
      <div key={key}>
        <div className="pg26-dyn-label-row">
          <span className="pg26-dyn-label">{label}</span>
        </div>
        <Input
          aria-label={label}
          size="small"
          value={currentVal ?? ''}
          placeholder={param.placeholder}
          onChange={(e) => onChange({ [key]: e.target.value })}
        />
        {hint && <div className="pg26-dyn-hint">{hint}</div>}
      </div>
    );
  };

  if (!hasImgSpecial && primaryParams.length === 0 && groupedEntries.length === 0) {
    return (
      <div style={{ fontSize: 12.5, color: 'var(--pg-text-muted)', padding: '16px 0', textAlign: 'center' }}>
        {t('params.noSettings')}
      </div>
    );
  }

  return (
    <div className="pg26-dyn-root">
      {renderImgSpecialBlock()}
      {primaryParams.length > 0 && (
        <div className="pg26-dyn-section">{primaryParams.map(renderParamControl)}</div>
      )}
      {groupedEntries.map(([groupName, groupParams]) => (
        <div key={groupName} className="pg26-dyn-group">
          <div className="pg26-dyn-group-title">{groupName === '更多选项'
            ? t('params.group_more_options')
            : groupName === '高级设置' ? t('params.group_advanced') : groupName}</div>
          <div className="pg26-dyn-section">{groupParams.map(renderParamControl)}</div>
        </div>
      ))}
    </div>
  );
};
