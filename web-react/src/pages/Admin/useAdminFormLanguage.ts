import { useEffect, useRef } from 'react';
import type { FormInstance } from 'antd';
import { useTranslation } from 'react-i18next';

// Ant stores the message string when a rule fails. Revalidate just those
// fields after a language change, without reinitializing the form or saving.
export function useAdminFormLanguage(form: FormInstance, active = true) {
  const { i18n } = useTranslation();
  const language = i18n.resolvedLanguage || i18n.language;
  const previous = useRef(language);
  useEffect(() => {
    if (!active || previous.current === language) return;
    previous.current = language;
    const invalid = form.getFieldsError().filter(field => field.errors.length).map(field => field.name);
    if (invalid.length) void form.validateFields(invalid).catch(() => {});
  }, [active, form, language]);
}
