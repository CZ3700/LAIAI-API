import { ModelLink } from '../Shared/ConsoleFlow';
import { Spin, Tooltip } from 'antd';
import type { Dayjs } from 'dayjs';
import { consoleFormat } from '../../layouts/consoleFormat';
import { formatApiDateTime } from '../../utils/timedisplay';
import { ArrowRight, UserRound } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import type { DashboardStats, RequestLog } from '../../types';
import { statsCalendarNow } from '../../utils/dateRangeParams';
import { ProviderBrandMark } from '../Portal/ProviderBrandIcons';

interface ActivityProps {
  stats: DashboardStats | null;
  currencySymbol: string;
  basePath: string;
  isAdmin: boolean;
  dateRange: [Dayjs, Dayjs];
}

function endpointLabel(endpoint: string) {
  if (!endpoint) return '';
  const path = endpoint.toLowerCase();
  if (path.includes('/chat/completions')) return 'chat';
  if (path.includes('/completions')) return 'completion';
  if (path.includes('/embeddings')) return 'embed';
  if (path.includes('/image')) return 'image';
  if (path.includes('/audio') || path.includes('/voice')) return 'audio';
  if (path.includes('/video')) return 'video';
  if (path.includes('/models')) return 'models';
  return endpoint.split('/').filter(Boolean).at(-1)?.slice(0, 10);
}

function RequestRow({ log, isAdmin, currencySymbol }: Pick<ActivityProps, 'isAdmin' | 'currencySymbol'> & {
  log: RequestLog;
}) {
  const { t, i18n } = useTranslation();
  const format = consoleFormat(i18n.language);
  const displayName = log.user_nickname || log.user_uid || log.user_id;
  const time = formatApiDateTime(log.created_at);
  const date = time.slice(0, 10);
  const success = log.status_code >= 200 && log.status_code < 300;
  const latency = log.latency_ms;
  // 概览使用精简的日志响应。缺少用量信息时不展示 Token 项。
  const hasTokens = log.prompt_tokens != null && log.completion_tokens != null;
  const tokenTip = hasTokens && t('dashboard.tokens_tip', {
    prompt: format.number(log.prompt_tokens),
    completion: format.number(log.completion_tokens),
  }) + (log.cached_tokens ? ' · ' + t('dashboard.tokens_cache', { count: format.number(log.cached_tokens) }) : '');

  return (
    <li className="db-request">
      <span className="db-status" data-success={success}>{log.status_code}</span>
      <div className="db-request-model">
        <strong className="db-ellipsis" title={log.model}>{log.model}</strong>
        <div className="db-detail">
          <span>{endpointLabel(log.endpoint)}</span>
          {isAdmin && displayName && (
            <span className="db-ellipsis"><UserRound size={11} aria-hidden /> {displayName}</span>
          )}
        </div>
      </div>
      <div className="db-request-bill">
        <strong>{log.cost != null ? currencySymbol + format.fixed(log.cost, 6) : '—'}</strong>
        <div className="db-detail">
          {hasTokens && (
            <Tooltip title={tokenTip}>
              <span>{format.number(log.prompt_tokens)} / {format.number(log.completion_tokens)}</span>
            </Tooltip>
          )}
          {latency > 0 && (
            <Tooltip title={t('dashboard.latency_tip', { ms: latency })}>
              <span>{latency < 1000 ? latency + 'ms' : format.fixed(latency / 1000, 2) + 's'}</span>
            </Tooltip>
          )}
        </div>
      </div>
      <time dateTime={log.created_at} title={format.date(date, true) + time.slice(10)}>
        {time.slice(11, 19)}
        <span className="db-detail">{format.date(date)}</span>
      </time>
    </li>
  );
}

export function ActivityPanels({ stats, basePath, currencySymbol, isAdmin, dateRange }: ActivityProps) {
  const { t, i18n } = useTranslation();
  const format = consoleFormat(i18n.language);
  const logs = stats?.recent_logs ?? [];
  const models = stats?.model_stats ?? [];
  const totalCost = stats?.total_cost ?? 0;
  const today = statsCalendarNow().format('YYYY-MM-DD');
  const [start, end] = dateRange.map(date => format.date(date.format('YYYY-MM-DD')));
  const empty = <div className="db-empty">{stats ? t('dashboard.no_data') : <Spin />}</div>;

  return (
    <div className="db-activity">
      <section className="db-panel">
        <header className="db-panel-head">
          <div>
            <h2>{t('dashboard.recent_activity')}</h2>
            {stats && <span>{t('dashboard.recent_logs_count', { count: logs.length })}</span>}
          </div>
          <Link to={basePath + '/logs'}>{t('dashboard.all_logs')} <ArrowRight size={14} aria-hidden /></Link>
        </header>
        {logs.length ? (
          <ul className="db-rows">
            {logs.map(log => (
              <RequestRow key={log.id} log={log} isAdmin={isAdmin} currencySymbol={currencySymbol} />
            ))}
          </ul>
        ) : empty}
      </section>

      <section className="db-panel">
        <header className="db-panel-head">
          <div>
            <h2>{t('dashboard.model_distribution')}</h2>
            {stats && (
              <span>
                {start === end ? start : start + ' – ' + end}
                {' · '}{t('dashboard.model_count', { count: models.length })}
              </span>
            )}
          </div>
          {basePath
            ? <Link to={basePath + '/task-logs'}>{t('menu.task_logs')} <ArrowRight size={14} aria-hidden /></Link>
            : <ModelLink />}
        </header>
        {models.length ? (
          <ol className="db-rows">
            {models.map((item, index) => {
              const recentDays = item.last_three_days?.filter(day => day.date !== today).reverse() ?? [];
              // 后端最多返回 15 个模型，分母用所选周期的总成本。
              const share = totalCost > 0 ? item.total_cost / totalCost * 100 : 0;
              return (
                <li key={item.model} className="db-model">
                  <div className="db-model-summary">
                    <span className="db-rank">{String(index + 1).padStart(2, '0')}</span>
                    <ProviderBrandMark hint={item.model} size={17} />
                    {item.model && !basePath
                      ? <ModelLink model={item.model} />
                      : <strong className="db-ellipsis" title={item.model}>{item.model || '—'}</strong>}
                    <strong>{currencySymbol}{format.fixed(item.total_cost, 6)}</strong>
                  </div>
                  <div className="db-bar">
                    <span style={{ width: Math.min(100, Math.max(0, share)) + '%' }} />
                  </div>
                  <div className="db-detail">
                    <span>{format.fixed(share, 1)}%</span>
                    <span>{t('dashboard.count_times', { count: item.count })}</span>
                    {item.total_tokens > 0 && <span>{format.number(item.total_tokens)} {t('dashboard.token_count_unit')}</span>}
                  </div>
                  {recentDays.length > 0 && (
                    <div className="db-detail">
                      {recentDays.map(day => (
                        <span key={day.date}>
                          {format.date(day.date)} · {currencySymbol}{format.fixed(day.total_cost, 6)} ({format.number(day.count)})
                        </span>
                      ))}
                    </div>
                  )}
                </li>
              );
            })}
          </ol>
        ) : empty}
      </section>
    </div>
  );
}
