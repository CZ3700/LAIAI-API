import { useState } from 'react';
import { Form, Input, Modal, Segmented, Typography } from 'antd';
import { useTranslation } from 'react-i18next';
import { accountCopy } from '../Auth/accountCopy';
import type { VerificationInput } from './tokenVerification';

interface VerifyCreationProps {
  canUseTotp: boolean;
  busy: boolean;
  error: string;
  onCancel: () => void;
  onSubmit: (proof: VerificationInput) => void;
}

// Mounted only while a creation challenge is active. Closing the dialog
// discards the verification input without losing the underlying key form.
export default function VerifyCreation({ canUseTotp, busy, error, onCancel, onSubmit }: VerifyCreationProps) {
  const { t, i18n } = useTranslation();
  const [method, setMethod] = useState<VerificationInput['method']>(canUseTotp ? 'totp' : 'password');
  const [value, setValue] = useState('');
  const totp = method === 'totp';
  const ready = totp ? /^\d{6}$/.test(value.trim()) : value.length > 0;
  const submit = () => { if (ready && !busy) onSubmit({ method, value }); };
  return (
    <Modal
      open
      title={accountCopy(i18n.language).verifyKey}
      onCancel={() => { if (!busy) onCancel(); }}
      onOk={submit}
      okButtonProps={{ disabled: !ready }}
      confirmLoading={busy}
      cancelButtonProps={{ disabled: busy }}
      okText={t('common.confirm')}
      cancelText={t('common.cancel')}
    >
      <Form layout="vertical" disabled={busy} onFinish={submit}>
        {canUseTotp && (
          <Form.Item>
            <Segmented<VerificationInput['method']>
              value={method}
              options={[{ value: 'totp', label: 'TOTP' }, { value: 'password', label: t('auth.password') }]}
              onChange={next => { setMethod(next); setValue(''); }}
            />
          </Form.Item>
        )}
        <Form.Item label={t(totp ? 'auth.enter_2fa' : 'profile.current_password')} htmlFor="key-verification">
          {totp ? (
            <Input id="key-verification" autoFocus autoComplete="one-time-code" inputMode="numeric"
              value={value} onChange={event => setValue(event.target.value)} />
          ) : (
            <Input.Password id="key-verification" autoFocus autoComplete="current-password"
              value={value} onChange={event => setValue(event.target.value)} />
          )}
        </Form.Item>
        {error && <Typography.Text type="danger" role="alert">{error}</Typography.Text>}
      </Form>
    </Modal>
  );
}
