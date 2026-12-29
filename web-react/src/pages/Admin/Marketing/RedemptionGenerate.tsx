import React, { useEffect, useState } from 'react';
import {
  Button,
  Card,
  Col,
  DatePicker,
  Form,
  Input,
  InputNumber,
  Row,
  Space,
  Typography,
  message,
} from 'antd';
import { ArrowLeftOutlined, CopyOutlined, DownloadOutlined } from '@ant-design/icons';
import { useNavigate } from 'react-router-dom';
import dayjs, { type Dayjs } from 'dayjs';
import request from '../../../utils/request';
import { copyToClipboard } from '../../../utils/clipboard';
import { useTranslation } from 'react-i18next';
import { FieldError, inlineErrors, reportMarketingError } from './MarketingFeedback';
import { redemptionPayload, type RedemptionForm, type UsageLimit } from './redemptionRuntime';
import './Marketing.css';

const { Text } = Typography;

function TwoChoiceButtons<T extends string | boolean | number>({
  value,
  onChange,
  options,
}: {
  value?: T;
  onChange?: (val: T) => void;
  options: Array<{ label: string; value: T }>;
}) {
  const activeValue = value !== undefined ? value : options[0]?.value;
  return (
    <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
      {options.map((opt) => (
        <Button
          key={String(opt.value)}
          aria-pressed={activeValue === opt.value}
          type={activeValue === opt.value ? 'primary' : 'default'}
          onClick={() => onChange?.(opt.value)}
        >
          {opt.label}
        </Button>
      ))}
    </div>
  );
}

function UsageLimitInput({
  value,
  onChange,
  max,
  label,
}: {
  value?: UsageLimit;
  onChange?: (next: UsageLimit) => void;
  max: number;
  label: string;
}) {
  const { t } = useTranslation();
  const current: UsageLimit = value && value.count >= 1
    ? value
    : { unlimited: Boolean(value?.unlimited), count: 1 };

  const selectCount = () => {
    if (current.unlimited) onChange?.({ unlimited: false, count: current.count });
  };

  return (
    <div className={`rg-usage${current.unlimited ? ' is-unlimited' : ' is-count'}`}>
      <div className="rg-usage-count">
        <InputNumber
          aria-label={label}
          variant="borderless"
          min={1}
          max={max}
          precision={0}
          disabled={current.unlimited}
          value={current.count}
          onChange={(raw) => {
            const count = typeof raw === 'number' && raw >= 1 ? Math.min(max, Math.trunc(raw)) : 1;
            onChange?.({ unlimited: false, count });
          }}
        />
        <span className="rg-usage-unit">{t('ui_marketing.uses')}</span>
        {current.unlimited && (
          <button type="button" className="rg-usage-mask" aria-label={t('ui_marketing.set_limit')} onClick={selectCount} />
        )}
      </div>
      <button
        type="button"
        className="rg-usage-unlimit"
        aria-pressed={current.unlimited}
        onClick={() => onChange?.({ unlimited: true, count: current.count })}
      >
        {t('redemptions.unlimited_short')}
      </button>
    </div>
  );
}

interface QuickTimePreset {
  days: number;
  hours: number;
}

const TIME_PRESETS: QuickTimePreset[] = [
  { days: 0, hours: 12 },
  { days: 1, hours: 0 },
  { days: 7, hours: 0 },
  { days: 30, hours: 0 },
  { days: 60, hours: 0 },
  { days: 180, hours: 0 },
];

