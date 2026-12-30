import { useEffect, useMemo, useRef, useState } from 'react';
import { App, Modal } from 'antd';
import { AudioLines, Mic, Plus, Square, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import type { PlaygroundModel } from '../../components/scheme/types';
import { usePlayground2026 } from '../context/Playground2026Context';
import { AssetThumb } from '../library/Media';
import { isRelayContentUrl } from '../services/mediaResults';
import AssetPickerModal from '../components/AssetPickerModal';
import { VoiceLibraryBrowser } from '../components/StudioPopovers';
import { resolveModelVoicePolicy } from '../components/homeModeConfig';
import { referenceSlots, setSlotAssets, slotTypes, type HomeModality, type Slot, type Slots } from './modes';
import { voicesForModel, type StudioVoiceItem } from './voices';

const labels: Record<Slot,string> = {
  refs:'references', first_frame:'firstFrame', last_frame:'lastFrame', source_video:'sourceVideo',
  source_image:'imageSource', ref_audio:'audioRefs', ref_image:'imageRefs',
};

export function ReferenceInputs({mode, model, assets, onChange}: {
  mode: HomeModality; model: PlaygroundModel; assets: Slots; onChange: (next: Slots) => void;
}) {
  const { t } = useTranslation('studio');
  const { message } = App.useApp();
  const [open,setOpen] = useState<Slot>();
  const slots = referenceSlots(mode,model);
  const max = (key:Slot) => key === 'refs' ? model.max_reference_images ?? (mode==='image' ? 1 : 4) : 1;
  const label = (key:Slot) => t('media.' + (mode==='image' ? 'imageRefs' : labels[key]));
  if (!slots.length) return null;
  return <div className="compose-refs">
    {slots.map(key=>{
      const chosen = assets[key] || [];
      return <div key={key} className="compose-slot">
        {chosen.map(asset=><div key={asset.id} className="compose-thumb">
          <AssetThumb asset={asset}/>
          <button type="button" aria-label={t('media.remove')+' · '+label(key)+' · '+asset.file_name}
            onClick={()=>onChange(setSlotAssets(assets,key,chosen.filter(a=>a.id!==asset.id)))}><X size={13}/></button>
        </div>)}
        {chosen.length < max(key) && <button type="button" className="compose-attach"
          onClick={()=>setOpen(key)}><Plus size={15}/>{label(key)}</button>}
      </div>;
    })}
    {open && <AssetPickerModal open title={label(open)} mediaFilter={mode==='image'?'image':slotTypes[open]}
      maxSelect={max(open)-(assets[open]?.length || 0)} multiple={max(open)>1} onClose={()=>setOpen(undefined)}
      onConfirm={selected=>{
        const usable = selected.filter(a=>a.file_url && !isRelayContentUrl(a.file_url));
        if (usable.length!==selected.length) message.warning(t('media.privateReference'));
        if (!usable.length) return;
        const current = assets[open] || [];
        onChange(setSlotAssets(assets,open,[...current,...usable.filter(a=>!current.some(b=>b.id===a.id))]));
      }}/>}
  </div>;
}

export function useVoice(model: PlaygroundModel | undefined, mode: HomeModality, id?: string) {
  const policy = resolveModelVoicePolicy(mode,model);
  const library = model?.voice_library;
  const voices = useMemo(()=>policy.visible ? voicesForModel(library,policy.catalog) : [],
    [library,policy.visible,policy.catalog]);
  const voice = voices.find(v=>v.id===id) ||
    (!policy.optional ? voices.find(v=>v.id===policy.defaultVoiceId) || voices[0] : undefined);
  return {voices,voice,optional:policy.optional};
}

export function VoicePicker({voices,voice,optional,onChoose}: ReturnType<typeof useVoice> & {
  onChoose:(id: string)=>void;
}) {
  const {t} = useTranslation('studio');
  const {message} = App.useApp();
  const {prefs,updatePrefs} = usePlayground2026();
  const favorites = new Set(prefs.favorite_voices);
  const [open,setOpen] = useState(false);
  const [playing,setPlaying] = useState<string|null>(null);
  const audio = useRef<HTMLAudioElement|null>(null);
  useEffect(()=>()=>{audio.current?.pause();audio.current=null;},[]);
  if (!voices.length) return null;
  const stop = () => {
    audio.current?.pause();
    audio.current=null;
    setPlaying(null);
  };
  const close = () => {stop();setOpen(false);};
  const select = (id:string) => {onChoose(id);close();};
  const audition = (v:StudioVoiceItem) => {
    stop();
    if (!v.sample_url || v.id===playing) return;
    const current = new Audio(v.sample_url);
    audio.current=current;
    setPlaying(v.id);
    current.onended=()=>{if (audio.current===current) stop();};
    void current.play().catch(()=>{
      if (audio.current===current) {
        stop();
        message.error(t('composer.voiceError'));
      }
    });
  };
  return <>
    <button type="button" className="compose-action compose-voice" onClick={()=>setOpen(true)}
      title={t('media.voices')} aria-haspopup="dialog"><AudioLines size={16}/><span>{voice?.name || t('media.voice')}</span></button>
    <Modal open={open} title={t('media.voices')} onCancel={close} width={680} centered destroyOnHidden
      className="pg26-theme-scope" footer={optional ? <button className="compose-action" onClick={()=>select('')}>{t('composer.none')}</button> : null}>
      <VoiceLibraryBrowser voices={voices} selectedVoiceId={voice?.id || ''} favoriteVoiceIds={favorites}
        playingVoiceId={playing} onSelectVoice={select} onAudition={audition}
        onToggleFavorite={id=>{
          if (favorites.has(id)) favorites.delete(id);
          else favorites.add(id);
          void updatePrefs({favorite_voices:[...favorites]});
        }}/>
    </Modal>
  </>;
}

interface Dictation {
  lang: string;
  start(): void;
  stop(): void;
  abort(): void;
  onend: () => void;
  onresult: (event:{results:{transcript:string}[][]})=>void;
  onerror: (event:{error:string})=>void;
}
type DictationSupport = { SpeechRecognition?: new () => Dictation; webkitSpeechRecognition?: new () => Dictation };

export function Dictate({append}: {append:(text:string)=>void}) {
  const {t,i18n} = useTranslation('studio');
  const {message} = App.useApp();
  const engine = useRef<Dictation|null>(null);
  const [active,setActive] = useState(false);
  useEffect(()=>()=>{
    const current=engine.current;
    engine.current=null;
    current?.abort();
  },[]);
  const support = window as DictationSupport;
  const API = support.SpeechRecognition || support.webkitSpeechRecognition;
  if (!API) return null;
  const toggle = () => {
    try {
      if (engine.current) {engine.current.stop();return;}
      const rec = new API();
      engine.current = rec;
      rec.lang = i18n.language === 'zh' ? 'zh-CN' : i18n.language;
      rec.onresult = e=>{
        const text=e.results[0]?.[0]?.transcript;
        if (engine.current===rec && text) append(text);
      };
      rec.onend = ()=>{if (engine.current===rec) {engine.current=null;setActive(false);}};
      rec.onerror = e=>{
        if (engine.current===rec && e.error!=='aborted') message.warning(t('composer.micError'));
        rec.onend();
      };
      rec.start();
      setActive(true);
    } catch {
      engine.current=null;
      setActive(false);
      message.warning(t('composer.micError'));
    }
  };
  const title=t(active?'composer.stop':'composer.dictate');
  return <button className="compose-action compose-mic" type="button" onClick={toggle} aria-label={title}
    aria-pressed={active} title={title}>{active?<Square size={16} fill="currentColor"/>:<Mic size={17}/>}</button>;
}
