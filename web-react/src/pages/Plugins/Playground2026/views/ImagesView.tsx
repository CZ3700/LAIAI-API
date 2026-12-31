import { useCallback, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { Button } from 'antd';
import { EditOutlined, PictureOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { applyImageSpecialRequestPack } from '../../components/scheme/imageSpecialParams';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAsset } from '../services/pg2026Api';
import { buildImagePayload, imageTool } from '../services/mediaPayload';
import { isRelayContentUrl, mediaError, readImageResults, wasCanceled } from '../services/mediaResults';
import { storeImage } from '../services/studioWorks';
import { pendingDownloads, temporaryWork, type ImageDownload } from '../services/taskSettlement';
import { ModelField, ParameterField, PromptField } from '../media/Controls';
import { References } from '../media/References';
import { WorksStage } from '../media/WorksStage';
import { useHandoffSubmit, useIncoming, useStudioModel } from '../media/useStudioModel';

export default function ImagesView() {
  const { t } = useTranslation('studio');
  const navigate = useNavigate();
  const { modelsByType, storageConfigured, getSessionSignal, bumpAssetsVersion, refreshStorageStats, errorMappings, navModules } = usePlayground2026();
  const canEdit = navModules.some(m => m.id === 'image_edit' && m.enabled);
  const models = useMemo(() => modelsByType('image').filter(m => imageTool(m) === 'generate'
    && (canEdit || !m.endpoint?.endsWith('/edits'))), [modelsByType, canEdit]);
  const [prompt, setPrompt] = useState('');
  const [refs, setRefs] = useState<PGAsset[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [temporary, setTemporary] = useState<ImageDownload[]>([]);
  const onVisible = useCallback((works: PGAsset[]) => {
    setTemporary(prev => pendingDownloads(prev, works));
  }, []);
  const [recent, setRecent] = useState<number[]>([]);
  const lock = useRef(false);
  const incoming = useIncoming(h => {
    if (h.prompt != null) setPrompt(h.prompt);
    if (h.referenceAssets) setRefs(h.referenceAssets);
    else if (h.sourceAsset) setRefs([h.sourceAsset]);
  });
  const selection = useStudioModel(models, 'image', incoming);
  const { model, values, ready, missing } = selection;
  const fromEditor = incoming?.homeMode === 'edit_image' && !selection.overridden;
  const requiresImage = fromEditor || !!model?.endpoint?.endsWith('/edits');
  const max = requiresImage ? model?.max_reference_images || 1 : model?.max_reference_images ?? 1;
  const allowed = !!prompt.trim() || (values.auto_split_layers && refs.length > 0);

  const generate = async (supplied?: string[]) => {
    if (!model || !ready || missing || lock.current) return;
    const urls = supplied?.length ? supplied : refs.map(a => a.file_url);
    if (!prompt.trim() && !(values.auto_split_layers && urls.length)) return setError(t('media.needPrompt'));
    if (urls.some(isRelayContentUrl)) return setError(t('media.privateReference'));
    if (urls.length > max) return setError(t('media.limit', { number: max }));
    if (requiresImage && !urls.length) return setError(t('media.sourceRequired'));
    lock.current = true;
    setBusy(true);
    setError('');
    setTemporary([]);
    const signal = getSessionSignal();
    try {
      const text = prompt.trim() || t('media.splitInstruction');
      const payload = buildImagePayload(model, { ...values, prompt: text, image: urls });
      applyImageSpecialRequestPack(payload, model.image_special_params, values);
      const response = requiresImage
        ? await pgApi.editImages(payload, signal) : await pgApi.generateImages(payload, signal);
      const format = payload.output_format || 'png';
      const results = readImageResults(response, format);
      if (!results.length) throw new Error(mediaError(response, t('media.noResult')));
      const batch = 'image_' + Date.now();
      const downloads: ImageDownload[] = [];
      for (const [index, url] of results.entries()) {
        signal.throwIfAborted();
        try {
          const saved = await storeImage(url, {
            file_name: batch + '-' + (index + 1) + '.' + format, media_type: 'image', prompt: text,
            model_mid: model.mid, model_name: model.name, batch_id: batch,
            aspect_ratio: values.ratio || '', resolution: values.resolution || '',
            param_values: { ...values, reference_ids: refs.map(asset => asset.id) },
          }, storageConfigured, signal);
          if (saved) {
            setRecent(prev => [saved.id, ...prev]);
            if (temporaryWork(saved)) downloads.push({ id: saved.id, url });
          } else downloads.push({ url });
        } catch (e) {
          if (wasCanceled(e)) throw e;
          downloads.push({ url });
        }
      }
      setTemporary(downloads);
      if (downloads.some(link => !link.id)) setError(t('media.saveDownload'));
      else if (downloads.length) setError(t(storageConfigured ? 'media.temporaryLink' : 'media.temporaryNoStorage'));
      bumpAssetsVersion();
      void refreshStorageStats();
    } catch (e) {
      if (!wasCanceled(e)) setError(mediaError(e, t('media.generateFailed'), errorMappings));
    } finally {
      setBusy(false);
      lock.current = false;
    }
  };
  useHandoffSubmit(incoming, selection, () => void generate(incoming?.referenceUrls));

  return <div className="pg26-studio-split pgm-layout">
    <aside className="pg26-studio-panel">
      <div className="pg26-studio-panel-body">
        <div className="pgm-row">
          <h2>{t('media.images')}</h2>
          {canEdit && <Button type="text" icon={<EditOutlined />} onClick={() => navigate('/playground-2026/images?view=edit')}>{t('media.editor')}</Button>}
        </div>
        <ModelField selection={selection} disabled={busy} />
        <PromptField selection={selection} modality="image" value={prompt} onChange={setPrompt} disabled={busy} />
        {(max > 0 || refs.length > 0) && <References label={requiresImage ? t('media.imageSource') : t('media.imageRefs')} assets={refs} onChange={setRefs} type="image" limit={max} disabled={busy} />}
        <ParameterField selection={selection} disabled={busy} />
      </div>
      <div className="pg26-studio-panel-foot">
        {error && <p className="pgm-warning" role="alert">{error}</p>}
        <Button type="primary" block size="large" icon={<PictureOutlined />} onClick={() => void generate()}
          loading={busy} disabled={!ready || missing || !allowed || (requiresImage && !refs.length)}>{busy ? t('media.generating') : t('media.createImage')}</Button>
      </div>
    </aside>
    <WorksStage type="image" hasPreview={temporary.length > 0} recentIds={recent} onVisible={onVisible} onReuse={asset => setPrompt(asset.prompt)}>
      {temporary.length > 0 && <div className="pgm-temporary">{temporary.map(({ url }, i) =>
        <a key={i} href={url} target="_blank" rel="noreferrer" download={'image-' + (i + 1)}>
          <img src={url} alt={t('media.download')} />{t('media.download')}
        </a>)}</div>}
    </WorksStage>
  </div>;
}
