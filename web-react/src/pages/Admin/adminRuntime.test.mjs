import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import {
  buildSettingsPatch,
  extractSettings,
  isChannelConfigValid,
  isValidCnyRate,
  oauthRedirectUri,
  parseChannelConfig,
  settingsUpdated,
} from './adminRuntime.ts';

test('native admin settings only carry selected flat string fields and never write an unchanged secret', () => {
  const fields = ['smtp_host', 'smtp_port', 'smtp_password', 'smtp_ssl'];
  const server = { settings: { smtp_host: 'mail.example.org', smtp_port: '465', smtp_password: '******', smtp_ssl: 'true', unrelated: 'value' } };
  assert.deepEqual(extractSettings(server, fields), {
    smtp_host: 'mail.example.org', smtp_port: '465', smtp_password: '', smtp_ssl: 'true',
  });
  assert.deepEqual(buildSettingsPatch({
    smtp_host: ' mail.example.org ', smtp_port: 587, smtp_ssl: false, smtp_password: '', unrelated: 'ignore',
  }, fields), { smtp_host: 'mail.example.org', smtp_port: '587', smtp_ssl: 'false' });
  assert.throws(() => extractSettings({ smtp_host: 'mail.example.org' }, fields));
  assert.throws(() => extractSettings({ settings: {} }, fields));
  assert.equal(settingsUpdated({ updated: 3 }, { smtp_port: '465', smtp_ssl: 'true', smtp_host: 'mail.example.org' }), true);
  assert.equal(settingsUpdated({ ok: true }, { smtp_port: '465' }), false);
  assert.equal(settingsUpdated({ updated: 0 }, { smtp_port: '465' }), false);
});

test('OAuth uses the native callback and flat provider fields, with blank IDs able to disable a provider', () => {
  assert.equal(oauthRedirectUri('gateway.example.org:8443', 'github'), 'https://gateway.example.org:8443/api/auth/oauth/github/callback');
  assert.deepEqual(buildSettingsPatch({
    google_client_id: '', google_client_secret: '', other: 2,
  }, ['google_client_id', 'google_client_secret']), { google_client_id: '' });
  assert.deepEqual(buildSettingsPatch({ google_client_secret: 'new value' }, ['google_client_secret']), { google_client_secret: 'new value' });
});

test('USD/CNY rate and rollout match the Go settings contract, with no automatic quotes', () => {
  for (const v of ['', '0.01', '7.12345678', '100']) assert.equal(isValidCnyRate(v), true, v);
  for (const v of ['1e1', '0.001', '0', '100.01', '7.123456789', 'abc', '07.1']) assert.equal(isValidCnyRate(v), false, v);
  assert.deepEqual(buildSettingsPatch({
    currency_display_enabled: true, currency_display_percent: 0, cny_per_usd: '7.23456789',
  }, ['currency_display_enabled', 'currency_display_percent', 'cny_per_usd']), {
    currency_display_enabled: 'true', currency_display_percent: '0', cny_per_usd: '7.23456789',
  });
});

test('a 200 response can fail payment configuration checks, and channel configuration is a string map', () => {
  for (const value of [null, {}, { ok: false, message: 'missing required config fields' }, { ok: 'true' }, { success: true }]) {
    assert.equal(isChannelConfigValid(value), false);
  }
  assert.equal(isChannelConfigValid({ ok: true, message: 'config valid' }), true);
  assert.equal(parseChannelConfig('  '), undefined);
  assert.deepEqual(parseChannelConfig('{"pid":"abc"}'), { pid: 'abc' });
  for (const input of ['null', '1', '[]', '{}', '{"pid":1}', '{"nested":{}}', 'not JSON']) {
    assert.throws(() => parseChannelConfig(input), input);
  }
});

test('live admin pages avoid unimplemented operations and the alternate UI-only payment store', () => {
  for (const file of ['PaymentSettings', 'FinanceOpsPages', 'EmailNotification', 'MessageNotification', 'SmsNotification', 'OAuthSettings', 'Settings', 'CurrencySettingsTab']) {
    const src = readFileSync(new URL('./' + file + '.tsx', import.meta.url), 'utf8');
    assert.doesNotMatch(src, /settings\/(?:database\/initialize|currency\/fx|email\/test|sms\/test)|payment_channels_ui|invoice_enabled|google_oauth|wechat_oauth/, file);
  }
});

