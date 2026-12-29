import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import {
  notificationEvents, readNotificationSettings, notificationFields, notificationPayload,
  notificationIssue, confirmNotificationSave,
} from './notificationSettings.ts';

const fresh = { email_enabled: false, webhook_url: '', webhook_configured: false, events: [] };
const current = {
  email_enabled: true, webhook_url: 'https://hooks.example.test/events',
  webhook_configured: true, events: ['task.completed', 'balance.low'],
};

test('organization notification route and event choices match the active Go handlers', () => {
  const source = path => readFileSync(new URL('../../../../core/internal/' + path, import.meta.url), 'utf8');
  const routes = source('server/server.go');
  assert.match(routes, /org\.GET\("\/org\/notify-settings", s\.getNotifySettings\)/);
  assert.match(routes, /org\.PUT\("\/org\/notify-settings", s\.putNotifySettings\)/);
  const dispatcher = source('notify/notify.go');
  for (const event of notificationEvents) assert.ok(dispatcher.includes('"' + event + '"'));
  assert.deepEqual(notificationEvents, ['task.completed', 'task.failed', 'balance.low']);
  assert.match(source('server/notify.go'), /identity\.CanManageMembers\(m\.Role\)/);
});

test('loading accepts the actual empty configuration but rejects partial responses and never echoes credentials', () => {
  assert.deepEqual(readNotificationSettings(fresh), fresh);
  assert.deepEqual(readNotificationSettings({ ...current, webhook_secret: 'not-returned' }), current);
  assert.deepEqual(notificationFields(current), {
    email_enabled: true, events: current.events, webhook_url: current.webhook_url, webhook_secret: '',
  });
  for (const invalid of [null, {}, { ...fresh, events: null }, { ...fresh, email_enabled: 'false' }]) {
    assert.throws(() => readNotificationSettings(invalid));
  }
});

test('unchanged secrets are omitted, events deduplicated and balance threshold stays independent', () => {
  const draft = { ...notificationFields(current), events: ['task.failed', 'balance.low', 'task.failed'] };
  const payload = notificationPayload(draft, current);
  assert.deepEqual(payload, {
    email_enabled: true, events: ['task.failed', 'balance.low'], webhook_url: current.webhook_url,
  });
  assert.equal('low_balance_alert_usd' in payload, false);
  assert.equal('webhook_configured' in payload, false);
  assert.equal('recipients' in payload, false);
  assert.throws(() => notificationPayload({ ...draft, events: ['unknown'] }, current));
});

test('an HTTPS webhook requires an existing or a newly supplied signing secret', () => {
  const values = { ...notificationFields(fresh), webhook_url: 'https://hooks.example.test/events' };
  assert.equal(notificationIssue(values, fresh), 'secretRequired');
  assert.throws(() => notificationPayload(values, fresh));
  for (const url of ['invalid', 'http://example.test/hook', 'https://user@example.test/path']) {
    assert.equal(notificationIssue({ ...values, webhook_url: url }, current), 'invalidWebhook');
  }
  assert.equal(notificationIssue(values, current), null);
  const order = notificationPayload({ ...values, webhook_secret: ' input value ' }, fresh);
  assert.equal(order.webhook_secret, ' input value ');
});

test('clearing the URL clears the stored secret on the server and never sends stale secret input', () => {
  const payload = notificationPayload({
    ...notificationFields(current), webhook_url: '  ', webhook_secret: 'stale', events: [], email_enabled: false,
  }, current);
  assert.deepEqual(payload, { email_enabled: false, events: [], webhook_url: '' });
  assert.deepEqual(confirmNotificationSave(fresh, payload), fresh);
  assert.throws(() => confirmNotificationSave(current, payload));
});

test('a save must return the expected channels and events before the form can report success', () => {
  const payload = notificationPayload(notificationFields(current), current);
  assert.deepEqual(confirmNotificationSave(current, payload), current);
  assert.throws(() => confirmNotificationSave({ ...current, events: ['balance.low'] }, payload));
  assert.throws(() => confirmNotificationSave({ ...current, webhook_configured: false }, payload));
});
