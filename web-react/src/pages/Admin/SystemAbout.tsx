import React, { useCallback, useEffect, useState } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import adminI18n from '../../i18n';
import './adminForms.css';
import { Progress, Spin, message } from 'antd';
import {
  Tag as TagIcon,
  Server,
  Cuboid,
  CornerDownRight,
  RefreshCw,
  Activity,
  Cpu,
  Layers,
  ShieldCheck,
} from 'lucide-react';
import request from '../../utils/request';
import { useThemeStore } from '../../store/theme';

interface RuntimeInfo {
  instance_name: string;
  instance_id: string;
  hostname?: string;
  pid?: number;
  status: string;
  role: string;
  serves_gateway?: boolean;
  serves_admin?: boolean;
  runs_worker?: boolean;
  is_leader?: boolean;
  is_self?: boolean;
  is_docker?: boolean;
  listen_addr?: string;
  cpu_percent: number;
  cpu_cores?: number;
  cpu_used_cores?: number;
  memory_percent: number;
  memory_used_bytes?: number;
  memory_total_bytes?: number;
  host_cpu_percent?: number;
  host_cpu_cores?: number;
  host_cpu_used_cores?: number;
  host_memory_percent?: number;
  host_memory_used_bytes?: number;
  host_memory_total_bytes?: number;
  host_started_at?: string;
  host_os?: string;
  host_platform?: string;
  docker_cpu_percent?: number;
  docker_cpu_cores?: number;
  docker_cpu_used_cores?: number;
  docker_cpu_quota_cores?: number | null;
  docker_host_cpu_percent?: number;
  docker_memory_percent?: number;
  docker_memory_used_bytes?: number;
  docker_memory_total_bytes?: number;
  docker_memory_limit_bytes?: number | null;
  docker_host_memory_percent?: number;
  disk_percent: number;
  disk_used_bytes?: number;
  disk_total_bytes?: number;
  platform: string;
  started_at: string;
  uptime_seconds?: number;
  go_version?: string;
  goroutines?: number;
  gomaxprocs?: number;
  heap_alloc_bytes?: number;
  heap_sys_bytes?: number;
  gomemlimit_bytes?: number;
  num_gc?: number;
  db_open_conns?: number;
  db_in_use?: number;
  db_idle?: number;
  db_max_open?: number;
  last_heartbeat_at?: string;
  heartbeat_unix_ms?: number;
}

interface OrchestrationInfo {
  mode: 'monolith' | 'multi-role' | string;
  discovery: 'redis' | 'database' | 'local' | string;
  total_nodes: number;
  online_nodes: number;
  role_counts: Record<string, number>;
  updated_at: string;
}

type RoleFilter = 'all_nodes' | 'gateway' | 'admin' | 'worker';

/** 与控制台仪表盘灰底（--dashboard / #f0f4f9）一致 */
const SITE_SURFACE = 'bg-dashboard';
const SITE_SURFACE_SOFT = 'bg-dashboard/80 dark:bg-muted/40';

const formatPct = (v: number) => {
  if (!Number.isFinite(v)) return '0%';
  const rounded = Math.round(v * 10) / 10;
  return `${rounded}%`;
};

const formatCapacity = (bytes?: number): string => {
  if (!bytes || !Number.isFinite(bytes) || bytes <= 0) return '';
  const g = bytes / (1024 ** 3);
  if (g >= 10) return `${Math.round(g)}G`;
  if (g >= 1) {
    const rounded = Math.round(g * 10) / 10;
    return `${Number.isInteger(rounded) ? rounded.toFixed(0) : rounded.toFixed(1)}G`;
  }
  const m = bytes / (1024 ** 2);
  return `${Math.max(1, Math.round(m))}M`;
};

const formatUsedBytes = (bytes?: number): string => {
  if (bytes === undefined || !Number.isFinite(bytes) || bytes < 0) return '';
  if (bytes === 0) return '0M';
  const g = bytes / (1024 ** 3);
  if (g >= 1) {
    const rounded = Math.round(g * 10) / 10;
    return `${Number.isInteger(rounded) ? rounded.toFixed(0) : rounded.toFixed(1)}G`;
  }
  const m = bytes / (1024 ** 2);
  return `${Math.max(1, Math.round(m))}M`;
};

const formatBytesUsage = (usedBytes?: number, totalBytes?: number): string => {
  const used = formatUsedBytes(usedBytes);
  const total = formatCapacity(totalBytes);
  if (!used || !total) return '';
  return `${used} / ${total}`;
};

const cpuCoreLabel = (cores?: number): string => {
  if (!cores || !Number.isFinite(cores) || cores <= 0) return '';
  const rounded = Math.round(cores * 100) / 100;
  return adminI18n.t('ui_admin.about_cores', { v0: rounded });
};

