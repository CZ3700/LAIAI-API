import type { SchemeParam } from './types';
import { isDurationParam, isSingleCountParam, durationStops, formatChoiceLabel, formatParamLabel, snapDuration } from './schemeParamUtils';
import { pickSchemeOption } from './generationParams';

export const SCHEME_QUICK_BAR_MAX = 3;

export const SCHEME_QUICK_BAR_HELP =
  `勾选后，该参数会出现在独立图片/视频/音频生成页提示词下方的快捷栏。同一方案（含该模型微调）最多开启 ${SCHEME_QUICK_BAR_MAX} 个；左右顺序与参数列表一致。仅「单选 / 下拉」且已填写选项的参数（及视频时长滑块/下拉）可开启。`;

/** 快捷栏只适合做成选项条的单选 / 下拉（视频时长支持下拉与滑块），且排除生成数量固定为 1 的参数 */
export function isQuickBarEligible(param: SchemeParam): boolean {
  if (isSingleCountParam(param)) return false;
  if (isDurationParam(param) && (param.type === 'select' || param.type === 'slider')) {
    return durationStops(param).length > 0;
  }
  return (
    (param.type === 'radio' || param.type === 'select') &&
    Array.isArray(param.options) &&
    param.options.length > 0
  );
}

export function formatParamOptionLabel(param: SchemeParam, value: string | number | null | undefined): string {
  if (value == null || value === '') return formatParamLabel(param);
  return formatChoiceLabel(param, value);
}

/** 底栏属性摘要：后台勾了快捷栏的参数（视频含时长）；一个都没勾则用第一个可展示参数 */
export function getShortcutSummaryParams(
  displayParams: SchemeParam[],
  opts?: { skipFirstFallback?: boolean },
): SchemeParam[] {
  const hasDuration = displayParams.some((p) => isDurationParam(p) && !isSingleCountParam(p));
  const quick = displayParams
    .filter((p) => (!!p.quick || isDurationParam(p)) && !isSingleCountParam(p))
    .slice()
    .sort((a, b) => {
      if (!hasDuration) return 0;
      const aDur = isDurationParam(a) ? 0 : 1;
      const bDur = isDurationParam(b) ? 0 : 1;
      return aDur - bDur;
    })
    .slice(0, SCHEME_QUICK_BAR_MAX);
  if (quick.length > 0) return quick;
  if (opts?.skipFirstFallback) return [];
  const first = displayParams.find((p) => !isSingleCountParam(p));
  return first ? [first] : [];
}

export function formatShortcutSummary(
  params: SchemeParam[],
  values: Record<string, any>,
): string {
  return params
    .map((p) => {
      if (values[p.key] === null && p.required === false) return '';
      const raw = values[p.key] ?? p.default;
      const isUnselectedSize = (p.key || '').toLowerCase() === 'size' && (raw === '' || raw == null);
      if (isUnselectedSize) return '';
      if (isDurationParam(p)) {
        const stops = durationStops(p);
        if (stops.length) {
          const num = typeof raw === 'number' ? raw : Number(raw);
          const defNum = typeof p.default === 'number' ? p.default : Number(p.default);
          const target = Number.isFinite(num) ? num : (Number.isFinite(defNum) ? defNum : stops[0]);
          return formatParamOptionLabel(p, snapDuration(target, stops));
        }
      }
      const v = p.options?.length ? pickSchemeOption(p.options, raw, p.default) : raw;
      return formatParamOptionLabel(p, v);
    })
    .filter((s) => !!s)
    .join(' | ');
}

type QuickBarOverrideBundle = {
  modify?: Record<string, { quick?: boolean } & Record<string, unknown>>;
  remove?: string[];
  add?: Array<{ quick?: boolean } & Record<string, unknown>>;
};

/** 方案参数 + 模型微调合并后，已勾选快捷栏的数量 */
export function countQuickBarEnabled(
  schemeParams: Array<{ key?: string; quick?: boolean }>,
  overrides?: QuickBarOverrideBundle | null,
  skip?: { key?: string; addIndex?: number },
): number {
  const removes = new Set(overrides?.remove || []);
  const modifies = overrides?.modify || {};
  let n = 0;
  for (const p of schemeParams) {
    const key = p.key || '';
    if (!key || removes.has(key)) continue;
    if (skip?.key && key === skip.key) continue;
    const merged = { ...p, ...(modifies[key] || {}) };
    if (merged.quick) n++;
  }
  (overrides?.add || []).forEach((ap, i) => {
    if (skip?.addIndex === i) return;
    if (ap?.quick) n++;
  });
  return n;
}
