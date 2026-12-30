import { useState } from 'react';
import { Modal, Select, Switch } from 'antd';
import { useTranslation } from 'react-i18next';
import { getVoicesForCatalog } from '../composer/voices';
import {
  advancedChanges, currentOverride, readScheme, type ModelRow, type Override, type StudioConfig,
} from './settings';

type Props = {
  config: StudioConfig;
  row: ModelRow;
  apply: (change: Override) => void;
  close: () => void;
};

export function ModelSettings({ config, row, apply, close }: Props) {
  const { t } = useTranslation('studio');
  const current = currentOverride(config, row);
  const scheme = readScheme(config, row);
  const [features, setFeatures] = useState(current.feature_keys ?? []);
  const [image, setImage] = useState(current.image_special_params);
  const [voice, setVoice] = useState(current.voice_library);
  const voiceChoices = voice?.enabled ? getVoicesForCatalog(voice.catalog)
    .map(item => ({ label: item.name + ' · ' + item.id, value: item.id })) : [];
  const available = voice?.allowlist?.length
    ? voiceChoices.filter(item => voice.allowlist?.includes(item.value)) : voiceChoices;
  const special = scheme?.image_special_params;
  const sectionNames = { aspect_ratio: 'admin.ratioList', resolution: 'admin.resList' } as const;
  const sections = Object.keys(sectionNames) as (keyof typeof sectionNames)[];

  return (
    <Modal open width={560} title={t('admin.modelSettings') + ' · ' + row.display_name}
      onCancel={close} okText={t('admin.apply')} onOk={() => apply(advancedChanges(features, image, voice))}>
      <div className="studio-settings-grid studio-model-settings">
        <label>{t('admin.features')}
          <Select mode="tags" allowClear tokenSeparators={[',', '，']} value={features}
            onChange={setFeatures} placeholder={t('admin.inherit')} open={false} suffixIcon={null} />
        </label>
        {scheme?.type === 'image' && (
          <fieldset>
            <legend>{t('admin.imageSettings')}</legend>
            <label className="studio-toggle-row">
              <Switch checked={!!image} onChange={checked => setImage(checked ? { enabled: true, ...special } : undefined)} />
              {t('admin.override')}
            </label>
            {image && <label className="studio-toggle-row">
              <Switch checked={!!image.enabled} onChange={enabled => setImage({ ...image, enabled })} />
              {t('admin.visible')}
            </label>}
            {image?.enabled && <>
              <label className="studio-toggle-row">
                <Switch checked={image.required !== false} onChange={required => setImage({ ...image, required })} />
                {t('admin.required')}
              </label>
              {sections.map(key => {
                const section = image[key];
                if (!section?.enabled) return null;
                const options = [...new Set([...(special?.[key]?.options || []), ...(section.options || [])])];
                if (!options.length) return null;
                return <label key={key}>{t(sectionNames[key])}
                  <Select mode="multiple" value={section.options || []} options={options.map(value => ({ value }))}
                    onChange={(values: string[]) => {
                      if (!values.length) return;
                      const fallback = section.default && !values.includes(section.default) ? values[0] : section.default;
                      setImage({ ...image, [key]: { ...section, options: values, default: fallback } });
                    }} />
                </label>;
              })}
            </>}
          </fieldset>
        )}
        {scheme?.type === 'audio' && scheme.endpoint !== '/v1/audio/transcriptions' && (
          <fieldset>
            <legend>{t('admin.voiceSettings')}</legend>
            <label className="studio-toggle-row">
              <Switch checked={!!voice} onChange={checked => setVoice(checked ? {
                enabled: true, catalog: 'doubao_tts_2', ...scheme.voice_library,
              } : undefined)} />
              {t('admin.override')}
            </label>
            {voice && <label className="studio-toggle-row">
              <Switch checked={!!voice.enabled} onChange={enabled => setVoice({ ...voice, enabled })} />
              {t('admin.visible')}
            </label>}
            {voice?.enabled && <>
              <label>{t('admin.voiceCatalog')}
                <Select value={voice.catalog || 'doubao_tts_2'}
                  options={[{ value: 'doubao_tts_2', label: 'Doubao 2.0' }, { value: 'qwen_tts_3', label: 'Qwen 3.1' }]}
                  onChange={catalog => setVoice({ ...voice, catalog, allowlist: undefined, default: undefined })} />
              </label>
              <label>{t('admin.allowedVoices')}
                <Select mode="multiple" showSearch={{ optionFilterProp: 'label' }} allowClear
                  placeholder={t('admin.allVoices')} value={voice.allowlist || []} options={voiceChoices}
                  onChange={(allowlist: string[]) => setVoice({
                    ...voice, allowlist, default: !allowlist.length || allowlist.includes(voice.default || '') ? voice.default : undefined,
                  })} />
              </label>
              <label>{t('admin.defaultVoice')}
                <Select showSearch={{ optionFilterProp: 'label' }} value={voice.default || undefined}
                  allowClear options={available} onChange={id => setVoice({ ...voice, default: id })} />
              </label>
            </>}
          </fieldset>
        )}
      </div>
    </Modal>
  );
}
