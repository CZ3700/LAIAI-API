import { toDisplayLocale } from '../../utils/language';
import { Form, InputNumber, Switch } from 'antd';
import { useTranslation } from 'react-i18next';
import { billingLabels } from './billingI18n';
import { activeFactor, hasLegacySchedule, modelMultiplier, validMultiplier } from './modelEditor';

const controls = ['site', 'global'] as const;

export default function ModelMultipliers({ legacy }: { legacy?: string }) {
  const { t, i18n } = useTranslation();
  const form = Form.useFormInstance();
  const values = {
    site_discount_enabled: Form.useWatch('site_discount_enabled', form),
    site_discount: Form.useWatch('site_discount', form),
    global_discount_enabled: Form.useWatch('global_discount_enabled', form),
    global_discount: Form.useWatch('global_discount', form),
  };
  const number = new Intl.NumberFormat(toDisplayLocale(i18n.language), { maximumFractionDigits: 12 });
  const valid = controls.every(key => !values[`${key}_discount_enabled`] || validMultiplier(values[`${key}_discount`]));
  return (
    <section className="model-factors" aria-label={t('models.model_multiplier')}>
      {controls.map(key => {
        const enabled = `${key}_discount_enabled` as const;
        const field = `${key}_discount` as const;
        const label = t(`models.${key}_factor`);
        return (
          <div key={key} className="model-factor-row">
            <Form.Item name={enabled} label={label} valuePropName="checked" htmlFor={undefined}>
              <Switch aria-label={label} />
            </Form.Item>
            <Form.Item
              name={field}
              dependencies={[enabled]}
              rules={[({ getFieldValue }) => ({
                async validator(_, rate) {
                  if (getFieldValue(enabled) && !validMultiplier(rate)) throw new Error(t('models.factor_range'));
                },
              })]}
            >
              <InputNumber stringMode disabled={!values[enabled]} aria-label={label} step={0.05} placeholder="1" />
            </Form.Item>
          </div>
        );
      })}
      <div className="model-factor-summary" aria-live="polite">
        {t('models.model_multiplier')}
        <strong>{valid ? [
          number.format(activeFactor(values.site_discount_enabled, values.site_discount)),
          '×', number.format(activeFactor(values.global_discount_enabled, values.global_discount)),
          '=', number.format(modelMultiplier(values)),
        ].join(' ') : '—'}</strong>
      </div>
      <p>{t('models.factor_note')}</p>
      {hasLegacySchedule(legacy) && (
        <p className="billing-scope">{billingLabels(i18n.language).scheduleScope}</p>
      )}
    </section>
  );
}