function QuickTimeInput({
  value,
  onChange,
  baseTime,
  disabledDate,
  placeholder,
}: {
  value?: Dayjs | null;
  onChange?: (next: Dayjs | null) => void;
  baseTime?: Dayjs | null;
  disabledDate?: (current: Dayjs) => boolean;
  placeholder?: string;
}) {
  const { t } = useTranslation();
  const [days, setDays] = useState<number | null>(null);
  const [hours, setHours] = useState<number | null>(null);

  useEffect(() => {
    if (!value || !value.isValid()) {
      setDays(null);
      setHours(null);
      return;
    }
    const base = (baseTime && baseTime.isValid() ? baseTime : dayjs()).second(0).millisecond(0);
    const diffMinutes = value.diff(base, 'minute');
    if (diffMinutes >= 0) {
      setDays(Math.floor(diffMinutes / 1440));
      setHours(Math.round((diffMinutes % 1440) / 60));
    } else {
      setDays(null);
      setHours(null);
    }
  }, [value, baseTime]);

  const handleDurationChange = (nextD: number | null, nextH: number | null) => {
    setDays(nextD);
    setHours(nextH);
    const d = Math.max(0, Number(nextD ?? 0));
    const h = Math.max(0, Number(nextH ?? 0));
    if (d === 0 && h === 0) {
      onChange?.(null);
      return;
    }
    const base = (baseTime && baseTime.isValid() ? baseTime : dayjs()).second(0).millisecond(0);
    onChange?.(base.add(d, 'day').add(h, 'hour'));
  };

  const handlePickerChange = (date: Dayjs | null) => {
    onChange?.(date);
    if (!date || !date.isValid()) {
      setDays(null);
      setHours(null);
      return;
    }
    const base = (baseTime && baseTime.isValid() ? baseTime : dayjs()).second(0).millisecond(0);
    const diffMinutes = date.diff(base, 'minute');
    if (diffMinutes >= 0) {
      setDays(Math.floor(diffMinutes / 1440));
      setHours(Math.round((diffMinutes % 1440) / 60));
    } else {
      setDays(null);
      setHours(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 6, width: '100%' }}>
      <div style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 6 }}>
        <Text type="secondary" style={{ fontSize: 12 }}>{t('ui_marketing.duration')}</Text>
        <InputNumber
          size="small"
          min={0}
          precision={0}
          aria-label={t('common.days')}
          value={days ?? undefined}
          onChange={(v) => handleDurationChange(typeof v === 'number' ? v : null, hours)}
          placeholder="0"
          style={{ width: 64 }}
        />
        <Text style={{ fontSize: 12 }}>{t('common.days')}</Text>
        <InputNumber
          size="small"
          min={0}
          precision={0}
          aria-label={t('ui_marketing.hours')}
          value={hours ?? undefined}
          onChange={(v) => handleDurationChange(days, typeof v === 'number' ? v : null)}
          placeholder="0"
          style={{ width: 64 }}
        />
        <Text style={{ fontSize: 12 }}>{t('ui_marketing.hours')}</Text>
        <Space size={4} wrap style={{ marginLeft: 4 }}>
          {TIME_PRESETS.map((preset) => {
            const isMatch = (days ?? 0) === preset.days && (hours ?? 0) === preset.hours && (days !== null || hours !== null);
            return (
              <Button
                key={preset.days || 'hours'}
                aria-pressed={isMatch}
                size="small"
                type={isMatch ? 'primary' : 'default'}
                onClick={() => handleDurationChange(preset.days, preset.hours)}
                style={{ fontSize: 12, padding: '0 8px', minHeight: 24, borderRadius: 4 }}
              >
                {preset.hours
                  ? t('ui_marketing.plus_hours', { hours: preset.hours })
                  : t('ui_marketing.plus_days', { days: preset.days })}
              </Button>
            );
          })}
        </Space>
      </div>
      <DatePicker
        showTime={{ format: 'HH:mm' }}
        style={{ width: '100%' }}
        format="YYYY-MM-DD HH:mm"
        disabledDate={disabledDate}
        value={value}
        onChange={handlePickerChange}
        aria-label={placeholder}
        placeholder={placeholder}
      />
    </div>
  );
}