const formatCpuUsage = (usedCores?: number, totalCores?: number): string => {
  if (usedCores === undefined || !Number.isFinite(usedCores) || !totalCores || totalCores <= 0) return '';
  const used = Math.round(Math.max(0, usedCores) * 100) / 100;
  const total = Math.round(totalCores * 100) / 100;
  return adminI18n.t('ui_admin.about_used_cores', { v0: used, v1: total });
};

const formatUptime = (sec?: number): string => {
  if (sec === undefined || !Number.isFinite(sec) || sec < 0) return '';
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = Math.floor(sec % 60);
  if (d > 0) return adminI18n.t('ui_admin.about_uptime_days', { v0: d, v1: h });
  if (h > 0) return adminI18n.t('ui_admin.about_uptime_hours', { v0: h, v1: m });
  if (m > 0) return adminI18n.t('ui_admin.about_uptime_mins', { v0: m, v1: s });
  return adminI18n.t('ui_admin.about_uptime_seconds', { v0: s });
};

const formatTimeWithTz = (raw?: string | null, fallbackTz?: string): string => {
  if (!raw) return '-';
  const trimmed = raw.trim();
  if (!trimmed || trimmed === '-') return '-';
  if (trimmed.includes('(UTC') || trimmed.endsWith('UTC')) {
    return trimmed;
  }
  const match = trimmed.match(/^(\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2})\s+([+-]\d{2}):?(\d{2})$/);
  if (match) {
    const [, dt, signHours, minutesStr] = match;
    const sign = signHours[0];
    const hours = parseInt(signHours.slice(1), 10);
    const minutes = parseInt(minutesStr, 10);
    if (hours === 0 && minutes === 0) return `${dt} (UTC)`;
    if (minutes === 0) return `${dt} (UTC${sign}${hours})`;
    return `${dt} (UTC${sign}${hours}:${minutesStr})`;
  }
  const zMatch = trimmed.match(/^(\d{4}-\d{2}-\d{2})[T ](\d{2}:\d{2}:\d{2})(?:\.\d+)?Z$/);
  if (zMatch) {
    return `${zMatch[1]} ${zMatch[2]} (UTC)`;
  }
  if (fallbackTz && /^\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}$/.test(trimmed)) {
    return `${trimmed} (${fallbackTz})`;
  }
  return trimmed;
};

const ringStroke = (pct: number, isLight: boolean) => {
  if (pct >= 90) return '#ef4444';
  if (pct >= 70) return '#f59e0b';
  return isLight ? '#16a34a' : '#4ade80';
};

const MetricRing: React.FC<{
  percent: number;
  isLight: boolean;
  label?: string;
  detail?: string;
  subText?: string;
  extraSubText?: string;
  stacked?: boolean;
}> = ({ percent, isLight, label, detail, subText, extraSubText, stacked }) => {
  const pct = Math.max(0, Math.min(100, Number.isFinite(percent) ? percent : 0));
  return (
    <div className={stacked ? "flex min-w-0 flex-col items-center gap-1 text-center" : "flex items-center gap-2"}>
      {label && <span className="text-[11px] text-muted-foreground leading-tight">{label}</span>}
      <Progress type="circle" percent={pct} size={stacked ? 48 : 44} strokeWidth={8}
        strokeColor={ringStroke(pct, isLight)} trailColor={isLight ? "#e2e8f0" : "rgba(255,255,255,0.1)"}
        format={() => <span className="text-[10px] font-medium text-foreground">{formatPct(pct)}</span>} />
      <div className="min-w-0 flex flex-col gap-0.5 leading-normal tabular-nums text-[11px]">
        {(subText || detail) && <span className="text-foreground">{subText || detail}</span>}
        {extraSubText && <span className="text-muted-foreground">{extraSubText}</span>}
      </div>
    </div>
  );
};

type BadgeVariant = 'default' | 'secondary' | 'outline' | 'success' | 'info' | 'warning' | 'purple';

const Badge: React.FC<{
  children: React.ReactNode;
  variant?: BadgeVariant;
}> = ({ children, variant = 'secondary' }) => {
  const styles: Record<BadgeVariant, string> = {
    default: 'border-transparent bg-primary text-primary-foreground',
    secondary: 'border-border bg-muted text-muted-foreground',
    outline: 'border-border bg-background text-foreground',
    success: 'border-transparent bg-emerald-500/10 text-emerald-700 dark:text-emerald-400',
    info: 'border-transparent bg-sky-500/10 text-sky-700 dark:text-sky-400',
    warning: 'border-transparent bg-amber-500/10 text-amber-700 dark:text-amber-400',
    purple: 'border-transparent bg-purple-500/10 text-purple-700 dark:text-purple-400',
  };
  return (
    <span className={`inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[11px] font-medium leading-none transition-colors ${styles[variant]}`}>
      {children}
    </span>
  );
};

const Card: React.FC<{ children: React.ReactNode; className?: string }> = ({ children, className = '' }) => (
  <div className={`rounded-lg border border-border bg-card text-card-foreground shadow-sm ${className}`}>
    {children}
  </div>
);

