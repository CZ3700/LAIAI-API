import { Card, Form, Input, Typography } from 'antd';
import AdminSectionTabs from './AdminSectionTabs';
import { useTranslation } from 'react-i18next';
import RuntimeSettingsForm from './RuntimeSettingsForm';
import { oauthRedirectUri } from './adminRuntime';

const oidcEndpoints = ['oidc_auth_url', 'oidc_token_url', 'oidc_userinfo_url'];
const providers = [
  { key: 'google', label: 'Google' },
  { key: 'github', label: 'GitHub' },
  { key: 'discord', label: 'Discord' },
  { key: 'oidc', label: 'OpenID Connect' },
].map((provider) => ({
  ...provider,
  fields: [
    provider.key + '_client_id', provider.key + '_client_secret',
    ...(provider.key === 'oidc' ? [...oidcEndpoints, 'oidc_scope'] : []),
  ],
}));

export default function OAuthSettings() {
  const { t } = useTranslation();
  const labels = [t('ui_admin.runtime_authorize'), t('ui_admin.runtime_token'), t('ui_admin.runtime_userinfo')];

  return (
    <Card className="admin-localized" variant="borderless" title={t('settings.oauth_title')}>
      <AdminSectionTabs label={t('settings.oauth_title')} items={providers.map(({ key, label, fields }) => {
        const [clientId, clientSecret] = fields;
        const callback = oauthRedirectUri(window.location.host, key);
        return {
          key,
          label,
          children: (
            <RuntimeSettingsForm fields={fields}>
              {(configured) => (
                <>
                  <Form.Item name={clientId} label={t('ui_admin.runtime_client_id')}
                    extra={t('ui_admin.runtime_disable')}>
                    <Input autoComplete="off" allowClear />
                  </Form.Item>
                  <Form.Item name={clientSecret} label={t('ui_admin.runtime_client_secret')} dependencies={[clientId]}
                    rules={[({ getFieldValue }) => ({
                      required: Boolean(getFieldValue(clientId)?.trim()) && !configured.has(clientSecret),
                      whitespace: true,
                    })]}>
                    <Input.Password autoComplete="new-password"
                      placeholder={configured.has(clientSecret) ? t('ui_admin.runtime_configured') : ''} />
                  </Form.Item>
                  {key === 'oidc' && (
                    <>
                      {oidcEndpoints.map((endpoint, index) => (
                        <Form.Item key={endpoint} name={endpoint} label={labels[index]} dependencies={[clientId]}
                          rules={[({ getFieldValue }) => ({ required: Boolean(getFieldValue(clientId)?.trim()), type: 'url' })]}>
                          <Input type="url" />
                        </Form.Item>
                      ))}
                      <Form.Item name="oidc_scope" label={t('ui_admin.runtime_scope')}>
                        <Input placeholder="openid email" />
                      </Form.Item>
                    </>
                  )}
                  <Form.Item label={t('settings.callback_url')}>
                    <Typography.Text copyable style={{ overflowWrap: 'anywhere' }}>{callback}</Typography.Text>
                  </Form.Item>
                </>
              )}
            </RuntimeSettingsForm>
          ),
        };
      })} />
    </Card>
  );
}