function GateAmount({
  enabled,
  onToggle,
  amount,
  onAmount,
  currencySymbol,
  label,
}: {
  enabled: boolean;
  onToggle: (on: boolean) => void;
  amount?: number | null;
  onAmount: (amount: number | null) => void;
  currencySymbol: string;
  label: string;
}) {
  const { t } = useTranslation();
  return (
    <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8 }}>
      <Button size="small" aria-pressed={!enabled} type={enabled ? 'default' : 'primary'} onClick={() => onToggle(false)}>
        {t('redemptions.unlimited_short')}
      </Button>
      <Button
        size="small"
        aria-pressed={enabled}
        type={enabled ? 'primary' : 'default'}
        onClick={() => {
          onToggle(true);
          if (typeof amount !== 'number' || !(amount > 0)) {
            onAmount(10);
          }
        }}
      >
        {t('ui_marketing.require_minimum')}
      </Button>
      {enabled && (
        <>
          <InputNumber
            aria-label={label}
            min={0.01}
            precision={2}
            value={amount ?? undefined}
            onChange={(raw) => onAmount(typeof raw === 'number' ? raw : null)}
            onBlur={() => {
              if (typeof amount !== 'number' || !(amount > 0)) {
                onAmount(0.01);
              }
            }}
            style={{ width: 140 }}
          />
          <span>{currencySymbol}</span>
        </>
      )}
    </div>
  );
}

const FORM_INITIAL = {
  code_type: 'balance',
  prefix: 'LAIAI',
  count: 10,
  quota: 10,
  worth_quota: 0,
  effective_immediately: true,
  permanent: true,
  max_uses_limit: { unlimited: false, count: 1 } as UsageLimit,
  per_user_limit_ctl: { unlimited: false, count: 1 } as UsageLimit,
  eligibility_enabled: false,
  condition_match: 0,
  cond_min_balance_on: false,
  cond_min_balance: 10,
  cond_month_spend_on: false,
  cond_month_spend: 10,
  cond_total_spend_on: false,
  cond_total_spend: 10,
  cond_month_recharge_on: false,
  cond_month_recharge: 10,
  cond_total_recharge_on: false,
  cond_total_recharge: 10,
};