function roleBadgeStyle(role: string): { label: string; variant: BadgeVariant } {
  switch (role) {
    case 'gateway':
      return { label: 'gateway', variant: 'info' };
    case 'admin':
      return { label: 'admin', variant: 'purple' };
    case 'worker':
      return { label: 'worker', variant: 'warning' };
    case 'all':
      return { label: adminI18n.t('ui_admin.about_all'), variant: 'outline' };
    default:
      return { label: role || 'master', variant: 'outline' };
  }
}

interface RuntimeRowView {
  key: string;
  name: string;
  subId: string;
  online: boolean;
  stale?: boolean;
  statusText: string;
  role: string;
  roleBadge: string;
  roleVariant: BadgeVariant;
  typeBadge: string;
  isLeader?: boolean;
  isSelf?: boolean;
  isChild?: boolean;
  hasChild?: boolean;
  cpuPercent: number;
  cpuDetail: string;
  cpuSub: string;
  cpuExtraSub?: string;
  memPercent: number;
  memDetail: string;
  memSub: string;
  memExtraSub?: string;
  diskPercent: number;
  diskDetail: string;
  diskSub: string;
  runtimeSub?: string;
  dbPoolSub?: string;
  startedAt: string;
  uptimeText?: string;
}

function nodeToRowView(node: RuntimeInfo, asChild: boolean, nowMs: number): RuntimeRowView {
  const isStale = node.status === 'stale';
  const online = node.status === 'online';
  const rb = roleBadgeStyle(node.role);

  const diskDetail = formatCapacity(node.disk_total_bytes);
  const diskSub = formatBytesUsage(node.disk_used_bytes, node.disk_total_bytes);

  const cpuPct = asChild && node.is_docker ? (node.docker_cpu_percent ?? node.cpu_percent) : node.cpu_percent;
  const cpuCores = asChild && node.is_docker ? (node.docker_cpu_cores ?? node.cpu_cores) : node.cpu_cores;
  const cpuUsed = asChild && node.is_docker ? (node.docker_cpu_used_cores ?? node.cpu_used_cores) : node.cpu_used_cores;

  const memPct = asChild && node.is_docker ? (node.docker_memory_percent ?? node.memory_percent) : node.memory_percent;
  const memTotal = asChild && node.is_docker ? (node.docker_memory_total_bytes ?? node.memory_total_bytes) : node.memory_total_bytes;
  const memUsed = asChild && node.is_docker ? (node.docker_memory_used_bytes ?? node.memory_used_bytes) : node.memory_used_bytes;

  const heapStr = node.heap_alloc_bytes ? `Heap ${formatUsedBytes(node.heap_alloc_bytes)}` : '';
  const limitStr = node.gomemlimit_bytes && node.gomemlimit_bytes > 0 ? adminI18n.t('ui_admin.about_soft_limit', { v0: formatCapacity(node.gomemlimit_bytes) }) : '';
  const memExtra = heapStr ? [heapStr, limitStr].filter(Boolean).join(' / ') : (
    asChild && node.docker_host_memory_percent !== undefined ? adminI18n.t('ui_admin.about_host_share', { v0: formatPct(node.docker_host_memory_percent) }) : undefined
  );

  let hbNote = '';
  if (node.heartbeat_unix_ms && node.heartbeat_unix_ms > 0) {
    const deltaS = Math.max(0, Math.round((nowMs - node.heartbeat_unix_ms) / 1000));
    hbNote = deltaS <= 6 ? adminI18n.t('ui_admin.about_now') : adminI18n.t('ui_admin.about_elapsed', { v0: deltaS });
  }

  return {
    key: node.instance_id || `${node.role}-${node.instance_name}`,
    name: node.instance_name || node.hostname || 'laiai-core',
    subId: [
      node.instance_id,
      node.listen_addr ? adminI18n.t('ui_admin.about_listen', { v0: node.listen_addr }) : '',
      hbNote ? adminI18n.t('ui_admin.about_heartbeat', { v0: hbNote }) : '',
    ].filter(Boolean).join(' · '),
    online,
    stale: isStale,
    statusText: online ? adminI18n.t('rate_display.online') : (isStale ? adminI18n.t('ui_admin.about_stale') : (!node.status || node.status === 'offline' ? adminI18n.t('rate_display.offline') : node.status)),
    role: node.role,
    roleBadge: rb.label,
    roleVariant: rb.variant,
    typeBadge: node.is_docker ? adminI18n.t('ui_admin.about_container', { v0: node.platform || '-' }) : (node.platform || '-'),
    isLeader: node.is_leader,
    isSelf: node.is_self,
    isChild: asChild,
    cpuPercent: cpuPct,
    cpuDetail: cpuCoreLabel(cpuCores),
    cpuSub: formatCpuUsage(cpuUsed, cpuCores),
    cpuExtraSub: asChild && node.docker_host_cpu_percent !== undefined
      ? adminI18n.t('ui_admin.about_host_share', { v0: formatPct(node.docker_host_cpu_percent) })
      : (node.gomaxprocs ? `GOMAXPROCS=${node.gomaxprocs}` : undefined),
    memPercent: memPct,
    memDetail: formatCapacity(memTotal),
    memSub: formatBytesUsage(memUsed, memTotal),
    memExtraSub: memExtra,
    diskPercent: node.disk_percent,
    diskDetail,
    diskSub,
    runtimeSub: node.goroutines !== undefined ? adminI18n.t('ui_admin.about_goroutines', { v0: node.goroutines, v1: node.num_gc ?? 0 }) : undefined,
    dbPoolSub: node.db_max_open !== undefined
      ? adminI18n.t('ui_admin.about_db_pool', { v0: node.db_in_use ?? 0, v1: node.db_open_conns ?? 0, v2: node.db_max_open })
      : undefined,
    startedAt: formatTimeWithTz(node.started_at, 'UTC'),
    uptimeText: formatUptime(node.uptime_seconds),
  };
}

