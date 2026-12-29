import { Form, Input, Radio } from 'antd';
import { useTranslation } from 'react-i18next';
import RuntimeSettingsForm from './RuntimeSettingsForm';

const fields = ['smtp_host', 'smtp_port', 'smtp_username', 'smtp_password', 'smtp_from', 'smtp_ssl'];

export default function EmailNotification() {
  const { t } = useTranslation();
  return (
    <RuntimeSettingsForm fields={fields}>
      {(configured) => (
        <>
          <Form.Item name="smtp_host" label={t('settings.smtp_host')} rules={[{ required: true, whitespace: true }]}>
            <Input placeholder="smtp.example.org" />
          </Form.Item>
          <Form.Item name="smtp_ssl" label={t('ui_admin.runtime_encryption')}>
            <Radio.Group options={[{ value: 'false', label: 'STARTTLS' }, { value: 'true', label: 'TLS (SSL)' }]} />
          </Form.Item>
          <Form.Item name="smtp_port" label={t('settings.smtp_port')}
            extra={t('ui_admin.runtime_port_hint')}
            rules={[{ validator: async (_, v) => {
              if (v && (!/^\d+$/.test(v) || Number(v) < 1 || Number(v) > 65535)) {
                throw new Error(t('ui_admin.runtime_port_error'));
              }
            } }]}>
            <Input inputMode="numeric" />
          </Form.Item>
          <Form.Item name="smtp_username" label={t('settings.smtp_user')} rules={[{ required: true, whitespace: true }]}>
            <Input autoComplete="off" />
          </Form.Item>
          <Form.Item name="smtp_password" label={t('settings.smtp_pass')}>
            <Input.Password autoComplete="new-password"
              placeholder={configured.has('smtp_password') ? t('ui_admin.runtime_configured') : ''} />
          </Form.Item>
          <Form.Item name="smtp_from" label={t('settings.from_address')} rules={[{ required: true, type: 'email' }]}>
            <Input placeholder="noreply@example.org" />
          </Form.Item>
        </>
      )}
    </RuntimeSettingsForm>
  );
}
