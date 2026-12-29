import { Typography } from 'antd';
import { useTranslation } from 'react-i18next';

export default function SmsNotification() {
  const { t } = useTranslation();
  return (
    <Typography.Text type="secondary">
      {t('ui_admin.runtime_sms')}
    </Typography.Text>
  );
}