export const RedemptionGenerate: React.FC = () => {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const currencySymbol = '$';

  const [form] = Form.useForm();
  const [submitting, setSubmitting] = useState(false);
  const [generated, setGenerated] = useState<{ name: string; remark?: string; codes: string[] } | null>(null);

  const codeType = Form.useWatch('code_type', form) || 'balance';
  const effectiveNow = Form.useWatch('effective_immediately', form) ?? true;
  const startsAt = Form.useWatch('starts_at', form);
  const permanent = Form.useWatch('permanent', form) ?? true;
  const baseForExpiry = !effectiveNow && startsAt && dayjs(startsAt).isValid() ? dayjs(startsAt) : dayjs();

  const handleSubmit = async (vals: RedemptionForm) => {
    setSubmitting(true);
    try {
      const payload = redemptionPayload(vals);
      const res = await request.post<unknown, { codes: string[]; name: string; count: number }>(
        '/redemptions', payload, inlineErrors
      );
      setGenerated({
        name: res?.name || payload.name,
        remark: payload.remark,
        codes: Array.isArray(res?.codes) ? res.codes : [],
      });
      message.success(t('ui_marketing.generated_count', { total: res?.count || 0 }));
    } catch (error) {
      reportMarketingError(error, 'ui_marketing.generate_failed');
    } finally {
      setSubmitting(false);
    }
  };

  const downloadTxt = () => {
    if (!generated) return;
    const blob = new Blob([`${generated.codes.join('\n')}\n`], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `redemption-${generated.name || 'codes'}.txt`;
    a.click();
    URL.revokeObjectURL(url);
  };

  const backToList = () => navigate('..', { relative: 'path' });

  return (
    <Card variant="borderless" className="redemption-generate" styles={{ body: { padding: 12 } }}>
      <div className="rg-page-head">
        <Button aria-label={t('redemptions.back_to_list')} size="small" icon={<ArrowLeftOutlined />} onClick={backToList} />
        <div>
          <div className="rg-page-title">{t('ui_marketing.generate')}</div>
          <div className="rg-page-desc">
            {t('ui_marketing.generate_intro')}
          </div>
        </div>
      </div>

      {generated ? (
        <section className="rg-section">
          <div className="rg-section-head">
            <div className="rg-section-title">{t('ui_marketing.generated')}</div>
            <div className="rg-page-desc">
              {t('ui_marketing.generated_summary', { name: generated.name, total: generated.codes.length })}
              {generated.remark && <div>{t('common.remark')} · {generated.remark}</div>}
            </div>
          </div>
          <div className="rg-section-body">
            <div className="rg-actions" style={{ marginBottom: 8 }}>
              <Button
                size="small"
                icon={<CopyOutlined />}
                onClick={async () => {
                  if (await copyToClipboard(generated.codes.join('\n'))) message.success(t('ui_marketing.all_copied'));
                  else message.error(t('logs.copy_failed'));
                }}
              >
                {t('ui_marketing.copy_all')}
              </Button>
              <Button size="small" icon={<DownloadOutlined />} onClick={downloadTxt}>
                {t('ui_marketing.download_txt')}
              </Button>
              <Button
                size="small"
                onClick={() => {
                  setGenerated(null);
                  form.resetFields();
                }}
              >
                {t('ui_marketing.generate_more')}
              </Button>
              <Button size="small" type="primary" onClick={backToList}>
                {t('redemptions.back_to_list')}
              </Button>
            </div>
            <div className="rg-code-list">
              {generated.codes.map((code) => (
                <div key={code} className="rg-code-row">
                  <Text style={{ fontFamily: 'ui-monospace, monospace', fontSize: 13 }}>{code}</Text>
                  <Button
                    type="text"
                    size="small"
                    icon={<CopyOutlined />}
                    aria-label={t('redemptions.copy_code')}
                    onClick={async () => {
                      if (await copyToClipboard(code)) message.success(t('common.copied'));
                      else message.error(t('logs.copy_failed'));
                    }}
                  />
                </div>
              ))}
            </div>
          </div>
        </section>
      ) : (
        <Form
          form={form}
          layout="vertical"
          initialValues={FORM_INITIAL}
          onFinish={(v) => void handleSubmit(v)}
          className="rg-stack"
        >
          <section className="rg-section">
            <div className="rg-section-head">
              <div className="rg-section-title">{t('ui_marketing.campaign_settings')}</div>
            </div>
            <div className="rg-section-body">
              <Row gutter={12}>
                <Col xs={24} md={14}>
                  <Form.Item name="name" label={t('ui_marketing.campaign_name')} extra={t('ui_marketing.campaign_grouping')} rules={[{ required: true, whitespace: true, message: <FieldError token="name_required" /> }]}>
                    <Input placeholder={t('ui_marketing.name_example')} maxLength={64} />
                  </Form.Item>
                </Col>
                <Col xs={24} md={10}>
                  <Form.Item name="prefix" label={t('ui_marketing.code_prefix')}>
                    <Input placeholder="LAIAI" maxLength={16} />
                  </Form.Item>
                </Col>
              </Row>
              <Form.Item
                name="remark"
                label={t('ui_marketing.admin_note')}
                extra={t('ui_marketing.note_hint')}
              >
                <Input maxLength={500} placeholder={t('ui_marketing.note_example')} />
              </Form.Item>
              <Form.Item
                name="code_type"
                label={t('ui_marketing.code_type')}
                rules={[{ required: true, message: <FieldError /> }]}
                extra={
                  codeType === 'model_voucher'
                    ? t('ui_marketing.voucher_credit')
                    : t('ui_marketing.balance_credit')
                }
              >
                <TwoChoiceButtons
                  options={[
                    { label: t('ui_marketing.balance_code'), value: 'balance' },
                    { label: t('ui_marketing.model_voucher'), value: 'model_voucher' },
                  ]}
                />
              </Form.Item>
            </div>
          </section>

          <section className="rg-section">
            <div className="rg-section-head">
              <div className="rg-section-title">{t('ui_marketing.face_quantity')}</div>
            </div>
            <div className="rg-section-body">
              <Row gutter={12}>
                <Col xs={24} sm={codeType === 'model_voucher' ? 8 : 12}>
                  <Form.Item
                    name="quota"
                    label={`${t('ui_marketing.face_per_code')} (${currencySymbol})`}
                    rules={[{ required: true, type: 'number', min: 0.01, message: <FieldError token="positive_value" /> }]}
                    style={{ marginBottom: 0 }}
                  >
                    <InputNumber min={0.01} step={1} precision={4} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                {codeType === 'model_voucher' && (
                  <Col xs={24} sm={8}>
                    <Form.Item
                      name="worth_quota"
                      label={`${t('ui_marketing.reference_value')} (${currencySymbol})`}
                      extra={t('ui_marketing.reference_hint')}
                      style={{ marginBottom: 0 }}
                    >
                      <InputNumber min={0} precision={4} style={{ width: '100%' }} placeholder={t('ui_marketing.optional')} />
                    </Form.Item>
                  </Col>
                )}
                <Col xs={24} sm={codeType === 'model_voucher' ? 8 : 12}>
                  <Form.Item name="count" label={t('ui_marketing.quantity')} rules={[{ required: true, type: 'integer', min: 1, max: 500, message: <FieldError token="count_range" /> }]} style={{ marginBottom: 0 }}>
                    <InputNumber min={1} max={500} precision={0} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
              </Row>
            </div>
          </section>

          <section className="rg-section">
            <div className="rg-section-head">
              <div className="rg-section-title">{t('ui_marketing.schedule')}</div>
            </div>
            <div className="rg-section-body">
              <Form.Item name="effective_immediately" label={t('ui_marketing.starts')} rules={[{ required: true, message: <FieldError /> }]}>
                <TwoChoiceButtons
                  options={[
                    { label: t('ui_marketing.immediate'), value: true },
                    { label: t('ui_marketing.scheduled'), value: false },
                  ]}
                />
              </Form.Item>
              {effectiveNow === false && (
                <Form.Item
                  name="starts_at"
                  label={t('ui_marketing.starts')}
                  rules={[{ required: true, message: <FieldError token="choose_start" /> }]}
                >
                  <QuickTimeInput
                    baseTime={dayjs()}
                    disabledDate={(current) => Boolean(current) && current < dayjs().startOf('day')}
                    placeholder={t('ui_marketing.choose_start')}
                  />
                </Form.Item>
              )}
              <Form.Item name="permanent" label={t('ui_marketing.redeem_until')} extra={codeType === 'model_voucher' ? t('ui_marketing.deadline_hint') : undefined} rules={[{ required: true, message: <FieldError /> }]}>
                <TwoChoiceButtons
                  options={[
                    { label: t('ui_marketing.no_expiry'), value: true },
                    { label: t('ui_marketing.set_expiry'), value: false },
                  ]}
                />
              </Form.Item>
              {permanent === false && (
                <Form.Item
                  name="expires_at"
                  label={t('ui_marketing.redeem_until')}
                  dependencies={['effective_immediately', 'starts_at']}
                  validateFirst
                  rules={[
                    { required: true, message: <FieldError token="choose_expiry" /> },
                    {
                      validator: async (_, end: Dayjs) => {
                        if (!end.isAfter(dayjs())) throw new Error();
                      },
                      message: <FieldError token="future_expiry" />,
                    },
                    ({ getFieldValue }) => ({
                      validator: async (_, end: Dayjs) => {
                        const start = getFieldValue('starts_at');
                        if (!getFieldValue('effective_immediately') && start && !end.isAfter(start)) throw new Error();
                      },
                      message: <FieldError token="date_order" />,
                    }),
                  ]}
                >
                  <QuickTimeInput
                    baseTime={baseForExpiry}
                    disabledDate={(current) => Boolean(current) && current < baseForExpiry.startOf('day')}
                    placeholder={t('ui_marketing.choose_expiry')}
                  />
                </Form.Item>
              )}
            </div>
          </section>

          <section className="rg-section">
            <div className="rg-section-head">
              <div className="rg-section-title">{t('ui_marketing.rules')}</div>
            </div>
            <div className="rg-section-body">
              <Form.Item name="max_uses_limit" label={t('ui_marketing.code_limit')} extra={t('ui_marketing.code_limit_hint')}>
                <UsageLimitInput max={100000} label={t('ui_marketing.code_limit')} />
              </Form.Item>
              <Form.Item name="per_user_limit_ctl" label={t('ui_marketing.user_limit')} extra={t('ui_marketing.user_limit_hint')}>
                <UsageLimitInput max={10000} label={t('ui_marketing.user_limit')} />
              </Form.Item>
            </div>
          </section>

          <section className="rg-section">
            <div className="rg-section-head">
              <div className="rg-section-title">{t('ui_marketing.eligibility')}</div>
              <div className="rg-page-desc" role="status">{t('ui_marketing.eligibility_hint')}</div>
            </div>
            <div className="rg-section-body">
              <Form.Item noStyle shouldUpdate>
                {() => {
                  const enabled = Boolean(form.getFieldValue('eligibility_enabled'));
                  const rows = [
                    { on: 'cond_min_balance_on', amount: 'cond_min_balance', label: t('ui_marketing.min_balance') },
                    { on: 'cond_month_spend_on', amount: 'cond_month_spend', label: t('ui_marketing.min_month_spend') },
                    { on: 'cond_total_spend_on', amount: 'cond_total_spend', label: t('ui_marketing.min_spend') },
                    { on: 'cond_month_recharge_on', amount: 'cond_month_recharge', label: t('ui_marketing.min_month_topup') },
                    { on: 'cond_total_recharge_on', amount: 'cond_total_recharge', label: t('ui_marketing.min_topup') },
                  ];
                  return (
                    <>
                      <Form.Item name="eligibility_enabled" label={t('ui_marketing.eligibility')} rules={[{ required: true, message: <FieldError /> }]}>
                        <TwoChoiceButtons
                          options={[
                            { label: t('redemptions.unlimited_short'), value: false },
                            { label: t('ui_marketing.set_conditions'), value: true },
                          ]}
                        />
                      </Form.Item>
                      {rows.map((row) => (
                        <React.Fragment key={`${row.on}_hidden`}>
                          <Form.Item name={row.on} hidden><Input /></Form.Item>
                          <Form.Item name={row.amount} hidden><InputNumber /></Form.Item>
                        </React.Fragment>
                      ))}
                      {enabled && (
                        <>
                          <Form.Item name="condition_match" label={t('ui_marketing.match')} rules={[{ required: true, message: <FieldError /> }]}>
                            <TwoChoiceButtons
                              options={[
                                { label: t('ui_marketing.match_all'), value: 0 },
                                { label: t('ui_marketing.match_any'), value: 1 },
                              ]}
                            />
                          </Form.Item>
                          {rows.map((row) => (
                            <Form.Item key={row.on} label={row.label}>
                              <GateAmount
                                label={row.label}
                                enabled={Boolean(form.getFieldValue(row.on))}
                                onToggle={(on) => form.setFieldValue(row.on, on)}
                                amount={form.getFieldValue(row.amount)}
                                onAmount={(amt) => form.setFieldValue(row.amount, amt)}
                                currencySymbol={currencySymbol}
                              />
                            </Form.Item>
                          ))}
                        </>
                      )}
                    </>
                  );
                }}
              </Form.Item>
            </div>
          </section>

          <div className="rg-footer">
            <Button size="small" onClick={backToList}>{t('common.cancel')}</Button>
            <Button size="small" type="primary" loading={submitting} onClick={() => form.submit()}>
              {t('ui_marketing.generate')}
            </Button>
          </div>
        </Form>
      )}

      <style>{`
        .redemption-generate .rg-page-head {
          display: flex;
          align-items: flex-start;
          gap: 8px;
          margin-bottom: 10px;
        }
        .redemption-generate .rg-page-title {
          font-size: 16px;
          font-weight: 600;
          line-height: 22px;
        }
        .redemption-generate .rg-page-desc {
          margin-top: 2px;
          font-size: 12px;
          line-height: 1.4;
          color: var(--ant-color-text-secondary);
        }
        .redemption-generate .rg-stack {
          display: flex;
          flex-direction: column;
          gap: 8px;
        }
        .redemption-generate .rg-section {
          border: 1px solid var(--ant-color-border-secondary);
          border-radius: 8px;
          background: var(--ant-color-bg-container);
        }
        .redemption-generate .rg-section-head {
          padding: 8px 12px 0;
        }
        .redemption-generate .rg-section-title {
          font-size: 13px;
          font-weight: 600;
          line-height: 18px;
        }
        .redemption-generate .rg-section-body {
          padding: 8px 12px 10px;
        }
        .redemption-generate .ant-form-item {
          margin-bottom: 8px;
        }
        .redemption-generate .rg-section-body > .ant-form-item:last-child {
          margin-bottom: 0;
        }
        .redemption-generate .ant-form-item .ant-form-item-label {
          padding-bottom: 2px;
        }
        .redemption-generate .ant-form-item .ant-form-item-label > label {
          font-size: 13px;
          height: auto;
          white-space: normal;
        }
        .redemption-generate .ant-form-item .ant-form-item-extra {
          margin-top: 2px;
          min-height: 0;
          font-size: 12px;
        }
        .redemption-generate .rg-footer {
          position: sticky;
          bottom: 0;
          z-index: 2;
          display: flex;
          justify-content: flex-end;
          gap: 8px;
          padding: 8px 0 0;
          background: var(--ant-color-bg-container);
        }
        .redemption-generate .rg-actions {
          display: flex;
          flex-wrap: wrap;
          gap: 6px;
        }
        .redemption-generate .rg-usage {
          display: inline-flex;
          align-items: stretch;
          max-width: 100%;
          border: 1px solid var(--ant-color-border-secondary);
          border-radius: 6px;
          overflow: hidden;
        }
        .redemption-generate .rg-usage-count {
          position: relative;
          display: flex;
          align-items: center;
          gap: 2px;
          min-width: 0;
          padding-right: 8px;
        }
        .redemption-generate .rg-usage.is-count .rg-usage-count {
          background: var(--ant-color-fill-quaternary);
        }
        .redemption-generate .rg-usage.is-unlimited .rg-usage-count {
          opacity: 0.4;
        }
        .redemption-generate .rg-usage .ant-input-number {
          width: 96px;
          background: transparent;
          box-shadow: none;
        }
        .redemption-generate .rg-usage-mask {
          position: absolute;
          inset: 0;
          border: 0;
          padding: 0;
          background: transparent;
          cursor: pointer;
        }
        .redemption-generate .rg-usage-unit {
          font-size: 13px;
          line-height: 1.35;
          white-space: normal;
        }
        .redemption-generate .rg-usage-unlimit {
          border: 0;
          border-left: 1px solid var(--ant-color-border-secondary);
          background: transparent;
          padding: 0 14px;
          font: inherit;
          font-size: 13px;
          line-height: 32px;
          color: inherit;
          cursor: pointer;
        }
        .redemption-generate .rg-usage.is-unlimited .rg-usage-unlimit {
          background: var(--ant-color-fill-quaternary);
          font-weight: 600;
        }
        .redemption-generate .rg-code-list {
          border: 1px solid var(--ant-color-border-secondary);
          border-radius: 6px;
          overflow: hidden;
        }
        .redemption-generate .rg-code-row {
          display: flex;
          align-items: center;
          justify-content: space-between;
          gap: 8px;
          padding: 4px 8px 4px 10px;
          border-bottom: 1px solid var(--ant-color-border-secondary);
        }
        .redemption-generate .rg-code-row:last-child {
          border-bottom: 0;
        }
        @media (max-width: 640px) {
          .redemption-generate .rg-section-head {
            padding: 8px 10px 0;
          }
          .redemption-generate .rg-section-body {
            padding: 8px 10px 10px;
          }
          .redemption-generate .rg-usage {
            width: 100%;
          }
          .redemption-generate .rg-usage-count {
            flex: 1;
          }
          .redemption-generate .rg-usage-unlimit {
            max-width: 45%;
            line-height: 1.3;
            padding: 4px 8px;
          }
          .redemption-generate .rg-usage .ant-input-number {
            flex: 1;
            min-width: 76px;
          }
          .redemption-generate .rg-footer {
            flex-wrap: wrap;
          }
          .redemption-generate .rg-actions .ant-btn {
            flex: 1 1 auto;
          }
          .redemption-generate .rg-code-row {
            flex-wrap: wrap;
          }
        }
      `}</style>
    </Card>
  );
};

export default RedemptionGenerate;
