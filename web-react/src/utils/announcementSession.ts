import type { Announcement } from '../types';

export function activeAnnouncements(payload: unknown): Announcement[] {
  const items = Array.isArray(payload) ? payload : (payload as { data?: unknown })?.data;
  if (!Array.isArray(items)) return [];
  const ids = new Set<number>();
  return items.filter((item) => {
    if (!item?.id || item.is_active !== 1 || ids.has(item.id)) return false;
    ids.add(item.id);
    return true;
  });
}

export function noticeKey(item: Announcement) {
  return `${item.id}:${item.updated_at || item.created_at || ''}`;
}

export function readNotices(raw: string | null): string[] {
  try {
    const ids = raw && JSON.parse(raw);
    return Array.isArray(ids) ? ids.filter((id) => typeof id === 'string') : [];
  } catch {
    return [];
  }
}

export function unreadNotices(items: Announcement[], read: string[]) {
  const keys = new Set(read);
  const unread = items.filter((item) => !keys.has(noticeKey(item)));
  return { unread, popup: unread.filter((item) => item.is_active === 1 && item.is_popup === 1) };
}
