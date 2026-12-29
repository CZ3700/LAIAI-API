import { useTranslation } from 'react-i18next';
import { Button, Input, Select, Switch } from 'antd';
import { DeleteOutlined } from '@ant-design/icons';
import { parseForwardConfig } from './modelEditor';
import { authTypes, rewriteList, updateRewrite, routingIssue } from './forwardConfig';
import { cascadeIssue, cascadeEnabled, updateConfig, type RuleConfig } from './cascadeConfig';
import CascadeFields from './CascadeFields';

type Props = {
  value?: string;
  id?: string;
  onChange?: (value: string) => void;
  onBlur?: () => void;
  video: boolean;
  image: boolean;
  showCascade: boolean;
  mobile: boolean;
};

const token = (value: unknown) => typeof value === 'string' ? value : '';
const enabled = (value: unknown) => ['true', '1'].includes(String(value).toLowerCase());

export function ForwardHelp() {
  const { t } = useTranslation();
  return (
    <div className="rule-help">
      <p>{t('models.forward_helpText')}</p>
      {[
        ['target_type · auth_type', 'route_auth'],
        ['path_rewrites · path_rewrite', 'route_paths'],
        ['path_accept · path_passthrough', 'route_direct'],
        ['poll_path · cancel_path', 'route_task'],
        ['asset_convert · asset_convert_ns · content_to_prompt', 'route_asset'],
        ['is_cascade · cascade_version · res_scene', 'cascade_help'],
        ['res_mul · res_base · res_enhance · res_enhance_enabled', 'tier_help'],
        ['res_short_edge_px · res_concurrency', 'route_tier'],
      ].map(([params, key]) => <div key={params}><code>{params}</code><p>{t('ui_models.' + key)}</p></div>)}
    </div>
  );
}

// Keep the visual controls and raw editor on one Form value. Changes made in
// either view are visible in the other immediately. Never reset invalid drafts.
export default function ForwardFields({ id, value = '', onChange, onBlur, video, image, showCascade, mobile }: Props) {
  const { t } = useTranslation();
  const label = (key: string) => t('ui_models.' + key);
  const config = parseForwardConfig(value);
  const put = (next: RuleConfig) => onChange?.(JSON.stringify(next, null, 2));
  const set = (key: string, value: unknown) => { if (config) put(updateConfig(config, key, value)); };
  const pairs = config ? rewriteList(config) : [];
  const problem = config && (routingIssue(config) || cascadeIssue(config));
  return (
    <div className="rule-fields">
      {config && <>
        <section className="rule-section">
          <div className="rule-pair">
            <label>{label('target_protocol')}
              <Input placeholder="openai" value={token(config.target_type)} onChange={e => set('target_type', e.target.value)} />
            </label>
            <label>{label('auth')}
              <Select aria-label={label('auth')} allowClear value={token(config.auth_type).toLowerCase() || undefined}
                placeholder={label('protocol_default')} options={authTypes.map(value => ({ value, label: value }))}
                onChange={value => set('auth_type', value)} />
            </label>
          </div>
          <div className="rule-heading">
            <strong>{label('rewrites')}</strong>
            <Button onClick={() => put(updateRewrite(config, pairs.length, { old: '', new: '' }))}>{label('add_path')}</Button>
          </div>
          {pairs.map((row, index) => (
            <div className="rule-rewrite" key={index}>
              <label>{label('client_path')}
                <Input value={token(row.old)} placeholder="/v1/chat/completions"
                  onChange={e => put(updateRewrite(config, index, { old: e.target.value }))} />
              </label>
              <label>{label('target_path')}
                <Input value={token(row.new)} placeholder="/v1/messages"
                  onChange={e => put(updateRewrite(config, index, { new: e.target.value }))} />
              </label>
              <Button type="text" aria-label={t('common.remove') + ' ' + (index + 1)}
                icon={<DeleteOutlined />} onClick={() => put(updateRewrite(config, index))} />
            </div>
          ))}
          <div className="rule-pair">
            <label>{t('models.forward_poll')}
              <Input placeholder="/v1/tasks/{task_id}" value={token(config.poll_path)}
                onChange={e => set('poll_path', e.target.value)} />
            </label>
            <label>{label('cancel_path')}
              <Input placeholder="/v1/tasks/{task_id}/cancel" value={token(config.cancel_path)}
                onChange={e => set('cancel_path', e.target.value)} />
            </label>
          </div>
          <p className="rule-caption">{label('route_task')}</p>
          {video && <details className="rule-video">
            <summary>{label('video_options')}</summary>
            {(['content_to_prompt', 'asset_convert'] as const).map(field => (
              <div key={field} className="rule-heading">
                {label(field)}
                <Switch checked={enabled(config[field])} aria-label={label(field)} onChange={value => set(field, value)} />
              </div>
            ))}
            {enabled(config.asset_convert) && <label>{label('asset_namespace')}
              <Select aria-label={label('asset_namespace')} value={token(config.asset_convert_ns) || 'asset_manager'}
                options={['asset_manager', 'asset_manager_intl'].map(value => ({ label: value, value }))}
                onChange={value => set('asset_convert_ns', value)} />
            </label>}
          </details>}
          {image && ['image_options', 'gpt_options_enabled', 'allowed_qualities', 'allowed_resolutions', 'max_ref_images',
            'min_pixels', 'max_pixels', 'auto_downgrade', 'max_aspect_ratio', 'step'].some(k => config[k] != null)
            && <p className="rule-caption">{label('image_legacy')}</p>}
        </section>
        {showCascade && (video || cascadeEnabled(config)) && <CascadeFields config={config} onChange={put} />}
      </>}
      <div className="rule-heading">
        <label htmlFor={id}>{t('models.forward_config')}</label>
        {config && <Button type="text" onClick={() => put(config)}>{label('format')}</Button>}
      </div>
      <Input.TextArea id={id} className="forward-config" rows={mobile ? 7 : 10} value={value}
        onChange={e => onChange?.(e.target.value)} onBlur={onBlur} spellCheck={false} placeholder="{}"
        aria-invalid={!config || !!problem} aria-label={t('models.forward_config')} />
    </div>
  );
}
