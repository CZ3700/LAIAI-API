import { useEffect, useMemo, useRef, useState } from 'react';
import { Button, Select } from 'antd';
import { AudioOutlined, CopyOutlined, DownloadOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAsset } from '../services/pg2026Api';
import { audioFiles, audioRequest, seedAudioMode, type RemoteOutput } from '../services/audioGeneration';
import { audioMode, type AudioMode } from '../services/mediaPayload';
import { isRelayContentUrl, mediaError, safeMediaUrl, wasCanceled } from '../services/mediaResults';
import { storeGeneratedFile, storeRemoteMedia } from '../services/studioWorks';
import { temporaryWork } from '../services/taskSettlement';
import { voicesForModel } from '../composer/voices';
import { VoiceLibraryBrowser, type StudioVoiceItem } from '../components/StudioPopovers';
import { resolveModelVoicePolicy } from '../components/homeModeConfig';
import { ModelField, ParameterField } from '../media/Controls';
import { References } from '../media/References';
import { WorksStage } from '../media/WorksStage';
import { useHandoffSubmit, useIncoming, useStudioModel } from '../media/useStudioModel';

const modes: AudioMode[] = ['tts', 'generate', 'transcribe'];
const styles = ['score', 'rain', 'guitar', 'electronic', 'podcast'];

type AudioResult = ReturnType<typeof audioFiles> | RemoteOutput[];

function AudioPreview({ result }: { result: AudioResult }) {
  const { t } = useTranslation('studio');
  const [links, setLinks] = useState<{ url: string; download: string }>();
  useEffect(() => {
    if (Array.isArray(result)) return;
    const url = URL.createObjectURL(result.preview);
    const download = result.file === result.preview ? url : URL.createObjectURL(result.file);
    setLinks({ url, download });
    return () => {
      URL.revokeObjectURL(url);
      if (url !== download) URL.revokeObjectURL(download);
    };
  }, [result]);
  return <div className="pgm-stack pgm-result">
    <div className="pgm-row">
      <strong>{t('media.latest')}</strong>
      {!Array.isArray(result) && links && <a href={links.download} download={result.file.name}>
        <DownloadOutlined /> {t('media.download')}{result.file !== result.preview && ' PCM'}
      </a>}
    </div>
    {Array.isArray(result) ? result.map(({ type, url }) => (
      <div className="pgm-stack" key={url}>
        {type === 'video' ? <video src={url} controls playsInline /> : <audio controls src={url} />}
        <a href={url} rel="noreferrer" target="_blank" download><DownloadOutlined /> {t('media.download')}</a>
      </div>
    )) : links && <>
      <audio controls src={links.url} />
      {result.file !== result.preview && <small>{t('media.pcmHint')}</small>}
    </>}
  </div>;
}

