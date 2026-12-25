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
import { useThemeStore } from '../../../store/theme';
import useSettingsStore from '../../../store/settings';
import { copyToClipboard } from '../../../utils/clipboard';
import ModelSelector from '../../../components/ModelSelector';

const { Text } = Typography;

type UsageLimit = { unlimited: boolean; count: number };

function resolveUsageLimit(value: UsageLimit | undefined): number {
  if (value?.unlimited) return 0; // laiai-v2 backend uses 0 = unlimited
  const count = Math.trunc(Number(value?.count) || 1);
  return count >= 1 ? count : 1;
}

function formatZhe(d: number | undefined | null): string {
  const num = Number(d);
  if (!Number.isFinite(num) || num <= 0 || num >= 1) return '无额外折扣 (1x)';
  return `${Number((num * 10).toFixed(2))} 折 (${Number((num * 100).toFixed(1))}%)`;
}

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
}: {
  value?: UsageLimit;
  onChange?: (next: UsageLimit) => void;
  max: number;
}) {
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
        <span className="rg-usage-unit">次</span>
        {current.unlimited && (
          <button type="button" className="rg-usage-mask" aria-label="设置具体次数" onClick={selectCount} />
        )}
      </div>
      <button
        type="button"
        className="rg-usage-unlimit"
        aria-pressed={current.unlimited}
        onClick={() => onChange?.({ unlimited: true, count: current.count })}
      >
        不限
      </button>
    </div>
  );
}

interface QuickTimePreset {
  label: string;
  days: number;
  hours: number;
}

