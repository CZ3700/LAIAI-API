/** 管理端模型本地搜索字段（名称 / ID / MID / 别名 / 备注 / 原始ID / GMID） */
export type ModelKeywordFields = {
  name?: string | null;
  model_id?: string | null;
  mid?: string | null;
  model_id_alias?: string | null;
  remark?: string | null;
  original_id?: string | null;
  gmid?: string | null;
};

/** 根据模型原始 ID 生成 6 位模型组 GMID（以 5 开头） */
export function getModelGmid(originalId?: string | null): string {
  const raw = (originalId || '').trim();
  if (!raw) return '';
  let hash = 0;
  for (let i = 0; i < raw.length; i++) {
    hash = (hash << 5) - hash + raw.charCodeAt(i);
    hash |= 0;
  }
  const suffix = (Math.abs(hash) % 100000).toString().padStart(5, '0');
  return `5${suffix}`;
}

/** 规整 GMID 搜索词：支持 572470 / GMID-572470 / GMID: 572470 */
export function normalizeGmidQuery(keyword: string): string {
  const cleaned = keyword.trim().toLowerCase().replace(/^gmid[\s:：-]*/i, '').trim();
  return /^5\d{5}$/.test(cleaned) ? cleaned : '';
}

/** 空关键词视为全匹配；比较不区分大小写 */
export function modelMatchesKeyword(m: ModelKeywordFields, keyword: string): boolean {
  const kw = keyword.trim().toLowerCase();
  if (!kw) return true;
  if (
    (m.name || '').toLowerCase().includes(kw) ||
    (m.model_id || '').toLowerCase().includes(kw) ||
    (m.mid || '').toLowerCase().includes(kw) ||
    (m.model_id_alias || '').toLowerCase().includes(kw) ||
    (m.remark || '').toLowerCase().includes(kw) ||
    (m.original_id || '').toLowerCase().includes(kw)
  ) {
    return true;
  }
  const itemGmid = m.gmid || getModelGmid(m.original_id || '');
  if (!itemGmid) return false;
  const normGmid = normalizeGmidQuery(keyword);
  if (normGmid) return itemGmid === normGmid;
  const gmidLike = kw.replace(/^gmid[\s:：-]*/i, '').trim();
  return gmidLike.length >= 4 && /^\d+$/.test(gmidLike) && itemGmid.includes(gmidLike);
}
