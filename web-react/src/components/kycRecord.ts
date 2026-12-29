const identityFields = {
  personal: ['real_name', 'id_doc_type', 'id_doc_number', 'personal_email', 'personal_phone', 'id_doc_front_url', 'id_doc_back_url'],
  enterprise: ['company_name', 'company_doc_type', 'company_doc_number', 'company_email', 'company_phone', 'business_license_url', 'tax_registration_url', 'legal_notarization_url'],
} as const;

export function kycExpiry(value?: string | null) {
  return value?.match(/^\d{4}-\d{2}-\d{2}/)?.[0] ?? '';
}

export function kycChanges(form: Record<string, unknown>) {
  const type = form.kyc_type === 'enterprise' ? 'enterprise' : 'personal';
  const field = (key: string) => String(form[key] ?? '').trim();
  // Go treats omitted/null *string values as "unchanged" on update. Send an
  // empty string when an administrator removes a document or clears a field.
  const values: Record<string, string | boolean> = {
    kyc_type: type, status: field('status'), is_default: Boolean(form.is_default),
    admin_remark: field('admin_remark'),
    reject_reason: form.status === 'rejected' ? field('reject_reason') : '',
    validity_type: field('validity_type'),
    expire_at: form.validity_type === 'fixed' ? kycExpiry(field('expire_at')) : '',
  };
  for (const key of identityFields[type]) values[key] = field(key);
  return values;
}

export function kycDocumentLink(value?: string) {
  const link = value?.trim();
  if (!link || !/^(?:https?:\/\/|\/(?!\/))/i.test(link) || link.includes('\\')) return null;
  try {
    const url = new URL(link, 'https://example.invalid');
    return url.protocol === 'https:' || url.protocol === 'http:' ? link : null;
  } catch {
    return null;
  }
}