test('site settings avoid changing unrelated fields and unimplemented control paths', () => {
  const src = readFileSync(new URL('./Settings.tsx', import.meta.url), 'utf8');
  assert.doesNotMatch(src, /ip_whitelist_enabled|menu_config|inflight_limits|enable_mobile_login|enable_wechat_login|\/settings\/database\/initialize|tokensapi/);
  assert.match(src, /email_verification_enabled/);
  assert.match(src, /model_rate_limit_rpm/);
  assert.match(src, /isSuperAdminUser/);
});

test('announcement editor only offers the fields accepted by the Go handler', () => {
  const src = readFileSync(new URL('./Marketing/Announcements.tsx', import.meta.url), 'utf8');
  assert.doesNotMatch(src, /notification\/test|active_expires_at|pin_expires_at|target_modules|playground_banner|portal_banner/);
  assert.match(src, /is_active/);
  assert.match(src, /is_pinned/);
  assert.match(src, /sort_order/);
});

test('announcement payload preserves rich HTML and translates only allowed display options', async () => {
  const { announcementPayload } = await import('./adminRuntime.ts');
  const form = {
    title: ' update ', content: '<p><strong>R&amp;D</strong></p>', is_active: true,
    is_pinned: false, is_popup: true, sort_order: -3, obsoleteFlag: 1,
  };
  assert.deepEqual(announcementPayload(form), {
    title: 'update', content: form.content, is_active: 1, is_pinned: 0, is_popup: 1, sort_order: -3,
  });
  assert.throws(() => announcementPayload({ ...form, title: '   ' }));
  assert.throws(() => announcementPayload({ ...form, content: '<p><br></p>' }));
  assert.throws(() => announcementPayload({ ...form, sort_order: 1.2 }));
});

test('unchanged settings are omitted and rollout IDs match the positive uint64 contract', async () => {
  const { isValidCurrencyIds } = await import('./adminRuntime.ts');
  assert.deepEqual(buildSettingsPatch({ a: 'same', b: '  ', c: 'changed' }, ['a', 'b', 'c'],
    { a: 'same', b: 'value', c: 'old' }), { b: '', c: 'changed' });
  assert.equal(isValidCurrencyIds(' 1, 18446744073709551615 '), true);
  assert.equal(isValidCurrencyIds(''), true);
  for (const value of ['0', '01', '12,', '1.1', '18446744073709551616', '1,'.repeat(2100) + '1']) {
    assert.equal(isValidCurrencyIds(value), false);
  }
});

test('payment channels offer protocol-specific string keys and confirm server receipts', async () => {
  const { paymentConfigExample, samePaymentChannel } = await import('./adminRuntime.ts');
  assert.deepEqual(JSON.parse(paymentConfigExample('epay')), { pid: '', key: '', api_url: '' });
  assert.deepEqual(JSON.parse(paymentConfigExample('paypal')), { client_id: '', client_secret: '', webhook_id: '' });
  assert.deepEqual(Object.keys(JSON.parse(paymentConfigExample('stripe'))), ['secret_key', 'webhook_secret']);
  assert.equal(samePaymentChannel({ code: 'native', id: 5 }, 'native', 5), true);
  assert.equal(samePaymentChannel({ code: 'native', id: 5 }, 'native', 4), false);
  assert.equal(samePaymentChannel({ code: 'native', id: 5 }, 'other'), false);
  assert.equal(samePaymentChannel({ code: 'native', id: 5 }, 'native'), true);
});

test('settings protect app routes and use the default timezone suffix when omitted', () => {
  const settings = readFileSync(new URL('./Settings.tsx', import.meta.url), 'utf8');
  for (const path of ['app', 'console', 'ark-video-monitor']) {
    assert.ok(settings.includes("'" + path + "'"), path);
  }
  assert.match(settings, /show_timezone:\s*site\.show_timezone !== false/);
  assert.match(settings, /disabled=\{!canEdit \|\| !ready \|\| loading\}/);
});

test('audit history uses the Go page size and action filter on desktop and mobile', () => {
  const source = readFileSync(new URL('./FinanceOpsPages.tsx', import.meta.url), 'utf8');
  const view = source.slice(source.indexOf('export const AuditLogsPage'), source.indexOf('export const SystemSettingsPage'));
  assert.match(view, /params: \{ page, action:/);
  assert.match(view, /page_size/);
  assert.equal((view.match(/pagination=\{pagination\}/g) ?? []).length, 2);
});
