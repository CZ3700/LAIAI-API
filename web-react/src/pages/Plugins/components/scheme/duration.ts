type DurationSpec = {
  key?: string;
  label?: string;
  min?: number;
  max?: number;
  step?: number;
  options?: unknown[];
};

export function isDurationParam(param?: DurationSpec | null): boolean {
  return !!param && (/(?:duration|seconds?|^time$|_time$)/i.test(param.key || '') ||
    /时长|時間|時長|秒/.test(param.label || ''));
}

/** Server-provided options are a closed set. Only sliders with a range allow intermediate seconds. */
export function durationStops(param?: DurationSpec | null): number[] {
  if (!param || !isDurationParam(param)) return [];
  if (param.options?.length) {
    const seconds = param.options.map(Number).filter(n => Number.isInteger(n) && (n > 0 || n === -1));
    return Array.from(new Set(seconds)).sort((a, b) => a - b);
  }
  const min = Number(param.min);
  const max = Number(param.max);
  if (!Number.isFinite(min) || !Number.isFinite(max) || min > max) return [];
  const step = Math.max(1, Math.round(param.step || 1));
  const stops = min === -1 ? [-1] : [];
  for (let n = Math.max(1, Math.ceil(min)); n <= max && stops.length < 401; n += step) stops.push(n);
  return stops;
}

export function snapDuration(value: number, stops: number[]): number {
  if (!stops.length) return value;
  if (!Number.isFinite(value)) return stops[0];
  return stops.reduce((best, n) => Math.abs(n - value) < Math.abs(best - value) ? n : best);
}
