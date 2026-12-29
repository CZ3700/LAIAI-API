import { useTranslation } from 'react-i18next';
import { billingLabels } from './billingI18n';
import './billingEditor.css';
import { formatBillingMultiplier as formatRate } from './billingContract';
import React, { useMemo } from 'react';
import {
  Bar,
  BarChart,
  CartesianGrid,
  Cell,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import ErrorBoundary from '../../components/ErrorBoundary';
import {
  buildDayMultiplierSegments,
  formatClockMinutes,
  isFreeTimeMultiplier,
  type TimeMultiplierRule,
} from '../../utils/timeMultipliers';

const weekdays = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'];

function rateFill(rate: number) {
  if (rate === 1) return 'var(--ui-line)';
  return rate < 1 ? '#698276' : '#b2744b';
}

function rateFillSoft(rate: number, isLight: boolean) {
  if (rate === 1) return isLight ? '#e9e6df' : '#403f3b';
  return rate < 1 ? (isLight ? '#c0d2c6' : '#385247') : (isLight ? '#e7c6ad' : '#794c35');
}

type ChartRow = {
  day: string;
  [key: string]: string | number;
};

function ScheduleTooltip({
  active,
  payload,
}: {
  active?: boolean;
  payload?: Array<{ payload?: ChartRow }>;
}) {
  const { t } = useTranslation();
  if (!active || !payload?.length) return null;
  const row = payload[0]?.payload;
  if (!row) return null;
  const segs: Array<{ range: string; rate: number; fill: string }> = [];
  for (let i = 0; row[`d${i}`] != null; i++) {
    const dur = Number(row[`d${i}`] || 0);
    if (dur <= 0) continue;
    segs.push({
      range: `${row[`a${i}`]}–${row[`b${i}`]}`,
      rate: Number(row[`r${i}`]),
      fill: rateFill(Number(row[`r${i}`])),
    });
  }
  return (
    <div className="billing-chart-tooltip grid min-w-[11rem] gap-1.5 rounded-lg border border-border/50 bg-background px-2.5 py-1.5 text-xs shadow-xl">
      <div className="font-medium text-foreground">{row.day}</div>
      {segs.map((seg) => (
        <div key={seg.range} className="flex items-center gap-2">
          <span className="h-2.5 w-2.5 shrink-0 rounded-[2px]" style={{ backgroundColor: seg.fill }} />
          <span className="text-muted-foreground tabular-nums">{seg.range}</span>
          <span className="ml-auto font-mono font-medium tabular-nums text-foreground">
            {isFreeTimeMultiplier(seg.rate) ? t('common.free') : formatRate(seg.rate) + '×'}
          </span>
        </div>
      ))}
    </div>
  );
}

const SegShape = (props: any) => {
  const { x, y, width, height, fill, payload, dataKey } = props;
  if (!width || width <= 0) return null;
  const idx = Number(String(dataKey).slice(1));
  const rate = Number(payload?.[`r${idx}`]);
  const label = !Number.isFinite(rate) ? '' : (isFreeTimeMultiplier(rate) ? '0' : formatRate(rate));
  return (
    <g>
      <rect x={x} y={y} width={width} height={height} fill={fill} rx={width > 10 ? 3 : 0} />
      {width >= label.length * 6 + 8 && label ? (
        <text
          x={x + width / 2}
          y={y + height / 2}
          textAnchor="middle"
          dominantBaseline="middle"
          fontSize={10}
          fontFamily="ui-monospace, SFMono-Regular, Menlo, monospace"
          fill="var(--foreground)"
        >
          {label}
        </text>
      ) : null}
    </g>
  );
};

const TimeMultiplierChart: React.FC<{
  items: TimeMultiplierRule[];
  invert: boolean;
  remainder?: number | null;
  isLight: boolean;
  title?: string;
  description?: string;
}> = ({ items, invert, remainder, isLight, title, description }) => {
  const { t, i18n } = useTranslation();
  const b = billingLabels(i18n.language);
  const { data, maxSegs } = useMemo(() => {
    const rows: ChartRow[] = weekdays.map((key, idx) => {
      const day = t('models.weekdays.' + key);
      const segs = buildDayMultiplierSegments(items, invert, idx + 1, remainder);
      const row: ChartRow = { day };
      segs.forEach((seg, i) => {
        row[`d${i}`] = seg.endMin - seg.startMin;
        row[`r${i}`] = seg.rate;
        row[`a${i}`] = formatClockMinutes(seg.startMin);
        row[`b${i}`] = formatClockMinutes(seg.endMin);
      });
      return row;
    });
    const max = Math.max(1, ...rows.map((row) => {
      let n = 0;
      while (row[`d${n}`] != null) n += 1;
      return n;
    }));
    return { data: rows, maxSegs: max };
  }, [items, invert, remainder, t]);

  const bars = Array.from({ length: maxSegs }, (_, i) => i);

  return (
    <div className={`billing-chart mt-3 overflow-hidden rounded-xl border border-border shadow-sm ${isLight ? 'bg-[#fafafa]' : 'bg-[#141414]'}`}>
      <div className="flex flex-wrap items-start justify-between gap-3 border-b border-border px-4 py-3">
        <div>
          <div className="text-sm font-semibold leading-none tracking-tight">{title || b.chart}</div>
          <p className="m-0 mt-1.5 text-xs text-muted-foreground">
            {description || b.chartHint}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-3 text-[11px] text-muted-foreground">
          <span className="inline-flex items-center gap-1.5">
            <span className="h-2.5 w-2.5 rounded-[2px]" style={{ backgroundColor: rateFill(0.6) }} />
            &lt; 1.00
          </span>
          <span className="inline-flex items-center gap-1.5">
            <span className="h-2.5 w-2.5 rounded-[2px]" style={{ backgroundColor: rateFillSoft(1, isLight) }} />
            1.00×
          </span>
          <span className="inline-flex items-center gap-1.5">
            <span className="h-2.5 w-2.5 rounded-[2px]" style={{ backgroundColor: rateFill(2) }} />
            &gt; 1.00
          </span>
        </div>
      </div>
      <div className="h-[280px] w-full px-2 pt-2 pb-1">
        <ErrorBoundary fallbackTitle={t('common.page_error')}>
          <ResponsiveContainer width="100%" height="100%">
            <BarChart
              accessibilityLayer
              layout="vertical"
              data={data}
              margin={{ top: 4, right: 12, left: 4, bottom: 4 }}
              barCategoryGap={10}
            >
              <CartesianGrid horizontal={false} stroke="var(--border-custom, var(--border))" />
              <XAxis
                type="number"
                domain={[0, 1440]}
                ticks={[0, 360, 720, 1080, 1440]}
                tickFormatter={(v) => formatClockMinutes(Number(v))}
                tickLine={false}
                axisLine={false}
                tickMargin={6}
                tick={{ fontSize: 10, fill: 'var(--muted-foreground)' }}
              />
              <YAxis
                type="category"
                dataKey="day"
                width={44}
                tickLine={false}
                axisLine={false}
                tick={{ fontSize: 12, fill: 'var(--foreground)' }}
              />
              <Tooltip
                cursor={{ fill: isLight ? 'rgba(0,0,0,0.04)' : 'rgba(255,255,255,0.04)' }}
                content={(props) => (
                  <ScheduleTooltip
                    active={props.active}
                    payload={props.payload as unknown as Array<{ payload?: ChartRow }>}
                  />
                )}
              />
              {bars.map((i) => (
                <Bar
                  key={i}
                  dataKey={`d${i}`}
                  stackId="sch"
                  barSize={22}
                  isAnimationActive={false}
                  shape={SegShape}
                >
                  {data.map((row) => (
                    <Cell
                      key={`${row.day}-${i}`}
                      fill={rateFillSoft(Number(row[`r${i}`] ?? 1), isLight)}
                    />
                  ))}
                </Bar>
              ))}
            </BarChart>
          </ResponsiveContainer>
        </ErrorBoundary>
      </div>
    </div>
  );
};

export default TimeMultiplierChart;
