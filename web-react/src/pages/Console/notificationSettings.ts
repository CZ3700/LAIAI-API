export const notificationEvents = ['task.completed', 'task.failed', 'balance.low'] as const;
export type NotificationEvent = typeof notificationEvents[number];

export interface NotificationSettings {
  email_enabled: boolean;
  webhook_url: string;
  webhook_configured: boolean;
  events: NotificationEvent[];
}

export type NotificationFields = Omit<NotificationSettings, 'webhook_configured'> & { webhook_secret?: string };

function readEvents(events: unknown): NotificationEvent[] {
  if (!Array.isArray(events) || events.some(event => !notificationEvents.includes(event))) {
    throw new Error('Unrecognized notification events');
  }
  return [...new Set<NotificationEvent>(events)];
}

export function readNotificationSettings(raw: unknown): NotificationSettings {
  const settings = raw as Partial<NotificationSettings> | null;
  if (typeof settings?.email_enabled !== 'boolean' || typeof settings.webhook_url !== 'string'
    || typeof settings.webhook_configured !== 'boolean') {
    throw new Error('Invalid notification settings');
  }
  return {
    email_enabled: settings.email_enabled,
    webhook_url: settings.webhook_url,
    webhook_configured: settings.webhook_configured,
    events: readEvents(settings.events),
  };
}

export function notificationFields(settings: NotificationSettings): NotificationFields {
  return {
    email_enabled: settings.email_enabled,
    webhook_url: settings.webhook_url,
    webhook_secret: '',
    events: [...settings.events],
  };
}

export function notificationIssue(fields: NotificationFields, saved: NotificationSettings) {
  const address = fields.webhook_url.trim();
  if (!address) return null;
  try {
    const url = new URL(address);
    if (!/^https:\/\//i.test(address) || !url.hostname || url.username || url.password) return 'invalidWebhook';
  } catch {
    return 'invalidWebhook';
  }
  return !saved.webhook_configured && !fields.webhook_secret?.trim() ? 'secretRequired' : null;
}

// PUT replaces the complete subscription. A blank secret retains an existing
// signing key, while clearing the URL removes both the URL and the key.
export function notificationPayload(fields: NotificationFields, saved: NotificationSettings): NotificationFields {
  const issue = notificationIssue(fields, saved);
  if (issue) throw new Error(issue);
  const webhook_url = fields.webhook_url.trim();
  return {
    email_enabled: fields.email_enabled,
    webhook_url,
    ...(webhook_url && fields.webhook_secret?.trim() ? { webhook_secret: fields.webhook_secret } : {}),
    events: readEvents(fields.events),
  };
}

export function confirmNotificationSave(raw: unknown, payload: NotificationFields) {
  const saved = readNotificationSettings(raw);
  if (saved.email_enabled !== payload.email_enabled || saved.webhook_url !== payload.webhook_url
    || saved.webhook_configured !== Boolean(payload.webhook_url)
    || saved.events.length !== payload.events.length || saved.events.some(event => !payload.events.includes(event))) {
    throw new Error('Subscription not confirmed');
  }
  return saved;
}
