import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Badge, Drawer, Empty, Modal, Tooltip } from 'antd';
import { Bell } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import type { Announcement } from '../types';
import { getAnnouncementLabel, getAnnouncementDisplayTime } from '../utils/announcement';
import { noticeKey, readNotices, unreadNotices } from '../utils/announcementSession';
import { tabPreferences } from '../utils/preferences';
import { noticeSessionKey } from '../store/auth';
import { consoleFormat } from '../layouts/consoleFormat';

function Notices({ items }: { items: Announcement[] }) {
  const { t, i18n } = useTranslation();
  const format = consoleFormat(i18n.language);
  if (!items.length) return <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('common.no_announcements')} />;
  return <div className="console-notices">
    {items.map((item) => {
      const timestamp = getAnnouncementDisplayTime(item);
      return (
        <article key={noticeKey(item)}>
          <div>
            {item.is_pinned === 1 && <strong>{t('menu.pinned')}</strong>}
            <time dateTime={timestamp}>{format.timestamp(timestamp)}</time>
          </div>
          <h3>{getAnnouncementLabel(item.title)}</h3>
          <div className="quill-content" dangerouslySetInnerHTML={{ __html: getAnnouncementLabel(item.content) }} />
        </article>
      );
    })}
  </div>;
}

type Props = { account: string; announcements: Announcement[]; overview: boolean };

export default function AnnouncementCenter({ account, announcements, overview }: Props) {
  const { t } = useTranslation();
  const storageKey = noticeSessionKey(account);
  const [read, setRead] = useState(() => readNotices(tabPreferences.getItem(storageKey)));
  const [open, setOpen] = useState(false);
  const [showPopup, setShowPopup] = useState(false);
  const [visible, setVisible] = useState<Announcement[]>([]);
  const { popup, unread } = useMemo(() => unreadNotices(announcements, read), [announcements, read]);

  const markRead = useCallback((items: Announcement[]) => {
    const seen = new Set([...read, ...items.map(noticeKey)]);
    const current = announcements.map(noticeKey).filter((id) => seen.has(id));
    tabPreferences.setItem(storageKey, JSON.stringify(current));
    setRead(current);
  }, [announcements, read, storageKey]);

  useEffect(() => {
    if (!overview) {
      setShowPopup(false);
    } else if (account && !open && popup.length && !visible.length &&
      !document.querySelector('[role="dialog"]:not([aria-hidden="true"])')) {
      setVisible(popup);
      setShowPopup(true);
      markRead(popup);
    }
  }, [account, overview, popup, markRead, open, visible.length]);

  useEffect(() => {
    if (open && unread.length) markRead(unread);
  }, [open, unread, markRead]);

  const title = t('menu.announcements');
  return <>
    <Tooltip title={title}>
      <button type="button" className="console-icon" aria-label={title} onClick={() => setOpen(true)}>
        <Badge count={unread.length} size="small" color="var(--ui-accent)" offset={[1, -1]}>
          <Bell />
        </Badge>
      </button>
    </Tooltip>
    <Drawer title={title} className="console-detail-drawer" open={open} size={420}
      styles={{ wrapper: { maxWidth: '100vw' } }} onClose={() => setOpen(false)} destroyOnHidden>
      <Notices items={announcements} />
    </Drawer>
    <Modal title={title} open={showPopup && overview} onCancel={() => setShowPopup(false)}
      afterClose={() => setVisible([])}
      centered footer={null} width={510} destroyOnHidden styles={{ body: { maxHeight: '62dvh', overflow: 'auto' } }}>
      <Notices items={visible} />
    </Modal>
  </>;
}
