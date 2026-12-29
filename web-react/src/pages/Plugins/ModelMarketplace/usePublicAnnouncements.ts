import { useEffect, useState } from 'react';
import i18n from 'i18next';
import useAuthStore from '../../../store/auth';
import useSettingsStore from '../../../store/settings';
import type { Announcement } from '../../../types';
import { getAnnouncementLabel, sortAnnouncements } from '../../../utils/announcement';
import { coalesceAsync } from '../../../utils/coalesceAsync';
import { maybeShowBrowserPush, parseNotificationPreferences, shouldShowWebNotifications } from '../../../utils/notificationPrefs';
import request from '../../../utils/request';

function firstPushThisSession(id: number) {
  const key = `notif_push_seen_${id}`;
  try {
    if (sessionStorage.getItem(key)) return false;
    sessionStorage.setItem(key, '1');
    return true;
  } catch {
    return false;
  }
}

export function usePublicAnnouncements() {
  const preferences = useAuthStore(state => state.user?.notification_preferences);
  const site = useSettingsStore(state => state.settings?.notification);
  const [announcements, setAnnouncements] = useState<Announcement[]>([]);
  const [open, setOpen] = useState(false);
  const [readIds, setReadIds] = useState(() => new Set<number>());

  useEffect(() => {
    const prefs = parseNotificationPreferences(preferences, site?.low_balance_threshold);
    if (!shouldShowWebNotifications(prefs, site)) {
      setAnnouncements([]);
      setOpen(false);
      return;
    }

    let active = true;
    const path = '/announcements/public';
    const options = { timeout: 15000, skipErrorHandler: true };
    coalesceAsync(path, () => request.get<unknown, { data: Announcement[] }>(path, options))
      .then(({ data }) => {
        if (!active) return;
        const sorted = Array.isArray(data) ? sortAnnouncements(data) : [];
        setAnnouncements(sorted);
        const first = sorted[0];
        if (first && prefs.push_notification && site?.push_notification_enabled !== false && firstPushThisSession(first.id)) {
          const title = getAnnouncementLabel(first.title) || i18n.t('header.notifications', 'Notification');
          const body = getAnnouncementLabel(first.content).replace(/<[^>]+>/g, '').slice(0, 120);
          maybeShowBrowserPush(title, body, prefs, site);
        }
      })
      .catch(() => { if (active) setAnnouncements([]); });
    return () => { active = false; };
  }, [preferences, site]);

  const onOpenChange = (visible: boolean) => {
    setOpen(visible);
    if (visible) setReadIds(new Set(announcements.map(item => item.id)));
  };
  const unreadCount = announcements.filter(item => !readIds.has(item.id)).length;
  return { announcements, unreadCount, announcementsDrawerVisible: open, setAnnouncementsDrawerVisible: onOpenChange };
}
