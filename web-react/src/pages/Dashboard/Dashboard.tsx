import { tabPreferences } from '../../utils/preferences';
import { useDisplayCurrency } from '../Console/useDisplayCurrency';
import { currencyCopy } from '../Console/currencyCopy';
import { walletPlaces } from '../Console/displayCurrency';
import { displayStats } from './displayCosts';
import { dashboardScope } from './dashboardScope';
import { shouldBlockTokenCreate } from '../../utils/bindPolicy';
import { amount, needsSetup, type AccountUsage } from './firstUse';
import React, { useEffect, useState, useMemo, useRef } from 'react';
import { Link, useOutletContext } from 'react-router-dom';
import { getAnnouncementLabel, getAnnouncementDisplayTime } from '../../utils/announcement';
import { Button, Grid, Modal, Segmented, Select, Tooltip as AntTooltip } from 'antd';
import { ArrowRight, Bell, RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import request from '../../utils/request';
import useSettingsStore from '../../store/settings';
import useAuthStore from '../../store/auth';
import type { DashboardStats, Announcement, LiveMetricsResponse, LiveMetricsSnapshot } from '../../types';
import type dayjs from 'dayjs';
import { consoleFormat } from '../../layouts/consoleFormat';
import { statsCalendarNow, toCalendarDateRangeParams } from '../../utils/dateRangeParams';
import UsageAreaChart from './UsageAreaChart';
import { ActivityPanels } from './ActivityPanels';
import './dashboard.css';

const periods = ['today', 'yesterday', 'week', 'month', 'last_month'] as const;
type Period = typeof periods[number];

function getDateRange(period: Period): [dayjs.Dayjs, dayjs.Dayjs] {
  const now = statsCalendarNow();
  const date = period === 'yesterday' ? now.subtract(1, 'day')
    : period === 'last_month' ? now.subtract(1, 'month') : now;
  const unit = period === 'month' || period === 'last_month' ? 'month'
    : period === 'week' ? 'week' : 'day';
  return [date.startOf(unit), date.endOf(unit)];
}

function DayComparison({ current, previous, format }: {
  current: number;
  previous: number;
  format: (value: number) => string;
}) {
  const { t, i18n } = useTranslation();
  // 没有可比的昨日基数时，仅显示昨日实际值。
  const change = previous > 0 ? (current - previous) / previous * 100 : null;
  return (
    <div className="db-detail">
      <span>{t('dashboard.yesterday')} {format(previous)}</span>
      {change !== null && (
        <span className="db-change" title={t('dashboard.trend_compared_yesterday')}>
          {change >= 0.05 && '+'}{consoleFormat(i18n.language).number(Number(change.toFixed(1)))}%
        </span>
      )}
    </div>
  );
}

// 仅使用本页收到的最近 12 个吞吐采样。空列不插值，零值保持基线。
function LiveTrace({ snapshot }: { snapshot: LiveMetricsSnapshot }) {
  const [history, setHistory] = useState<number[]>([]);
  const last = useRef<LiveMetricsSnapshot | null>(null);
  useEffect(() => {
    if (last.current === snapshot) return;
    last.current = snapshot;
    setHistory(samples => [...samples.slice(-11), snapshot.qps]);
  }, [snapshot]);

  const peak = Math.max(...history, 0.001);
  return (
    <svg width="59" height="24" viewBox="0 0 59 24" aria-hidden className="db-live">
      {Array.from({ length: 12 }, (_, i) => {
        const value = history[history.length - 12 + i];
        const height = value ? Math.max(1, Math.round(value * 5 / peak)) : 0;
        return (
          <g key={i}>
            {Array.from({ length: 5 }, (_, j) => (
              <rect
                key={j} x={i * 5} y={20 - j * 5} width={4} height={4} rx={0.6}
                fill={height > j ? 'currentColor' : 'var(--ui-line)'}
              />
            ))}
          </g>
        );
      })}
    </svg>
  );
}

const Dashboard: React.FC<{ basePath?: string }> = ({ basePath = '' }) => {
  const { t, i18n } = useTranslation();
  const screens = Grid.useBreakpoint();
  const { settings } = useSettingsStore();
  const { user } = useAuthStore();
  const money = useDisplayCurrency(!basePath);
  const currencySymbol = money.symbol;
  const [rawStats, setStats] = useState<DashboardStats | null>(null);
  const stats = useMemo(() => displayStats(rawStats, money), [rawStats, money]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [liveMetrics, setLiveMetrics] = useState<LiveMetricsSnapshot | null>(null);
  const [liveMetricsReady, setLiveMetricsReady] = useState(false);
  const outletContext = useOutletContext<{
    announcements: Announcement[];
    notifyConsolePageReady?: () => void;
  } | null>();
  const notifyConsolePageReady = outletContext?.notifyConsolePageReady;
  const [currentPinnedIndex, setCurrentPinnedIndex] = useState<number>(0);
  const [isPinnedBannerHovered, setIsPinnedBannerHovered] = useState(false);
  const [selectedNoticeForModal, setSelectedNoticeForModal] = useState<Announcement | null>(null);
  const [isPinnedBannerFocused, setIsPinnedBannerFocused] = useState(false);
  const [isNoticeTruncated, setIsNoticeTruncated] = useState(false);
  const noticeTitleRef = useRef<HTMLSpanElement>(null);
  const noticeContentRef = useRef<HTMLDivElement>(null);
  const initializedPinnedRef = useRef(false);

  const pinnedAnnouncements = useMemo(() => {
    const raw = outletContext?.announcements?.filter((a) => a.is_pinned === 1 && a.is_active === 1) || [];
    const seen = new Set<number>();
    const list: Announcement[] = [];
    for (const item of raw) {
      if (!seen.has(item.id)) {
        seen.add(item.id);
        list.push(item);
      }
    }
    return list;
  }, [outletContext?.announcements]);

  // 当置顶通知数据到达后，随机展示一条（优先不与上次展示的相同），并重置初始化标记
  useEffect(() => {
    if (pinnedAnnouncements.length === 0) {
      setCurrentPinnedIndex(0);
      initializedPinnedRef.current = false;
      return;
    }

    if (!initializedPinnedRef.current) {
      initializedPinnedRef.current = true;
      if (pinnedAnnouncements.length === 1) {
        setCurrentPinnedIndex(0);
        try {
          tabPreferences.setItem('last_dashboard_pinned_id', String(pinnedAnnouncements[0].id));
        } catch {}
        return;
      }

      const lastId = tabPreferences.getItem('last_dashboard_pinned_id');
      const candidateIndices = pinnedAnnouncements
        .map((a, idx) => ({ id: a.id, idx }))
        .filter((item) => String(item.id) !== lastId);

      const chosenIdx =
        candidateIndices.length > 0
          ? candidateIndices[Math.floor(Math.random() * candidateIndices.length)].idx
          : Math.floor(Math.random() * pinnedAnnouncements.length);

      setCurrentPinnedIndex(chosenIdx);
      try {
        tabPreferences.setItem('last_dashboard_pinned_id', String(pinnedAnnouncements[chosenIdx].id));
      } catch {}
    } else {
      setCurrentPinnedIndex((prev) => (prev < pinnedAnnouncements.length ? prev : 0));
    }
  }, [pinnedAnnouncements]);

  // 悬停、键盘操作和阅读详情时保持当前公告。
  useEffect(() => {
    if (pinnedAnnouncements.length <= 1 || isPinnedBannerHovered || isPinnedBannerFocused || selectedNoticeForModal) return;
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;

    const timer = setInterval(() => {
      setCurrentPinnedIndex((prev) => {
        const next = (prev + 1) % pinnedAnnouncements.length;
        try {
          if (pinnedAnnouncements[next]) {
            tabPreferences.setItem('last_dashboard_pinned_id', String(pinnedAnnouncements[next].id));
          }
        } catch {}
        return next;
      });
    }, 8000);

    return () => clearInterval(timer);
  }, [pinnedAnnouncements, isPinnedBannerHovered, isPinnedBannerFocused, selectedNoticeForModal]);

  const pinnedAnnouncement = pinnedAnnouncements[currentPinnedIndex] || pinnedAnnouncements[0] || null;
  const noticeDate = selectedNoticeForModal && getAnnouncementDisplayTime(selectedNoticeForModal);
  const noticeIndex = pinnedAnnouncements.findIndex(item => item.id === selectedNoticeForModal?.id);
  const closeNotice = () => setSelectedNoticeForModal(null);

  // 检测当前置顶通知是否内容超出/显示不完整（超出1行标题或2行正文或含隐藏图片/特殊标签）
  useEffect(() => {
    if (!pinnedAnnouncement) {
      setIsNoticeTruncated(false);
      return;
    }

    const checkTruncation = () => {
      let truncated = false;
      if (noticeTitleRef.current) {
        if (noticeTitleRef.current.scrollWidth > noticeTitleRef.current.clientWidth + 1) {
          truncated = true;
        }
      }
      if (noticeContentRef.current) {
        if (noticeContentRef.current.scrollHeight > noticeContentRef.current.clientHeight + 1) {
          truncated = true;
        }
      }
      const contentHtml = getAnnouncementLabel(pinnedAnnouncement.content) || '';
      if (/<img|<table|<pre|<blockquote|<hr/i.test(contentHtml)) {
        truncated = true;
      }
      setIsNoticeTruncated(truncated);
    };

    const animId = requestAnimationFrame(checkTruncation);
    window.addEventListener('resize', checkTruncation);

    return () => {
      cancelAnimationFrame(animId);
      window.removeEventListener('resize', checkTruncation);
    };
  }, [pinnedAnnouncement, currentPinnedIndex, i18n.language]);
  const isAdmin = Boolean(basePath);
  const [quickRange, setQuickRange] = useState<Period>('today');
  const dayKey = statsCalendarNow().format('YYYY-MM-DD');
  const dateRange = useMemo(() => getDateRange(quickRange), [quickRange, dayKey]);
  const periodOptions = periods.map(value => ({ value, label: t('dashboard.' + value) }));
  const [statsFailed, setStatsFailed] = useState(false);
  const [liveFailed, setLiveFailed] = useState(false);
  const [chartRefresh, setChartRefresh] = useState(0);
  const [wallet, setWallet] = useState<AccountUsage | null>(null);
  const personal = !isAdmin;
  const balance = personal ? wallet?.available_balance ?? wallet?.balance : undefined;
  const showSetup = personal && needsSetup(stats, wallet);

  // 账务信息只随首次打开、切换账户和手动刷新读取，不加入吞吐量轮询。
  useEffect(() => {
    setWallet(null);
    if (!personal) return;
    let current = true;
    request.get<AccountUsage, AccountUsage>('/user/wallet')
      .then(value => { if (current) setWallet(value); })
      .catch(() => { /* 余额不可用时保留流水入口。 */ });
    return () => { current = false; };
  }, [personal, user?.id, user?.org_id, chartRefresh]);
  const period = t('dashboard.' + quickRange);
  const scopeLabel = isAdmin ? t('dashboard.scope_admin') : t('dashboard.scope_user');

  const statsSeq = useRef(0);
  const lastStatsAt = useRef(0);

  const fetchStats = async (force = false) => {
    const seq = ++statsSeq.current;
    try {
      const params: Record<string, string | boolean> = dashboardScope(basePath);
      Object.assign(params, toCalendarDateRangeParams(dateRange));
      if (force) params.refresh = true;
      const data = await request.get<DashboardStats, DashboardStats>('/dashboard', { params });
      if (seq !== statsSeq.current) return;
      setStats(data);
      setStatsFailed(false);
      lastStatsAt.current = Date.now();
      if (data.live_metrics) {
        liveSeq.current += 1;
        setLiveMetrics(data.live_metrics);
        setLiveFailed(false);
      } else {
        void fetchLiveMetrics();
      }
    } catch {
      if (seq !== statsSeq.current) return;
      setStats(null);
      setStatsFailed(true);
      void fetchLiveMetrics();
    }
  };

  const liveSeq = useRef(0);
  const liveLoading = useRef(false);
  const fetchLiveMetrics = async () => {
    if (document.hidden || liveLoading.current) return;
    liveLoading.current = true;
    const seq = ++liveSeq.current;
    try {
      const data = await request.get<LiveMetricsResponse, LiveMetricsResponse>('/metrics/live', { params: dashboardScope(basePath) });
      if (seq !== liveSeq.current) return;
      setLiveMetrics(data.metrics);
      setLiveFailed(false);
    } catch {
      // 实时吞吐不可用时，独立展示失败状态，不影响周期统计。
      if (seq !== liveSeq.current) return;
      setLiveMetrics(null);
      setLiveFailed(true);
    } finally {
      liveLoading.current = false;
    }
  };

  const handleManualRefresh = async () => {
    if (refreshing || loading) return;
    setRefreshing(true);
    setChartRefresh((count) => count + 1);
    try {
      await fetchStats(true);
    } finally {
      setRefreshing(false);
    }
  };

  useEffect(() => {
    let alive = true;
    setLoading(true);
    setStats(null);
    setStatsFailed(false);
    fetchStats(false).finally(() => {
      if (alive) {
        setLoading(false);
        setLiveMetricsReady(true);
      }
    });
    const timer = setInterval(() => {
      if (document.hidden) return;
      void fetchStats(true);
    }, 180000);
    const onVis = () => {
      if (document.hidden) return;
      if (lastStatsAt.current > 0 && Date.now() - lastStatsAt.current >= 180000) {
        void fetchStats(true);
      }
    };
    document.addEventListener('visibilitychange', onVis);
    return () => {
      alive = false;
      statsSeq.current += 1;
      clearInterval(timer);
      document.removeEventListener('visibilitychange', onVis);
    };
  }, [dateRange, basePath]);

  useEffect(() => {
    const timer = setInterval(fetchLiveMetrics, 5000);
    const onVis = () => {
      if (!document.hidden) fetchLiveMetrics();
    };
    document.addEventListener('visibilitychange', onVis);
    return () => {
      clearInterval(timer);
      document.removeEventListener('visibilitychange', onVis);
    };
  }, [basePath]);

  // 看板主数据与实时指标都结束后再通知布局弹公告，避免加载过程中反复闪屏
  useEffect(() => {
    if (loading || !liveMetricsReady) return;
    notifyConsolePageReady?.();
  }, [loading, liveMetricsReady, notifyConsolePageReady]);

  const format = consoleFormat(i18n.language);
  const count = (value?: number) => value == null ? '—' : format.number(value);
  const cost = (value: number) => currencySymbol + format.fixed(value, value >= 100 ? 2 : value >= 1 ? 4 : 6);
  const metrics = [
    {
      label: t('dashboard.period_requests', { period }),
      total: stats?.total_requests,
      today: stats?.today_requests,
      yesterday: stats?.yesterday_requests,
      format: count,
      note: t('dashboard.total_requests_desc'),
    },
    {
      label: t('dashboard.period_tokens', { period }),
      total: stats?.total_tokens,
      today: stats?.today_tokens,
      yesterday: stats?.yesterday_tokens,
      format: count,
      note: t('dashboard.tokens_total_scope'),
    },
    {
      label: t('dashboard.period_cost', { period }),
      total: stats?.total_cost,
      today: stats?.today_cost,
      yesterday: stats?.yesterday_cost,
      format: cost,
      note: t('dashboard.cost_desc'),
      exact: stats?.total_cost != null ? currencySymbol + format.fixed(stats.total_cost, 6) : undefined,
    },
  ];

  return (
    <div className="db-overview">
      {pinnedAnnouncement && (
        <aside
          className="db-notice"
          aria-label={t('dashboard.pinned_notice', '置顶通知')}
          onMouseEnter={() => setIsPinnedBannerHovered(true)}
          onMouseLeave={() => setIsPinnedBannerHovered(false)}
          onFocus={() => setIsPinnedBannerFocused(true)}
          onBlur={() => setIsPinnedBannerFocused(false)}
        >
          <Bell size={17} aria-hidden />
          <div
            className="db-notice-preview"
            data-truncated={isNoticeTruncated}
            onClick={() => { if (isNoticeTruncated) setSelectedNoticeForModal(pinnedAnnouncement); }}
          >
            <span ref={noticeTitleRef} className="db-ellipsis">{getAnnouncementLabel(pinnedAnnouncement.title)}</span>
            <div
              ref={noticeContentRef}
              className="quill-content compact-announcement"
              dangerouslySetInnerHTML={{ __html: getAnnouncementLabel(pinnedAnnouncement.content) }}
            />
          </div>
          {isNoticeTruncated && (
            <button type="button" className="db-notice-details" onClick={() => setSelectedNoticeForModal(pinnedAnnouncement)}>
              {t('dashboard.view_detail', '详情')}
            </button>
          )}
          {pinnedAnnouncements.length > 1 && (
            <div className="db-notice-pages">
              {pinnedAnnouncements.map((notice, index) => (
                <button
                  key={notice.id}
                  type="button"
                  aria-label={t('dashboard.pinned_switch', { index: index + 1 })}
                  aria-pressed={index === currentPinnedIndex}
                  onClick={() => {
                    setCurrentPinnedIndex(index);
                    try {
                      tabPreferences.setItem('last_dashboard_pinned_id', String(notice.id));
                    } catch {}
                  }}
                />
              ))}
            </div>
          )}
        </aside>
      )}

      <div className="db-toolbar">
        <div className="db-title">
          <h1>{t('dashboard.title')}</h1>
          <span>{scopeLabel}</span>
        </div>
        <div className="db-controls">
          {screens.xs && !i18n.language.startsWith('zh') ? (
            <Select<Period>
              value={quickRange}
              onChange={setQuickRange}
              aria-label={t('dashboard.title')}
              options={periodOptions}
              style={{ minWidth: 150 }}
            />
          ) : (
            <Segmented
              value={quickRange}
              onChange={setQuickRange}
              aria-label={t('dashboard.title')}
              options={periodOptions}
            />
          )}
          <AntTooltip title={t('dashboard.refresh_now')}>
            <button
              type="button"
              onClick={handleManualRefresh}
              disabled={refreshing || loading}
              aria-label={t('dashboard.refresh_now')}
              className="db-refresh"
            >
              <RefreshCw size={16} aria-hidden />
            </button>
          </AntTooltip>
        </div>
      </div>

      {statsFailed && (
        <div className="db-error" role="alert">
          {t('common.fetch_failed')}
          <Button size="small" loading={refreshing} onClick={handleManualRefresh}>{t('common.refresh')}</Button>
        </div>
      )}
      <section className="db-panel db-summary" aria-busy={loading || refreshing}>
        <dl className="db-metrics">
          {metrics.map(metric => (
            <div className="db-metric" key={metric.label}>
              <dt>{metric.label}</dt>
              <dd>
                <strong className="db-value" title={metric.exact} key={metric.total == null ? 'pending' : 'loaded'}>
                  {metric.total == null ? '—' : metric.format(metric.total)}
                </strong>
                {stats && (quickRange === 'today' && metric.today != null && metric.yesterday != null
                  ? <DayComparison current={metric.today} previous={metric.yesterday} format={metric.format} />
                  : <div className="db-detail">{metric.note}</div>
                )}
              </dd>
            </div>
          ))}
          <div className="db-metric">
            <dt title={t('dashboard.live_refresh')}>
              {t('dashboard.live_throughput')}
              {liveMetrics && <LiveTrace snapshot={liveMetrics} />}
            </dt>
            <dd>
              <strong className="db-value" title={t('dashboard.live_qps_tip')}>
                {liveMetrics?.qps == null ? '—' : format.number(Number(liveMetrics.qps.toFixed(2)))}
                <small>{t('dashboard.live_qps')}</small>
              </strong>
              {liveFailed && <div className="db-detail">{t('common.fetch_failed')}</div>}
              {liveMetrics && (
                <div className="db-detail">
                  <span title={t('dashboard.live_rpm_tip')}>{count(liveMetrics.rpm)} {t('dashboard.live_rpm')}</span>
                  <span title={t('dashboard.live_tpm_tip')}>{count(liveMetrics.tpm)} {t('dashboard.live_tpm')}</span>
                </div>
              )}
            </dd>
          </div>
        </dl>
        <div className="db-meta">
          {stats && (
            <Link to={basePath + '/apikeys'}>
              {t('dashboard.today')} · {t('dashboard.active_tokens')}
              <b>{count(stats.today_active_tokens)} / {count(stats.total_api_tokens)}</b>
              <ArrowRight size={13} aria-hidden />
            </Link>
          )}
          {liveMetrics && (
            <Link to={basePath + '/task-logs'} title={t('dashboard.live_task_tip')}>
              {t('dashboard.live_pending_tasks')} <b>{count(liveMetrics.pending_tasks ?? liveMetrics.task)}</b>
              <ArrowRight size={13} aria-hidden />
            </Link>
          )}
          {personal && (
            <Link to="/wallet?tab=ledger">
              {amount(balance) == null ? t('menu.wallet_ledger') : (
                <>{wallet?.available_balance != null ? currencyCopy(i18n.language).available : t('wallet.balance')} <b>{money.format(balance, walletPlaces(balance))}</b></>
              )}
              <ArrowRight size={13} aria-hidden />
            </Link>
          )}
          <span>{t('dashboard.auto_refresh')}</span>
        </div>
      </section>

      <UsageAreaChart
        key={dayKey}
        basePath={basePath}
        refresh={chartRefresh}
        setup={showSetup ? {
          hasKey: Boolean(stats?.total_api_tokens),
          needsBinding: shouldBlockTokenCreate(settings?.registration, user),
        } : null}
      />
      {!statsFailed && !showSetup && (
        <ActivityPanels
          stats={stats}
          basePath={basePath}
          currencySymbol={currencySymbol}
          isAdmin={isAdmin}
          dateRange={dateRange}
        />
      )}

      <Modal
        open={!!selectedNoticeForModal}
        onCancel={closeNotice}
        width={640}
        centered
        title={selectedNoticeForModal && (
          <div className="db-notice-title">
            <small>
              {t('dashboard.pinned_notice', '置顶通知')}
              {noticeDate && <time dateTime={noticeDate}>{format.timestamp(noticeDate, false)}</time>}
            </small>
            {getAnnouncementLabel(selectedNoticeForModal.title)}
          </div>
        )}
        footer={(
          <div className="db-notice-footer">
            {noticeIndex >= 0 && pinnedAnnouncements.length > 1 && (
              <>
                <span>{noticeIndex + 1} / {pinnedAnnouncements.length}</span>
                <Button
                  disabled={noticeIndex === 0}
                  onClick={() => setSelectedNoticeForModal(pinnedAnnouncements[noticeIndex - 1])}
                >
                  {t('common.prev', '上一条')}
                </Button>
                <Button
                  disabled={noticeIndex === pinnedAnnouncements.length - 1}
                  onClick={() => setSelectedNoticeForModal(pinnedAnnouncements[noticeIndex + 1])}
                >
                  {t('common.next', '下一条')}
                </Button>
              </>
            )}
            <Button type="primary" onClick={closeNotice}>{t('common.close', '关闭')}</Button>
          </div>
        )}
      >
        {selectedNoticeForModal && (
          <div
            key={selectedNoticeForModal.id}
            className="db-notice-body custom-scrollbar quill-content"
            dangerouslySetInnerHTML={{ __html: getAnnouncementLabel(selectedNoticeForModal.content) }}
          />
        )}
      </Modal>
    </div>
  );
};

export default Dashboard;
