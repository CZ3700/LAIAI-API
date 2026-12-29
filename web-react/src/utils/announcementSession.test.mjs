import test from 'node:test';
import assert from 'node:assert/strict';
import { activeAnnouncements, noticeKey, readNotices, unreadNotices } from './announcementSession.ts';

const notice = { id: 402, title: 'One', is_active: 1, is_popup: 1, updated_at: '2026-12-29T00:00:23Z' };
const bulletin = { ...notice, id: 403, is_popup: 0, is_pinned: 1 };
test('public API envelope and bootstrap arrays produce active, unique notices', () => {
  const items = [notice, bulletin, notice, { ...notice, id: 400, is_active: 0 }, null];
  assert.deepEqual(activeAnnouncements(items), [notice, bulletin]);
  assert.deepEqual(activeAnnouncements({ data: items }), [notice, bulletin]);
  assert.deepEqual(activeAnnouncements({ data: {} }), []);
});

test('reading a pop-up leaves non-popup notices unread and refresh never reopens the same version', () => {
  const first = unreadNotices([notice, bulletin], []);
  assert.deepEqual(first.popup, [notice]);
  assert.equal(first.unread.length, 2);
  const read = readNotices(JSON.stringify(first.popup.map(noticeKey)));
  const next = unreadNotices([notice, bulletin], read);
  assert.equal(next.popup.length, 0);
  assert.deepEqual(next.unread, [bulletin]);
  const change = { ...notice, updated_at: '2026-12-29T00:01:00Z' };
  assert.deepEqual(unreadNotices([change], read).popup, [change]);
  assert.deepEqual(readNotices('invalid'), []);
  assert.deepEqual(readNotices('{"id":3}'), []);
});
