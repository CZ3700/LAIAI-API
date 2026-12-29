import { Alert, Button, Form, Grid, Input, Modal, Radio, Select, message } from 'antd';
import { useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { coreApi } from '../../utils/request';
import generateUUID from '../../utils/uuid';
import { adjustmentPreview, adjustmentResult, buildAdjustment, quickAmount, type CreditDraft } from './creditAdjustment';
import { validUsd } from './policySettings';
import { useAdminFormLanguage } from './useAdminFormLanguage';

export interface AdjustmentTarget {
  id: number;
  email?: string;
  name?: string;
  balance?: string;
  org_id: number;
  team?: boolean;
}

const amounts = [10, 50, 100, 500, 1000, 10000, 20000, 100000];
const initial: CreditDraft = { mode: 'add', credit_category: 'system', amount_usd: '', reason: '' };

export default function CreditAdjustmentDialog({ target, close }: {
  target: AdjustmentTarget;
  close: (refresh: boolean) => void;
}) {
  const { t } = useTranslation();
  const [form] = Form.useForm<CreditDraft>();
  const [review, setReview] = useState<ReturnType<typeof buildAdjustment>>();
  const mode = Form.useWatch('mode', form) || initial.mode;
  const [busy, setBusy] = useState(false);
  const lock = useRef(false);
  const [problem, setProblem] = useState<'unknown' | 'blocked' | 'invalid'>();
  const mobile = !Grid.useBreakpoint().sm;
  useAdminFormLanguage(form);

  const modes = [
    { value: 'add', label: t('ui_admin.users_add') },
    { value: 'subtract', label: t('ui_admin.users_subtract') },
    { value: 'override', label: t('ui_admin.users_override') },
  ];
  const categories = [
    { value: 'system', label: t('ui_admin.users_normal_credit') },
    { value: 'gift', label: t('ui_admin.users_gift_credit') },
  ];
  const choice = (options: typeof modes) => mobile ? <Select options={options} popupMatchSelectWidth={false} /> :
    <Radio.Group options={options} optionType="button" />;
  const next = review && adjustmentPreview(target.balance, review);
  const display = (amount?: string | null) => amount == null ? '—' : '$' + amount;

  function prepare(draft: CreditDraft) {
    if (lock.current || review) return;
    try {
      // Generate the key exactly once for the reviewed payload, including retries.
      setReview(buildAdjustment(target.org_id, draft, generateUUID()));
      setProblem(undefined);
    } catch {
      setProblem('invalid');
    }
  }

  function preset(value: number) {
    const sum = quickAmount(form.getFieldValue('amount_usd'), value, mode);
    if (sum == null) {
      form.setFields([{ name: 'amount_usd', errors: [t('ui_admin.policy_usd_error')] }]);
    } else {
      form.setFieldValue('amount_usd', sum);
    }
  }

  async function submit() {
    if (!review || lock.current) return;
    lock.current = true;
    setBusy(true);
    try {
      const reply = await coreApi.post('/admin/credits', review, { handleErrorInline: true });
      const result = adjustmentResult(reply);
      if (result === 'unknown') return setProblem('unknown');
      if (result === 'applied') message.success(t('ui_admin.users_adjusted'));
      else message.info(t(result === 'replayed' ? 'ui_admin.credit_replayed' : 'ui_admin.credit_unchanged'));
      close(true);
    } catch (error: unknown) {
      const status = (error as { response?: { status?: number } })?.response?.status;
      setProblem(status === 409 ? 'blocked' : status === 400 || status === 403 ? 'invalid' : 'unknown');
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }

  function cancel() {
    if (lock.current) return;
    if (review && problem !== 'unknown') {
      setReview(undefined);
      setProblem(undefined);
    } else {
      close(problem === 'unknown');
    }
  }
  const problemLabel = problem === 'blocked' ? 'ui_admin.credit_blocked' :
    problem === 'invalid' ? 'ui_admin.credit_invalid' : 'ui_admin.credit_unknown';
  return (
    <Modal className="admin-dialog" title={t(review ? 'ui_admin.users_confirm_balance' : 'ui_admin.users_adjust_balance')}
      open width={580} centered closable={!busy} keyboard={!busy} maskClosable={false}
      styles={{ body: { maxHeight: '68dvh', overflow: 'auto', paddingInlineEnd: 4 } }}
      onCancel={() => { if (!lock.current) close(problem === 'unknown'); }}
      footer={<>
        <Button onClick={cancel} disabled={busy}>
          {t(review && problem !== 'unknown' ? 'common.back' : 'common.cancel')}
        </Button>
        {review ? <Button type="primary" onClick={submit} loading={busy} disabled={!!problem && problem !== 'unknown'}>
          {t(problem === 'unknown' ? 'common.try_again' : 'ui_admin.users_confirm')}
        </Button> : <Button type="primary" onClick={() => form.submit()}>{t('ui_admin.users_next')}</Button>}
      </>}>
      <div className="admin-credit" key={review ? 'review' : 'edit'}>
        <dl>
          <div><dt>{t(target.team ? 'team.kind_team' : 'ui_admin.users_target_user')}</dt>
            <dd>{target.team ? target.name : target.email || target.name} · #{target.id}</dd>
          </div>
          <div><dt>{t('ui_admin.users_current_balance')}</dt><dd>{display(target.balance)}</dd></div>
          {review && <>
            <div><dt>{t('ui_admin.users_adjustment_type')}</dt><dd>{modes.find(v => v.value === review.mode)?.label}</dd></div>
            {review.mode === 'add' && <div>
              <dt>{t('ui_admin.users_credit_kind')}</dt><dd>{categories.find(v => v.value === review.credit_category)?.label}</dd>
            </div>}
            <div><dt>{t('ui_admin.users_note')}</dt><dd className="admin-credit-reason">{review.reason}</dd></div>
            <div><dt>{t(review.mode === 'override' ? 'ui_admin.users_target_balance' : 'ui_admin.users_amount', { v0: 'USD' })}</dt>
              <dd><strong>{{ add: '+', subtract: '−', override: '=' }[review.mode]}{display(review.amount_usd)}</strong></dd>
            </div>
            <div><dt>{t('ui_admin.users_after')}</dt><dd><strong>{display(next)}</strong></dd></div>
          </>}
        </dl>
        {problem && <Alert type={problem === 'unknown' ? 'warning' : 'error'} title={t(problemLabel)} showIcon />}
      </div>
      <div hidden={!!review}>
        <Form className="admin-credit-form" form={form} layout="vertical" initialValues={initial}
          onFinish={prepare} scrollToFirstError={{ block: 'center', focus: true }}>
          <Form.Item name="mode" label={t('ui_admin.users_adjustment_type')}>{choice(modes)}</Form.Item>
          {mode === 'add' && <Form.Item name="credit_category" label={t('ui_admin.users_credit_kind')}>
            {choice(categories)}
          </Form.Item>}
          <Form.Item name="amount_usd" dependencies={['mode']}
            label={t(mode === 'override' ? 'ui_admin.users_target_balance' : 'ui_admin.users_amount', { v0: 'USD' })}
            rules={[{ required: true, whitespace: true, message: t('ui_admin.users_amount_required') },
              ({ getFieldValue }) => ({ validator: async (_, value) => {
                if (!value?.trim()) return;
                if (!validUsd(value)) throw new Error(t('ui_admin.policy_usd_error'));
                if (getFieldValue('mode') !== 'override' && /^0+(?:\.0+)?$/.test(value.trim())) {
                  throw new Error(t('ui_admin.users_positive'));
                }
              } })]}>
            <Input inputMode="decimal" autoComplete="off" prefix="$" placeholder="0.00" />
          </Form.Item>
          <div className="admin-credit-presets" role="group" aria-label={t('ui_admin.users_quick_amount')}>
            {amounts.map(value => <Button key={value} onClick={() => preset(value)}>
              {{ add: '+', subtract: '−', override: '=' }[mode]}{value}
            </Button>)}
          </div>
          <Form.Item name="reason" label={t('ui_admin.users_reason')} extra={t('ui_admin.users_audit_hint')}
            rules={[{ required: true, whitespace: true, message: t('ui_admin.users_reason_required') }]}>
            <Input.TextArea autoSize={{ minRows: 2, maxRows: 4 }} placeholder={t('ui_admin.users_reason_hint')} />
          </Form.Item>
        </Form>
      </div>
    </Modal>
  );
}
