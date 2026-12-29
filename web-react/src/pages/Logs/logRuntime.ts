// v1ExportLogs and v1ExportTaskLogs each return at most 5,000 rows.
export const LOG_EXPORT_LIMIT = 5_000;

// v1ExportLogs writes a fixed CSV header in this order.
export const LOG_EXPORT_FIELDS = [
  { key: 'time', labelKey: 'logs.time', unit: 'UTC' },
  { key: 'log_id', labelKey: 'logs.log_id' },
  { key: 'model', labelKey: 'logs.model' },
  { key: 'status_code', labelKey: 'ui_logs.status_code' },
  { key: 'latency_ms', labelKey: 'ui_logs.latency_ms' },
  { key: 'prompt_tokens', labelKey: 'logs.total_prompt_tokens' },
  { key: 'completion_tokens', labelKey: 'logs.total_completion_tokens' },
  { key: 'cost_usd', labelKey: 'task_logs.cost', unit: 'USD' },
];

// Snapshot the successful list request. Export should not use a partially
// edited search field or silently switch from archived to current logs.
export function exportQuery(params: Record<string, unknown>) {
  const { page, per_page, known_total, ...filters } = params;
  return filters;
}

interface TaskStatusFields {
  task_id?: string | null;
  status?: string;
  status_code: number;
  response_content?: string | null;
  billing_failed?: boolean;
  billing_frozen?: boolean;
  billing_present?: boolean;
  billing_detail?: string | null;
}

export function getAsyncFinalStatus(r: TaskStatusFields): 'pending' | 'succeeded' | 'failed' | 'cancelled' {
  if (r.status === 'cancelled' || r.status === 'canceled') return 'cancelled';
  if (!r.task_id) {
    if (r.status_code === 0) return 'pending';
    if (r.status_code >= 200 && r.status_code < 400) return 'succeeded';
    return 'failed';
  }

  // 1. 优先从最新的响应结果中解析状态
  if (r.response_content) {
    try {
      const v = JSON.parse(r.response_content);
      const status = v.status || v.data?.status || v.data?.task_status
        || v.output?.status || v.output?.task_status;
      if (status === 'cancelled' || status === 'canceled') return 'cancelled';
      if (status === 'succeeded' || status === 'succeed' || status === 'SUCCESS' || status === 'completed') return 'succeeded';
      if (status === 'failed' || status === 'FAILED') return 'failed';
      // 上游仍在跑：勿被下方「有计费明细且未冻结 → 成功」误判（如渠道测试轮询中）
      const s = String(status || '').toLowerCase();
      if (
        s === 'pending' || s === 'running' || s === 'processing' || s === 'queued'
        || s === 'submitted' || s === 'in_progress' || s === 'in-progress'
      ) {
        return 'pending';
      }
    } catch { /* ignore */ }
  }

  // 2. 列表标记优先；billing_detail 仅兼容旧缓存/展开合并
  if (r.billing_failed || r.status_code >= 400) return 'failed';
  if (r.billing_frozen || r.status_code === 0) return 'pending';
  if (r.billing_present) return 'succeeded';
  if (r.billing_detail) {
    if (r.billing_detail.includes('失败')) return 'failed';
    if (r.billing_detail.includes('冻结')) return 'pending';
    return 'succeeded';
  }

  return 'pending';
}