export default function AudiosView() {
  const { t } = useTranslation('studio');
  const { modelsByType, getSessionSignal, prefs, updatePrefs, storageConfigured, errorMappings, bumpAssetsVersion, refreshStorageStats } = usePlayground2026();
  const audioModels = useMemo(() => modelsByType('audio'), [modelsByType]);
  const [selectedMode, setMode] = useState<AudioMode | null>(null);
  const mode = selectedMode || (audioModels[0] && audioMode(audioModels[0])) || 'tts';
  const models = useMemo(() => audioModels.filter(m => audioMode(m) === mode), [audioModels, mode]);
  const [text, setText] = useState('');
  const [tags, setTags] = useState<string[]>([]);
  const [refs, setRefs] = useState<PGAsset[]>([]);
  const [latest, setLatest] = useState<AudioResult | null>(null);
  const [source, setSource] = useState<File | null>(null);
  const [transcript, setTranscript] = useState('');
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const lock = useRef(false);
  const audition = useRef<HTMLAudioElement | null>(null);
  const [playing, setPlaying] = useState<string | null>(null);
  const incoming = useIncoming(h => {
    const chosen = audioModels.find(m => m.mid === h.modelMid);
    if (chosen) setMode(audioMode(chosen));
    else if (h.audioSubMode) setMode(h.audioSubMode);
    if (h.prompt != null) setText(h.prompt);
    if (h.referenceAssets || h.homeMode) setRefs(h.referenceAssets || []);
    if (h.homeMode) setTags([]);
  });
  const selection = useStudioModel(models, mode === 'tts' ? 'tts' : 'audio_gen', incoming);
  const { model, values, ready, missing, patch } = selection;
  const isSTT = mode === 'transcribe';
  const generator = mode === 'generate';
  const policy = resolveModelVoicePolicy(generator ? 'audio_gen' : 'tts', model);
  const library = model?.voice_library;
  const voices = useMemo(() => voicesForModel(library, policy.catalog), [library, policy.catalog]);
  const seed = generator && seedAudioMode(model);
  const useVoice = !(seed && refs.some(r => r.media_type === 'image')) && !isSTT && !!model && policy.visible && library?.enabled !== false;
  const voice = useVoice ? voices.find(v => v.id === values.voice_id)
    || (!policy.optional ? voices.find(v => v.id === policy.defaultVoiceId) || voices[0] : undefined) : undefined;
  const favorites = useMemo(() => new Set(prefs.favorite_voices || []), [prefs.favorite_voices]);

  useEffect(() => {
    setPlaying(null);
    return () => { audition.current?.pause(); audition.current = null; };
  }, [model?.mid]);
  const listen = (item: StudioVoiceItem) => {
    audition.current?.pause();
    if (!item.sample_url || playing === item.id) {
      patch({ voice_id: item.id });
      setPlaying(null);
      return;
    }
    const sample = safeMediaUrl(item.sample_url);
    if (!sample) return;
    const audio = new Audio(sample);
    audition.current = audio;
    setPlaying(item.id);
    const stop = () => { if (audition.current === audio) setPlaying(null); };
    audio.onended = stop;
    audio.onerror = stop;
    void audio.play().catch(stop);
  };
  const toggleFavorite = (id: string) => {
    const next = new Set(favorites);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    void updatePrefs({ favorite_voices: [...next] });
  };

  const submit = async () => {
    if (!ready || missing || !model || lock.current) return;
    if (isSTT && (!source?.size || source.size > 10_000_000)) return setError(t('media.audioLimit'));
    if (!isSTT && !text.trim()) return setError(t('media.needPrompt'));
    if (useVoice && !policy.optional && !voice) return setError(t('media.noVoice'));
    if (generator && refs.some(a => isRelayContentUrl(a.file_url))) return setError(t('media.privateReference'));
    lock.current = true;
    setBusy(true);
    setError('');
    const signal = getSessionSignal();
    try {
      if (isSTT && source) {
        const form = new FormData();
        form.append('model', model.model_id);
        form.append('response_format', 'json');
        form.append('file', source);
        const response = await pgApi.transcribeAudio(form, signal);
        if (!response.text?.trim()) throw new Error(mediaError(response, t('media.noResult')));
        setTranscript(response.text);
        setCopied(false);
        return;
      }
      const prompt = generator && tags.length ? [text.trim(), ...tags.map(id => t('media.' + id))].join('\n') : text.trim();
      const payload = audioRequest(model, values, prompt, voice?.id, refs);
      const result = await pgApi.generateAudio(payload, generator ? 'generations' : 'speech', signal);
      const output = Array.isArray(result) ? result : audioFiles(result, payload);
      setLatest(output);
      const metadata = {
        prompt, model_mid: model.mid, model_name: model.name,
        param_values: { ...values, voice_id: voice?.id, reference_ids: generator ? refs.map(r => r.id) : [] },
      };
      if (Array.isArray(output)) {
        const saved = await Promise.allSettled(output.map(item =>
          storeRemoteMedia(item.url, { ...metadata, media_type: item.type }, storageConfigured, signal)));
        if (saved.some(item => item.status === 'rejected')) setError(t('media.saveDownload'));
        else if (saved.some(item => item.status === 'fulfilled' && temporaryWork(item.value))) setError(t('media.temporaryLink'));
      } else if (storageConfigured) {
        try {
          await storeGeneratedFile(output.preview, { ...metadata, media_type: 'audio' }, signal);
        } catch (error) {
          if (!wasCanceled(error)) setError(t('media.saveDownload'));
        }
      } else {
        setError(t('media.saveDownload'));
        return;
      }
      signal.throwIfAborted();
      bumpAssetsVersion();
      void refreshStorageStats();
    } catch (e) {
      if (!wasCanceled(e)) setError(mediaError(e, t('media.generateFailed'), errorMappings));
    } finally {
      lock.current = false;
      setBusy(false);
    }
  };
  useHandoffSubmit(incoming, selection, () => { if (!isSTT) void submit(); });

  const changeReference = (next: PGAsset[]) => setRefs(next);
  const copy = async () => {
    try { await navigator.clipboard.writeText(transcript); setCopied(true); }
    catch { setError(t('media.copyFailed')); }
  };
  return <div className="pg26-studio-split pgm-layout">
    <aside className="pg26-studio-panel">
      <div className="pg26-studio-panel-body">
        <h2>{t('media.audio')}</h2>
        <Select aria-label={t('media.audioMode')} value={mode} disabled={busy} onChange={next => {
          selection.select(''); setMode(next); setError(''); setRefs([]); setSource(null); setTranscript('');
        }} options={modes.map(value => ({ value, label: t('media.' + value), disabled: !audioModels.some(m => audioMode(m) === value) }))} />
        <ModelField selection={{ ...selection, select: mid => {
          if (mid !== model?.mid) { setRefs([]); setError(''); }
          selection.select(mid);
        } }} disabled={busy} />
        {isSTT ? <label className="pgm-stack">
          {t('media.sourceAudio')}
          <input type="file" accept="audio/*,.mp3,.wav,.m4a,.flac,.ogg,.webm" disabled={busy}
            onChange={e => { setSource(e.target.files?.[0] || null); setTranscript(''); setError(''); }} />
        </label> : <>
          <div className="pgm-stack">
            <div className="pgm-row">
              <label htmlFor="pgm-script">{generator ? t('media.soundPrompt') : t('media.script')}</label>
              <span className="pgm-hint">{t('media.characters', { number: Array.from(text).length })}</span>
            </div>
            <textarea id="pgm-script" className="pgm-input" rows={6} value={text} disabled={busy} onChange={e => setText(e.target.value)}
              placeholder={generator ? t('media.soundHint') : t('media.scriptHint')} />
          </div>
          {generator && <>
            <div className="pgm-chips">{styles.map(id => <button type="button" className="pgm-chip" key={id} disabled={busy}
              aria-pressed={tags.includes(id)} onClick={() => setTags(prev => prev.includes(id) ? prev.filter(k => k !== id) : [...prev, id])}>{t('media.' + id)}</button>)}</div>
            {seed === 'reference' && <References label={t('media.imageRefs')} type="image" limit={1} disabled={busy}
              assets={refs.filter(a => a.media_type === 'image')} onChange={changeReference} />}
            {seed !== 'legacy' && <References label={t('media.audioRefs')} type="audio" limit={1} disabled={busy}
              assets={refs.filter(a => a.media_type === 'audio')} onChange={changeReference} />}
          </>}
          {useVoice && <div className="pgm-stack">
            <label htmlFor="pgm-voice">{t('media.voice')}</label>
            <Select id="pgm-voice" value={voice?.id} showSearch optionFilterProp="label" disabled={busy} allowClear={policy.optional}
              onChange={id => patch({ voice_id: id || '' })} placeholder={t('media.optional')}
              options={voices.map(v => ({ value: v.id, label: v.name }))} />
          </div>}
          <ParameterField selection={selection} disabled={busy} />
        </>}
      </div>
      <div className="pg26-studio-panel-foot">
        {error && <p role="alert" className="pgm-warning">{error}</p>}
        <Button type="primary" size="large" block loading={busy} icon={<AudioOutlined />} onClick={submit}
          disabled={!ready || missing || (isSTT ? !source : !text.trim())}>
          {isSTT ? t('media.transcribe') : busy ? t('media.generating') : t('media.createAudio')}
        </Button>
      </div>
    </aside>
    {isSTT ? <section className="pg26-studio-stage pgm-stage">
      <div className="pgm-stage-bar"><h2>{t('media.transcript')}</h2>
        <Button icon={<CopyOutlined />} disabled={!transcript} onClick={copy}>{copied ? t('media.copied') : t('media.copy')}</Button>
      </div>
      <div className="pgm-scroll"><textarea className="pgm-input" readOnly aria-label={t('media.transcript')} value={transcript}
        placeholder={t('media.transcriptHint')} rows={12} /></div>
    </section> : <WorksStage type="audio" hasPreview={!!latest} onReuse={asset => setText(asset.prompt)}>
      {latest && <AudioPreview result={latest} />}
      {useVoice && voices.length > 0 && <details className="pgm-parameters" open>
        <summary>{t('media.voices')}<span>{voices.length}</span></summary>
        <VoiceLibraryBrowser voices={voices} selectedVoiceId={voice?.id || ''} favoriteVoiceIds={favorites}
          playingVoiceId={playing} onSelectVoice={id => patch({ voice_id: id })} onToggleFavorite={toggleFavorite}
          onAudition={listen} maxItems={voices.length} />
      </details>}
    </WorksStage>}
  </div>;
}