const TIME_PRESETS: QuickTimePreset[] = [
  { label: '+12小时', days: 0, hours: 12 },
  { label: '+1天', days: 1, hours: 0 },
  { label: '+7天', days: 7, hours: 0 },
  { label: '+30天', days: 30, hours: 0 },
  { label: '+60天', days: 60, hours: 0 },
  { label: '+180天', days: 180, hours: 0 },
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
        <Text type="secondary" style={{ fontSize: 12 }}>快捷时长：</Text>
        <InputNumber
          size="small"
          min={0}
          precision={0}
          value={days ?? undefined}
          onChange={(v) => handleDurationChange(typeof v === 'number' ? v : null, hours)}
          placeholder="0"
          style={{ width: 64 }}
        />
        <Text style={{ fontSize: 12 }}>天</Text>
        <InputNumber
          size="small"
          min={0}
          precision={0}
          value={hours ?? undefined}
          onChange={(v) => handleDurationChange(days, typeof v === 'number' ? v : null)}
          placeholder="0"
          style={{ width: 64 }}
        />
        <Text style={{ fontSize: 12 }}>小时</Text>
        <Space size={4} wrap style={{ marginLeft: 4 }}>
          {TIME_PRESETS.map((preset) => {
            const isMatch = (days ?? 0) === preset.days && (hours ?? 0) === preset.hours && (days !== null || hours !== null);
            return (
              <Button
                key={preset.label}
                size="small"
                type={isMatch ? 'primary' : 'default'}
                onClick={() => handleDurationChange(preset.days, preset.hours)}
                style={{ fontSize: 12, padding: '0 8px', height: 24, borderRadius: 4 }}
              >
                {preset.label}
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
        placeholder={placeholder}
      />
    </div>
  );
}

function GrantDurationInput({
  value,
  onChange,
}: {
  value?: number;
  onChange?: (days: number) => void;
}) {
  const days = typeof value === 'number' && value >= 1 ? Math.trunc(value) : 30;
  const presets = [
    { label: '1天', days: 1 },
    { label: '7天', days: 7 },
    { label: '30天', days: 30 },
    { label: '60天', days: 60 },
    { label: '180天', days: 180 },
  ];
  const update = (next: number) => onChange?.(Math.min(36500, Math.max(1, Math.trunc(next) || 1)));

  return (
    <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8 }}>
      <InputNumber
        min={1}
        max={36500}
        precision={0}
        value={days}
        onChange={(raw) => update(typeof raw === 'number' ? raw : 1)}
        style={{ width: 120 }}
      />
      <span>天</span>
      {presets.map((preset) => (
        <Button key={preset.days} size="small" type={days === preset.days ? 'primary' : 'default'} onClick={() => update(preset.days)}>
          {preset.label}
        </Button>
      ))}
    </div>
  );
}

function GateAmount({
  enabled,
  onToggle,
  amount,
  onAmount,
  currencySymbol,
}: {
  enabled: boolean;
  onToggle: (on: boolean) => void;
  amount?: number | null;
  onAmount: (amount: number | null) => void;
  currencySymbol: string;
}) {
  return (
    <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8 }}>
      <Button size="small" type={enabled ? 'default' : 'primary'} onClick={() => onToggle(false)}>
        不限
      </Button>
      <Button
        size="small"
        type={enabled ? 'primary' : 'default'}
        onClick={() => {
          onToggle(true);
          if (typeof amount !== 'number' || !(amount > 0)) {
            onAmount(10);
          }
        }}
      >
        需达到
      </Button>
      {enabled && (
        <>
          <InputNumber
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
  voucher_discount: 1,
  effective_immediately: true,
  permanent: true,
  grant_permanent: true,
  valid_days: 30,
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
  const navigate = useNavigate();
  const { themeMode } = useThemeStore();
  const isLight = themeMode === 'light';
  const { settings } = useSettingsStore();
  const currencySymbol = settings?.currency?.currency_symbol || '$';

  const [form] = Form.useForm();
  const [submitting, setSubmitting] = useState(false);
  const [selectedMids, setSelectedMids] = useState<string[]>([]);
  const [generated, setGenerated] = useState<{ name: string; remark?: string; codes: string[] } | null>(null);

  const codeType = Form.useWatch('code_type', form) || 'balance';
  const voucherDiscount = Form.useWatch('voucher_discount', form);
  const effectiveNow = Form.useWatch('effective_immediately', form) ?? true;
  const startsAt = Form.useWatch('starts_at', form);
  const permanent = Form.useWatch('permanent', form) ?? true;
  const grantPermanent = Form.useWatch('grant_permanent', form) ?? true;
  const baseForExpiry = !effectiveNow && startsAt && dayjs(startsAt).isValid() ? dayjs(startsAt) : dayjs();

  const handleSubmit = async (vals: any) => {
    if (vals.code_type === 'model_voucher' && selectedMids.length === 0) {
      message.warning('请至少选择一个适用模型');
      return;
    }
    setSubmitting(true);
    try {
      const eligOn = Boolean(vals.eligibility_enabled);
      const payload: Record<string, any> = {
        name: String(vals.name || '').trim(),
        prefix: String(vals.prefix || 'LAIAI').trim(),
        code_type: vals.code_type || 'balance',
        count: Number(vals.count || 1),
        quota: Number(vals.quota || 0),
        worth_quota: vals.code_type === 'model_voucher' ? Number(vals.worth_quota || 0) : 0,
        voucher_discount: vals.code_type === 'model_voucher' ? Number(vals.voucher_discount || 1) : 1,
        allowed_models: vals.code_type === 'model_voucher' ? selectedMids : [],
        max_uses: resolveUsageLimit(vals.max_uses_limit),
        per_user_limit: resolveUsageLimit(vals.per_user_limit_ctl),
        valid_days: vals.code_type === 'model_voucher' && vals.grant_permanent === false ? Number(vals.valid_days || 30) : 0,
        starts_at: !vals.effective_immediately && vals.starts_at ? dayjs(vals.starts_at).toISOString() : '',
        expires_at: !vals.permanent && vals.expires_at ? dayjs(vals.expires_at).toISOString() : '',
        condition_match: Number(vals.condition_match || 0),
        cond_min_balance: eligOn && vals.cond_min_balance_on ? Number(vals.cond_min_balance || 0) : 0,
        cond_month_spend: eligOn && vals.cond_month_spend_on ? Number(vals.cond_month_spend || 0) : 0,
        cond_total_spend: eligOn && vals.cond_total_spend_on ? Number(vals.cond_total_spend || 0) : 0,
        cond_month_recharge: eligOn && vals.cond_month_recharge_on ? Number(vals.cond_month_recharge || 0) : 0,
        cond_total_recharge: eligOn && vals.cond_total_recharge_on ? Number(vals.cond_total_recharge || 0) : 0,
        remark: String(vals.remark || '').trim(),
      };
      const res: any = await request.post('/redemptions', payload);
      setGenerated({
        name: res?.name || payload.name,
        remark: payload.remark,
        codes: Array.isArray(res?.codes) ? res.codes : [],
      });
      message.success(`成功生成 ${res?.count || 0} 个兑换码`);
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
        <Button size="small" icon={<ArrowLeftOutlined />} onClick={backToList} />
        <div>
          <div className="rg-page-title">批量生成兑换码</div>
          <div className="rg-page-desc">
            创建余额兑换码或限定模型的代金券活动，支持定时生效、有效期预设、核销限次及领取门槛。
          </div>
        </div>
      </div>

      {generated ? (
        <section className="rg-section">
          <div className="rg-section-head">
            <div className="rg-section-title">兑换码已生成</div>
            <div className="rg-page-desc">
              活动：{generated.name} · 共生成 {generated.codes.length} 个兑换码
              {generated.remark ? ` · 备注：${generated.remark}` : ''}
            </div>
          </div>
          <div className="rg-section-body">
            <div className="rg-actions" style={{ marginBottom: 8 }}>
              <Button
                size="small"
                icon={<CopyOutlined />}
                onClick={async () => {
                  if (await copyToClipboard(generated.codes.join('\n'))) message.success('已复制全部兑换码');
                }}
              >
                复制全部兑换码
              </Button>
              <Button size="small" icon={<DownloadOutlined />} onClick={downloadTxt}>
                下载 TXT
              </Button>
              <Button
                size="small"
                onClick={() => {
                  setGenerated(null);
                  setSelectedMids([]);
                  form.resetFields();
                }}
              >
                继续生成
              </Button>
              <Button size="small" type="primary" onClick={backToList}>
                返回列表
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
                    onClick={async () => {
                      if (await copyToClipboard(code)) message.success('已复制');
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
          {/* Section 1: 活动信息 */}
          <section className="rg-section">
            <div className="rg-section-head">
              <div className="rg-section-title">活动信息</div>
            </div>
            <div className="rg-section-body">
              <Row gutter={12}>
                <Col xs={24} md={14}>
                  <Form.Item name="name" label="活动名称 / 分组 ID" rules={[{ required: true, message: '请输入活动名称' }]}>
                    <Input placeholder="例如：LAUNCH-2026" maxLength={64} />
                  </Form.Item>
                </Col>
                <Col xs={24} md={10}>
                  <Form.Item name="prefix" label="兑换码前缀">
                    <Input placeholder="LAIAI" maxLength={16} />
                  </Form.Item>
                </Col>
              </Row>
              <Form.Item
                name="remark"
                label="管理员备注"
                extra="仅后台管理员可见，方便区分推广渠道或补偿批次。"
              >
                <Input maxLength={500} placeholder="例如：渠道推广发放 / 客户补偿" />
              </Form.Item>
              <Form.Item
                name="code_type"
                label="兑换券类型"
                rules={[{ required: true }]}
                extra={
                  codeType === 'model_voucher'
                    ? '模型代金券可限定适用模型并设置专属折扣倍率。'
                    : '余额兑换码核销后直接充入用户账本钱包余额。'
                }
              >
                <TwoChoiceButtons
                  options={[
                    { label: '余额兑换码', value: 'balance' },
                    { label: '模型代金券', value: 'model_voucher' },
                  ]}
                />
              </Form.Item>
            </div>
          </section>

          {/* Section 2: 适用模型与折扣 */}
          {codeType === 'model_voucher' && (
            <section className="rg-section">
              <div className="rg-section-head">
                <div className="rg-section-title">适用模型与折扣</div>
                <div className="rg-page-desc">选择该代金券可抵扣的模型，已选 {selectedMids.length} 个。</div>
              </div>
              <div className="rg-section-body">
                <div
                  style={{
                    padding: '8px 10px',
                    marginBottom: 10,
                    borderRadius: 6,
                    background: 'var(--ant-color-fill-quaternary)',
                    border: '1px solid var(--ant-color-border-secondary)',
                  }}
                >
                  <Row gutter={12} align="middle">
                    <Col xs={24} sm={8}>
                      <Form.Item
                        name="voucher_discount"
                        label="券折扣倍率"
                        extra="例如 0.85 代表 8.5 折"
                        style={{ marginBottom: 0 }}
                      >
                        <InputNumber
                          min={0.01}
                          max={2}
                          step={0.05}
                          precision={3}
                          style={{ width: '100%' }}
                          suffix="x"
                        />
                      </Form.Item>
                    </Col>
                    <Col xs={24} sm={16}>
                      <div style={{ fontSize: 12, lineHeight: 1.5, color: 'var(--ant-color-text-secondary)' }}>
                        <div>
                          <Text strong style={{ fontSize: 12 }}>折扣生效规则：</Text>
                          当前统一倍率预览为{' '}
                          <Text strong style={{ fontSize: 12 }}>{formatZhe(voucherDiscount)}</Text>
                        </div>
                        <div>计费时仍受模型全站最低限价保护。</div>
                      </div>
                    </Col>
                  </Row>
                </div>
                <ModelSelector
                  selectedMids={selectedMids}
                  onSelectionChange={setSelectedMids}
                  allowDuplicateModelId={true}
                  isLightTheme={isLight}
                  title="选择适用模型"
                />
              </div>
            </section>
          )}

          {/* Section 3: 面额与数量 */}
          <section className="rg-section">
            <div className="rg-section-head">
              <div className="rg-section-title">面额与数量</div>
            </div>
            <div className="rg-section-body">
              <Row gutter={12}>
                <Col xs={24} sm={codeType === 'model_voucher' ? 8 : 12}>
                  <Form.Item
                    name="quota"
                    label={`单码面额 (${currencySymbol})`}
                    rules={[{ required: true, message: '请输入面额' }]}
                    style={{ marginBottom: 0 }}
                  >
                    <InputNumber min={0.01} step={1} precision={4} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                {codeType === 'model_voucher' && (
                  <Col xs={24} sm={8}>
                    <Form.Item
                      name="worth_quota"
                      label={`参考面值 (${currencySymbol})`}
                      extra="仅作展示参考"
                      style={{ marginBottom: 0 }}
                    >
                      <InputNumber min={0} precision={4} style={{ width: '100%' }} placeholder="可选" />
                    </Form.Item>
                  </Col>
                )}
                <Col xs={24} sm={codeType === 'model_voucher' ? 8 : 12}>
                  <Form.Item name="count" label="生成数量 (1–500)" rules={[{ required: true }]} style={{ marginBottom: 0 }}>
                    <InputNumber min={1} max={500} precision={0} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
              </Row>
            </div>
          </section>

          {/* Section 4: 生效与有效期 */}
          <section className="rg-section">
            <div className="rg-section-head">
              <div className="rg-section-title">生效与有效期</div>
            </div>
            <div className="rg-section-body">
              <Form.Item name="effective_immediately" label="生效时间" rules={[{ required: true }]}>
                <TwoChoiceButtons
                  options={[
                    { label: '立即生效', value: true },
                    { label: '定时生效', value: false },
                  ]}
                />
              </Form.Item>
              {effectiveNow === false && (
                <Form.Item
                  name="starts_at"
                  label="开始生效时间"
                  rules={[{ required: true, message: '请选择开始时间' }]}
                >
                  <QuickTimeInput
                    baseTime={dayjs()}
                    disabledDate={(current) => Boolean(current) && current < dayjs().startOf('day')}
                    placeholder="选择开始生效时间"
                  />
                </Form.Item>
              )}
              <Form.Item name="permanent" label="兑换码有效期" rules={[{ required: true }]}>
                <TwoChoiceButtons
                  options={[
                    { label: '永久有效', value: true },
                    { label: '设置过期时间', value: false },
                  ]}
                />
              </Form.Item>
              {permanent === false && (
                <Form.Item
                  name="expires_at"
                  label="过期时间"
                  rules={[{ required: true, message: '请选择过期时间' }]}
                >
                  <QuickTimeInput
                    baseTime={baseForExpiry}
                    disabledDate={(current) => Boolean(current) && current < baseForExpiry.startOf('day')}
                    placeholder="选择过期时间"
                  />
                </Form.Item>
              )}
            </div>
          </section>

          {/* Section 5: 核销后有效期（仅模型代金券） */}
          {codeType === 'model_voucher' && (
            <section className="rg-section">
              <div className="rg-section-head">
                <div className="rg-section-title">核销后有效期</div>
              </div>
              <div className="rg-section-body">
                <Form.Item name="grant_permanent" label="代金券核销后" rules={[{ required: true }]}>
                  <TwoChoiceButtons
                    options={[
                      { label: '永久有效', value: true },
                      { label: '设置有效天数', value: false },
                    ]}
                  />
                </Form.Item>
                {grantPermanent === false && (
                  <Form.Item name="valid_days" label="有效天数" rules={[{ required: true, message: '请设置有效天数' }]}>
                    <GrantDurationInput />
                  </Form.Item>
                )}
              </div>
            </section>
          )}

          {/* Section 6: 核销次数规则 */}
          <section className="rg-section">
            <div className="rg-section-head">
              <div className="rg-section-title">核销次数规则</div>
            </div>
            <div className="rg-section-body">
              <Form.Item name="max_uses_limit" label="单码可用次数" extra="单个兑换码最多被核销的总次数。">
                <UsageLimitInput max={100000} />
              </Form.Item>
              <Form.Item name="per_user_limit_ctl" label="每人限领次数" extra="同一用户最多可使用该码的次数。">
                <UsageLimitInput max={10000} />
              </Form.Item>
            </div>
          </section>

          {/* Section 7: 领取门槛 */}
          <section className="rg-section">
            <div className="rg-section-head">
              <div className="rg-section-title">领取门槛</div>
              <div className="rg-page-desc">可按用户当前余额、消费或充值金额限制核销资格。</div>
            </div>
            <div className="rg-section-body">
              <Form.Item noStyle shouldUpdate>
                {() => {
                  const enabled = Boolean(form.getFieldValue('eligibility_enabled'));
                  const rows = [
                    { on: 'cond_min_balance_on', amount: 'cond_min_balance', label: '最低当前余额' },
                    { on: 'cond_month_spend_on', amount: 'cond_month_spend', label: '本月最低消费' },
                    { on: 'cond_total_spend_on', amount: 'cond_total_spend', label: '累计最低消费' },
                    { on: 'cond_month_recharge_on', amount: 'cond_month_recharge', label: '本月最低充值' },
                    { on: 'cond_total_recharge_on', amount: 'cond_total_recharge', label: '累计最低充值' },
                  ];
                  return (
                    <>
                      <Form.Item name="eligibility_enabled" label="门槛限制" rules={[{ required: true }]}>
                        <TwoChoiceButtons
                          options={[
                            { label: '不限制', value: false },
                            { label: '设置领取条件', value: true },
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
                          <Form.Item name="condition_match" label="条件匹配方式" rules={[{ required: true }]}>
                            <TwoChoiceButtons
                              options={[
                                { label: '满足全部条件', value: 0 },
                                { label: '满足任一条件', value: 1 },
                              ]}
                            />
                          </Form.Item>
                          {rows.map((row) => (
                            <Form.Item key={row.on} label={row.label}>
                              <GateAmount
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
            <Button size="small" onClick={backToList}>取消</Button>
            <Button size="small" type="primary" loading={submitting} onClick={() => form.submit()}>
              批量生成兑换码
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
          line-height: 32px;
          white-space: nowrap;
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
          .redemption-generate .rg-usage .ant-input-number {
            width: 100%;
            min-width: 64px;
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