const RuntimePanel: React.FC<{
  runtime: RuntimeInfo;
  nodes: RuntimeInfo[];
  roleFilter: RoleFilter;
  isLight: boolean;
}> = ({ runtime, nodes, roleFilter, isLight }) => {
  const sourceNodes = nodes.length > 0 ? nodes : [runtime];
  const filteredNodes = sourceNodes.filter((n) => {
    if (roleFilter === 'all_nodes') return true;
    if (roleFilter === 'gateway') return n.serves_gateway ?? (n.role === 'gateway' || n.role === 'all');
    if (roleFilter === 'admin') return n.serves_admin ?? (n.role === 'admin' || n.role === 'all');
    if (roleFilter === 'worker') return n.runs_worker ?? (n.role === 'worker' || n.role === 'all');
    return true;
  });

  const anyDocker = sourceNodes.some((n) => n.is_docker);
  const nowMs = Date.now();
  const rows: RuntimeRowView[] = [];

  if (anyDocker && filteredNodes.length > 0) {
    const anchor = filteredNodes.find((n) => n.is_docker) || runtime;
    const hostDiskDetail = formatCapacity(anchor.disk_total_bytes);
    const hostDiskSub = formatBytesUsage(anchor.disk_used_bytes, anchor.disk_total_bytes);
    rows.push({
      key: 'host',
      name: adminI18n.t('ui_admin.about_host', { v0: anchor.hostname || 'Docker Host' }),
      subId: 'host',
      online: true,
      statusText: adminI18n.t('rate_display.online'),
      role: 'host',
      roleBadge: 'host',
      roleVariant: 'outline',
      typeBadge: adminI18n.t('ui_admin.about_host_value', { v0: anchor.host_platform || anchor.host_os || anchor.platform || '-' }),
      hasChild: filteredNodes.length > 0,
      cpuPercent: anchor.host_cpu_percent ?? anchor.cpu_percent,
      cpuDetail: cpuCoreLabel(anchor.host_cpu_cores ?? anchor.cpu_cores),
      cpuSub: formatCpuUsage(anchor.host_cpu_used_cores ?? anchor.cpu_used_cores, anchor.host_cpu_cores ?? anchor.cpu_cores),
      memPercent: anchor.host_memory_percent ?? anchor.memory_percent,
      memDetail: formatCapacity(anchor.host_memory_total_bytes ?? anchor.memory_total_bytes),
      memSub: formatBytesUsage(anchor.host_memory_used_bytes ?? anchor.memory_used_bytes, anchor.host_memory_total_bytes ?? anchor.memory_total_bytes),
      diskPercent: anchor.disk_percent,
      diskDetail: hostDiskDetail,
      diskSub: hostDiskSub,
      startedAt: formatTimeWithTz(anchor.host_started_at || anchor.started_at, 'UTC'),
    });
    filteredNodes.forEach((n) => rows.push(nodeToRowView(n, true, nowMs)));
  } else {
    filteredNodes.forEach((n) => rows.push(nodeToRowView(n, false, nowMs)));
  }

  const hostRow = rows[0]?.key === 'host' ? rows[0] : null;
  const childRows = hostRow ? rows.slice(1) : rows;

  return (
    <Card>
      {/* 手机端：宿主卡片或独立角色容器卡片 */}
      <div className="md:hidden p-3 space-y-2.5">
        {rows.length === 0 && (
          <div className="text-center text-xs text-muted-foreground py-6">{adminI18n.t('ui_admin.about_empty')}</div>
        )}
        {hostRow && (
          <div className={`rounded-md border border-border px-3 py-2.5 space-y-2.5 ${SITE_SURFACE_SOFT}`}>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 min-w-0">
                <div className="w-7 h-7 rounded-md border border-border bg-background flex items-center justify-center shrink-0 relative">
                  <Server className="w-3.5 h-3.5 text-foreground" />
                  <span className="absolute -bottom-0.5 -right-0.5 w-2 h-2 rounded-full ring-2 ring-card bg-emerald-500" />
                </div>
                <div className="min-w-0">
                  <div className="text-xs font-semibold text-foreground break-all">{hostRow.name}</div>
                  <div className="text-[11px] font-mono text-muted-foreground leading-normal">{hostRow.subId}</div>
                </div>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <Badge variant="success">
                  <span className="w-1 h-1 rounded-full bg-emerald-500" />
                  {hostRow.statusText}
                </Badge>
                <Badge variant={hostRow.roleVariant}>{hostRow.roleBadge}</Badge>
              </div>
            </div>
            <div className="grid grid-cols-3 gap-1.5 pt-2 border-t border-border">
              <div className={`rounded-md border border-border py-1.5 ${SITE_SURFACE}`}>
                <MetricRing percent={hostRow.cpuPercent} isLight={isLight} label="CPU" detail={hostRow.cpuDetail} subText={hostRow.cpuSub} stacked />
              </div>
              <div className={`rounded-md border border-border py-1.5 ${SITE_SURFACE}`}>
                <MetricRing percent={hostRow.memPercent} isLight={isLight} label={adminI18n.t('ui_admin.about_memory')} detail={hostRow.memDetail} subText={hostRow.memSub} stacked />
              </div>
              <div className={`rounded-md border border-border py-1.5 ${SITE_SURFACE}`}>
                <MetricRing percent={hostRow.diskPercent} isLight={isLight} label={adminI18n.t('ui_admin.about_storage')} detail={hostRow.diskDetail} subText={hostRow.diskSub} stacked />
              </div>
            </div>
          </div>
        )}

        {childRows.map((row) => (
          <div key={row.key} className={hostRow ? 'ml-2 pl-2.5 border-l-2 border-border' : ''}>
            {hostRow && (
              <div className="flex items-center gap-1 text-[10px] text-muted-foreground mb-1">
                <CornerDownRight className="w-3 h-3 shrink-0" />
                <span>{adminI18n.t('ui_admin.about_container_node')}</span>
              </div>
            )}
            <div className={`rounded-md border border-border/80 p-2.5 space-y-2 ${SITE_SURFACE}`}>
              <div className="flex items-center justify-between gap-2 flex-wrap">
                <div className="flex items-center gap-2 min-w-0">
                  <div className="w-6 h-6 rounded-md border border-border/80 bg-background/80 flex items-center justify-center shrink-0 relative">
                    <Cuboid className="w-3 h-3 text-muted-foreground" />
                    <span
                      className={`absolute -bottom-0.5 -right-0.5 w-1.5 h-1.5 rounded-full ring-2 ring-card ${
                        row.online ? 'bg-emerald-500' : (row.stale ? 'bg-amber-500' : 'bg-muted-foreground/40')
                      }`}
                    />
                  </div>
                  <div className="min-w-0">
                    <div className="text-xs font-medium text-foreground break-all">{row.name}</div>
                    <div className="text-[11px] font-mono text-muted-foreground leading-normal">{row.subId}</div>
                  </div>
                </div>
                <div className="flex items-center gap-1 flex-wrap shrink-0">
                  <Badge variant={row.online ? 'success' : (row.stale ? 'warning' : 'secondary')}>{row.statusText}</Badge>
                  <Badge variant={row.roleVariant}>{row.roleBadge}</Badge>
                  {row.isLeader && <Badge variant="purple">{adminI18n.t('ui_admin.about_leader')}</Badge>}
                  {row.isSelf && <Badge variant="default">{adminI18n.t('ui_admin.about_local_node')}</Badge>}
                </div>
              </div>

              <div className="grid grid-cols-3 gap-1.5 pt-2 border-t border-border/70">
                <div className="rounded-md border border-border/70 py-1.5 bg-card/60">
                  <MetricRing percent={row.cpuPercent} isLight={isLight} label="CPU" detail={row.cpuDetail} subText={row.cpuSub} extraSubText={row.cpuExtraSub} stacked />
                </div>
                <div className="rounded-md border border-border/70 py-1.5 bg-card/60">
                  <MetricRing percent={row.memPercent} isLight={isLight} label={adminI18n.t('ui_admin.about_memory')} detail={row.memDetail} subText={row.memSub} extraSubText={row.memExtraSub} stacked />
                </div>
                <div className="rounded-md border border-border/70 py-1.5 bg-card/60">
                  <MetricRing percent={row.diskPercent} isLight={isLight} label={adminI18n.t('ui_admin.about_storage')} detail={row.diskDetail} subText={row.diskSub} stacked />
                </div>
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 pt-1.5 border-t border-border/70 text-[11px] text-muted-foreground">
                <span>{[row.runtimeSub, row.dbPoolSub].filter(Boolean).join(' · ') || '-'}</span>
                <span className="tabular-nums text-foreground whitespace-nowrap">{row.uptimeText || row.startedAt}</span>
              </div>
            </div>
          </div>
        ))}
      </div>

      {/* 桌面端：完整多角色容器监听树形表格 */}
      <div className="hidden md:block overflow-x-auto p-3">
        <div className={`rounded-md border border-border overflow-hidden ${SITE_SURFACE_SOFT}`}>
          <table className="w-full border-collapse text-left">
            <thead>
              <tr className="text-[11px] text-muted-foreground border-b border-border">
                <th className="font-normal px-3 py-1.5 whitespace-nowrap">{adminI18n.t('ui_admin.about_instances')}</th>
                <th className="font-normal px-2.5 py-1.5 whitespace-nowrap">{adminI18n.t('common.status')}</th>
                <th className="font-normal px-2.5 py-1.5 whitespace-nowrap">{adminI18n.t('ui_admin.about_role')}</th>
                <th className="font-normal px-2.5 py-1.5 whitespace-nowrap">CPU</th>
                <th className="font-normal px-2.5 py-1.5 whitespace-nowrap">{adminI18n.t('ui_admin.about_heap')}</th>
                <th className="font-normal px-2.5 py-1.5 whitespace-nowrap">{adminI18n.t('ui_admin.about_storage')}</th>
                <th className="font-normal px-2.5 py-1.5 whitespace-nowrap">{adminI18n.t('ui_admin.about_connections')}</th>
                <th className="font-normal px-2.5 py-1.5 whitespace-nowrap">{adminI18n.t('ui_admin.about_uptime')}</th>
              </tr>
            </thead>
            <tbody>
              {rows.length === 0 && (
                <tr>
                  <td colSpan={8} className="px-4 py-8 text-center text-xs text-muted-foreground">
                    {adminI18n.t('ui_admin.about_empty')}
                  </td>
                </tr>
              )}
              {rows.map((row, idx) => (
                <tr
                  key={row.key}
                  className={`align-middle ${
                    row.isChild
                      ? 'border-t border-dashed border-border/80 bg-muted/30 dark:bg-black/20'
                      : idx > 0
                        ? 'border-t border-border'
                        : 'bg-card/60 dark:bg-card/30'
                  }`}
                >
                  <td className={`relative min-w-[230px] ${row.isChild ? 'pl-[25px] pr-2.5 py-2' : 'px-3 py-2.5'}`}>
                    {row.hasChild && (
                      <span className="absolute left-[25px] top-[38px] bottom-0 w-px bg-border pointer-events-none" />
                    )}
                    {row.isChild ? (
                      <>
                        <span className="absolute left-[25px] top-0 h-1/2 w-3.5 border-l border-b border-border rounded-bl-md pointer-events-none" />
                        <div className="pl-5 flex items-center gap-2 min-w-0">
                          <div className="w-6 h-6 rounded-md border border-border/80 bg-background/80 flex items-center justify-center shrink-0 relative">
                            <Cuboid className="w-3 h-3 text-muted-foreground" />
                            <span
                              className={`absolute -bottom-0.5 -right-0.5 w-1.5 h-1.5 rounded-full ring-2 ring-card ${
                                row.online ? 'bg-emerald-500' : (row.stale ? 'bg-amber-500' : 'bg-muted-foreground/40')
                              }`}
                            />
                          </div>
                          <div className="min-w-0 leading-tight">
                            <div className="text-xs font-medium text-foreground truncate max-w-[200px]">
                              {row.name}
                            </div>
                            <div className="text-[10px] font-mono text-muted-foreground truncate max-w-[240px]">
                              {row.subId}
                            </div>
                          </div>
                        </div>
                      </>
                    ) : (
                      <div className="flex items-center gap-2 min-w-0">
                        <div className="w-7 h-7 rounded-md border border-border bg-background flex items-center justify-center shrink-0 relative">
                          <Server className="w-3.5 h-3.5 text-foreground" />
                          <span
                            className={`absolute -bottom-0.5 -right-0.5 w-2 h-2 rounded-full ring-2 ring-card ${
                              row.online ? 'bg-emerald-500' : (row.stale ? 'bg-amber-500' : 'bg-muted-foreground/40')
                            }`}
                          />
                        </div>
                        <div className="min-w-0 leading-tight">
                          <div className="text-xs font-semibold text-foreground truncate max-w-[200px]">
                            {row.name}
                          </div>
                          <div className="text-[10px] font-mono text-muted-foreground truncate max-w-[240px]">
                            {row.subId}
                          </div>
                        </div>
                      </div>
                    )}
                  </td>
                  <td className="px-2.5 py-2 whitespace-nowrap">
                    <Badge variant={row.online ? 'success' : (row.stale ? 'warning' : 'secondary')}>
                      <span className={`w-1 h-1 rounded-full ${row.online ? 'bg-emerald-500' : (row.stale ? 'bg-amber-500' : 'bg-muted-foreground')}`} />
                      {row.statusText}
                    </Badge>
                  </td>
                  <td className="px-2.5 py-2 whitespace-nowrap">
                    <div className="flex items-center gap-1 flex-wrap">
                      <Badge variant={row.roleVariant}>{row.roleBadge}</Badge>
                      {row.isLeader && <Badge variant="purple">{adminI18n.t('ui_admin.about_leader')}</Badge>}
                      {row.isSelf && <Badge variant="default">{adminI18n.t('ui_admin.about_responding')}</Badge>}
                      {row.typeBadge && <Badge variant="secondary">{row.typeBadge}</Badge>}
                    </div>
                  </td>
                  <td className="px-2.5 py-2 whitespace-nowrap">
                    <MetricRing percent={row.cpuPercent} isLight={isLight} detail={row.cpuDetail} subText={row.cpuSub} extraSubText={row.cpuExtraSub} />
                  </td>
                  <td className="px-2.5 py-2 whitespace-nowrap">
                    <MetricRing percent={row.memPercent} isLight={isLight} detail={row.memDetail} subText={row.memSub} extraSubText={row.memExtraSub} />
                  </td>
                  <td className="px-2.5 py-2 whitespace-nowrap">
                    <MetricRing percent={row.diskPercent} isLight={isLight} detail={row.diskDetail} subText={row.diskSub} />
                  </td>
                  <td className="px-2.5 py-2 whitespace-nowrap">
                    {row.runtimeSub || row.dbPoolSub ? (
                      <div className="flex flex-col gap-0.5 text-[11px] tabular-nums leading-tight">
                        {row.runtimeSub && <span className="text-foreground">{row.runtimeSub}</span>}
                        {row.dbPoolSub && <span className="text-[10px] text-muted-foreground">{row.dbPoolSub}</span>}
                      </div>
                    ) : (
                      <span className="text-xs text-muted-foreground">-</span>
                    )}
                  </td>
                  <td className="px-2.5 py-2 whitespace-nowrap">
                    <div className="flex flex-col gap-0.5 leading-tight">
                      <span className="text-xs tabular-nums text-foreground">{row.startedAt}</span>
                      {row.uptimeText && <span className="text-[10px] tabular-nums text-muted-foreground">{row.uptimeText}</span>}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </Card>
  );
};

const SystemAbout: React.FC = () => {
  const { t } = useTranslation();
  const { themeMode } = useThemeStore();
  const isLight = themeMode === 'light';
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [roleFilter, setRoleFilter] = useState<RoleFilter>('all_nodes');
  const [version, setVersion] = useState<string | null>(null);
  const [runtime, setRuntime] = useState<RuntimeInfo | null>(null);
  const [nodes, setNodes] = useState<RuntimeInfo[]>([]);
  const [orchestration, setOrchestration] = useState<OrchestrationInfo | null>(null);

  const fetchInfo = useCallback(async (silent = false) => {
    if (!silent) setRefreshing(true);
    try {
      const res = await request.get('/system/about', (silent ? { skipErrorHandler: true } : undefined) as any) as any;
      if (res?.success) {
        setVersion(res.version || null);
        setRuntime(res.runtime || null);
        setNodes(Array.isArray(res.nodes) ? res.nodes : (res.runtime ? [res.runtime] : []));
        setOrchestration(res.orchestration || null);
      } else if (!silent) {
        message.error(adminI18n.t('ui_admin.about_failed'));
      }
    } catch (e: any) {
      if (!silent) {
        message.error(e.message || adminI18n.t('ui_admin.about_failed'));
      }
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void fetchInfo(false);
  }, [fetchInfo]);

  useEffect(() => {
    if (!autoRefresh) return undefined;
    const timer = window.setInterval(() => {
      if (!document.hidden) {
        void fetchInfo(true);
      }
    }, 5000);
    return () => window.clearInterval(timer);
  }, [autoRefresh, fetchInfo]);

  if (loading) {
    return (
      <div className="flex items-center justify-center h-[60vh]">
        <Spin size="large" />
      </div>
    );
  }

  const allNodes = nodes.length > 0 ? nodes : (runtime ? [runtime] : []);
  const gatewayCount = allNodes.filter((n) => n.serves_gateway ?? (n.role === 'gateway' || n.role === 'all')).length;
  const adminCount = allNodes.filter((n) => n.serves_admin ?? (n.role === 'admin' || n.role === 'all')).length;
  const workerCount = allNodes.filter((n) => n.runs_worker ?? (n.role === 'worker' || n.role === 'all')).length;
  const onlineCount = orchestration?.online_nodes ?? allNodes.filter((n) => n.status === 'online').length;
  const totalCount = orchestration?.total_nodes ?? allNodes.length;
  const isMultiRole = orchestration?.mode === 'multi-role' || totalCount > 1;
  const discoveryLabel =
    orchestration?.discovery === 'redis'
      ? t('ui_admin.about_redis')
      : orchestration?.discovery === 'database'
        ? t('ui_admin.about_database')
        : t('ui_admin.about_local');

  const filterCards: Array<{ key: RoleFilter; title: string; count: number; hint: string; icon: React.ReactNode }> = [
    {
      key: 'all_nodes',
      title: t('ui_admin.about_all_instances'),
      count: totalCount,
      hint: t('ui_admin.about_online_count', { v0: onlineCount, v1: isMultiRole ? t('ui_admin.about_multi') : t('ui_admin.about_combined') }),
      icon: <Layers className="w-4 h-4 text-primary" />,
    },
    {
      key: 'gateway',
      title: t('ui_admin.about_gateway'),
      count: gatewayCount,
      hint: t('ui_admin.about_gateway_hint'),
      icon: <Activity className="w-4 h-4 text-sky-500" />,
    },
    {
      key: 'admin',
      title: t('ui_admin.about_admin'),
      count: adminCount,
      hint: t('ui_admin.about_admin_hint'),
      icon: <ShieldCheck className="w-4 h-4 text-purple-500" />,
    },
    {
      key: 'worker',
      title: t('ui_admin.about_worker'),
      count: workerCount,
      hint: t('ui_admin.about_worker_hint'),
      icon: <Cpu className="w-4 h-4 text-amber-500" />,
    },
  ];

  return (
    <div className="admin-localized admin-about max-w-6xl mx-auto space-y-4 pb-8 text-foreground">
      <div className="flex flex-wrap items-center justify-between gap-3 pb-3 mb-1 border-b border-border">
        <div className="flex flex-col gap-0.5">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-[13px] font-bold text-foreground leading-tight">{t('ui_admin.about_title')}</span>
            <Badge variant={isMultiRole ? 'info' : 'outline'}>
              {isMultiRole ? t('ui_admin.about_multiple_roles') : t('ui_admin.about_single')}
            </Badge>
            <Badge variant="secondary">{discoveryLabel}</Badge>
          </div>
          <div className="text-xs text-muted-foreground leading-normal">
            <Trans i18nKey="ui_admin.about_details" values={{ v0: 'docker-compose.roles.yml' }} components={{ cmd: <code className="font-mono px-1 py-0.5 rounded bg-muted text-foreground" /> }} />
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            aria-pressed={autoRefresh}
            onClick={() => setAutoRefresh((v) => !v)}
            className={`inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium transition-colors cursor-pointer ${
              autoRefresh
                ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
                : 'border-border bg-card text-muted-foreground'
            }`}
          >
            <span className={`w-1.5 h-1.5 rounded-full ${autoRefresh ? 'bg-emerald-500 animate-pulse' : 'bg-muted-foreground/50'}`} />
            {autoRefresh ? t('ui_admin.about_refreshing') : t('ui_admin.about_paused')}
          </button>
          <button
            type="button"
            onClick={() => void fetchInfo(false)}
            disabled={refreshing}
            className="inline-flex items-center gap-1.5 rounded-md border border-border bg-card px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted/60 transition-colors cursor-pointer disabled:opacity-60"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${refreshing ? 'animate-spin' : ''}`} />
            {t('dashboard.refresh_now')}
          </button>
        </div>
      </div>

      {/* 多角色容器角色筛选与拓扑汇总 */}
      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
        {filterCards.map((fc) => {
          const active = roleFilter === fc.key;
          return (
            <button
              key={fc.key}
              type="button"
              aria-pressed={active}
              onClick={() => setRoleFilter(fc.key)}
              className={`text-left rounded-lg border px-3.5 py-3 transition-all cursor-pointer ${
                active
                  ? 'border-primary bg-primary/5 shadow-sm'
                  : 'border-border bg-card hover:border-border/80 hover:bg-muted/30'
              }`}
            >
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-medium text-muted-foreground">{fc.title}</span>
                {fc.icon}
              </div>
              <div className="mt-1.5 flex items-baseline gap-1.5">
                <span className="text-xl font-bold tabular-nums text-foreground">{fc.count}</span>
                <span className="text-[11px] text-muted-foreground">{t('ui_admin.about_nodes')}</span>
              </div>
              <div className="mt-1 text-xs text-muted-foreground leading-normal">{fc.hint}</div>
            </button>
          );
        })}
      </div>

      {runtime && <RuntimePanel runtime={runtime} nodes={allNodes} roleFilter={roleFilter} isLight={isLight} />}

      {version && (
        <Card className="flex flex-wrap items-center justify-between gap-3 px-5 py-4">
          <div className="flex flex-wrap items-center gap-3">
            <TagIcon className="w-5 h-5 text-muted-foreground" />
            <h2 className="text-sm font-semibold m-0">{t('ui_admin.about_version')}</h2>
            <Badge variant="secondary">laiai {version}</Badge>
            {runtime?.go_version && <Badge variant="outline">{runtime.go_version}</Badge>}
          </div>
          <div className="text-xs text-muted-foreground">
            <Trans i18nKey="ui_admin.about_deploy" values={{ v0: 'docker compose -f infra/docker-compose.yml -f infra/docker-compose.roles.yml up -d' }} components={{ cmd: <code className="font-mono px-1 py-0.5 rounded bg-muted text-foreground" /> }} />
          </div>
        </Card>
      )}
    </div>
  );
};

export default SystemAbout;
