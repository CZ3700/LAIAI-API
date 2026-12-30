import { useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { Button, Modal, Popover, Select, Spin } from 'antd';
import { AudioLines, ChevronDown, Clapperboard, Image as ImageIcon, RotateCw, SlidersHorizontal } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import useAuthStore from '../../../../store/auth';
import { userNavModuleDef } from '../../components/scheme/userNavModules';
import { usePlayground2026 } from '../context/Playground2026Context';
import { useStudioModel } from '../media/useStudioModel';
import { DynamicSchemeParams } from '../components/DynamicSchemeParams';
import { ModelPickerCompactPanel, ProviderMark } from '../components/StudioPopovers';
import { formatHomeParamSummary } from '../components/homeModeConfig';
import { Dictate, ReferenceInputs, VoicePicker, useVoice } from '../composer/Inputs';
import { availableTools, composerVideoMode, filterModelsForHomeMode, prepareCreation, type HomeModality, type Slots } from '../composer/modes';
import { Tide } from '../composer/Tide';
import originalIdeas from '../ideas/locales/zh.json';
import '../composer/home.css';

const icons = { image: ImageIcon, video: Clapperboard, audio: AudioLines };
const modeLabels = {
  image: 'media.images', video: 'media.videos', tts: 'media.tts', audio_gen: 'media.generate',
  edit_image: 'composer.editImage', edit_video: 'media.edit', video_extend: 'media.extend',
};
const hints = {
  image: 'media.imagePrompt', video: 'media.videoPrompt', tts: 'composer.readHint', audio_gen: 'media.soundPrompt',
  edit_image: 'composer.editHint', edit_video: 'composer.editVideoHint', video_extend: 'composer.extendHint',
};

function Ideas({mode, insert}: {mode:HomeModality; insert:(text:string)=>void}) {
  const { t } = useTranslation('studio');
  const { promptPresets } = usePlayground2026();
  const [offset,setOffset] = useState(0);
  const modality = mode==='tts' ? 'audio' : mode;
  const pool = promptPresets.filter(p=>p.modality===modality);
  if (!pool.length) return null;
  const originals: Record<string,string> = originalIdeas;
  return <div className="compose-ideas" role="group" aria-label={t('composer.examples')}>
    {pool.slice(0,3).map((_,i)=>{
      const item=pool[(i+offset)%pool.length];
      const key=item.id;
      const builtin=originals[key]===item.label && originals[key+'Text']===item.prompt;
      const label=builtin ? t('ideas.'+key,{defaultValue:item.label}) : item.label;
      const prompt=builtin ? t('ideas.'+key+'Text',{defaultValue:item.prompt}) : item.prompt;
      return <button type="button" key={key} title={prompt} onClick={()=>insert(prompt)}>{label}</button>;
    })}
    {pool.length>3 && <button type="button" aria-label={t('composer.shuffle')} title={t('composer.shuffle')}
      onClick={()=>setOffset(v=>(v+3)%pool.length)}><RotateCw size={15}/></button>}
  </div>;
}

function Settings({selection,close}: {selection:ReturnType<typeof useStudioModel>; close:()=>void}) {
  const {t} = useTranslation('studio');
  const {model,mode,values,patch,ready,save,reset,locked} = selection;
  const [busy,setBusy] = useState(false);
  const run = async (action:()=>Promise<void>) => {
    setBusy(true);
    try {await action();} finally {setBusy(false);}
  };
  return <Modal open title={t('media.settings')} onCancel={close} width={468} centered className="pg26-theme-scope"
    footer={<div className="compose-setting-actions">
      <Button type="text" disabled={busy} onClick={()=>run(reset)}>{t('media.reset')}</Button>
      <Button disabled={busy} onClick={()=>run(save)}>{t('media.savePreset')}</Button>
      <Button type="primary" disabled={busy} onClick={close}>{t('library.close')}</Button>
    </div>}>
    <div className="compose-settings">
      <div className="compose-setting-model"><ProviderMark name={model?.provider_name} modelId={model?.model_id}/>
        {model?.name}{locked && <small>{t('composer.locked')}</small>}</div>
      {!ready?<Spin/>:<fieldset disabled={busy}>
        <DynamicSchemeParams model={model} effectiveParams={model?.params || []}
          values={values} onChange={patch}/>
      </fieldset>}
    </div>
  </Modal>;
}

type Draft = { prompt?: string; modelMid?: string; references?: Record<string,Slots> };
function Composer({mode, draft, update}: {mode:HomeModality; draft:Draft; update:(change:Draft)=>void}) {
  const {t,i18n} = useTranslation('studio');
  const {models,favoriteModelMids,toggleFavoriteModel,openTool} = usePlayground2026();
  const list = useMemo(()=>filterModelsForHomeMode(models,mode),[models,mode]);
  const [initial] = useState(()=> draft.modelMid && list.some(m=>m.mid===draft.modelMid)
    ? {nonce:1,modelMid:draft.modelMid} : null);
  const selection = useStudioModel(list, mode, initial, mode.includes('video')
    ? current => composerVideoMode(mode, draft.references?.[current.mid] || {}) : undefined);
  const {model,values,ready} = selection;
  const [panel,setPanel] = useState<'model'|'settings'>();
  const textarea=useRef<HTMLTextAreaElement>(null);
  const submitted=useRef(false);
  const prompt=draft.prompt || '';
  const voices = useVoice(model,mode,values.voice_id);
  if (!model) return <p role="status">{t('media.noModel')}</p>;
  const assets = draft.references?.[model.mid] || {};
  const hasImageReference = !!assets.ref_image?.length;
  const creation=prepareCreation(mode,model,prompt,assets,values,hasImageReference ? undefined : voices.voice?.id);
  const reason='error' in creation ? creation.error : undefined;
  const message = reason && reason!=='needPrompt'
    ? t((reason==='invalidReference'||reason==='frameRequired' ? 'composer.' : 'media.')+reason) : '';
  const canSubmit=ready && !reason && !selection.missing;
  const submit=()=>{
    if (submitted.current || !canSubmit || 'error' in creation) return;
    submitted.current=true;
    openTool('/playground-2026/' + creation.view, creation.payload);
  };
  const hasSettings = !!model.params?.length || model.image_special_params?.enabled;
  const title=t('media.selectModel')+' · '+model.name;
  return <>
    <form className="compose-form" onSubmit={e=>{e.preventDefault();submit();}}>
      <ReferenceInputs key={model.mid} mode={mode} model={model} assets={assets}
        onChange={next=>update({references:{...draft.references,[model.mid]:next}})}/>
      <textarea aria-label={t('media.prompt')} ref={textarea} value={prompt} onChange={e=>update({prompt:e.target.value})}
        placeholder={t(hints[mode])} onKeyDown={e=>{
          if ((e.metaKey||e.ctrlKey) && e.key==='Enter' && !e.nativeEvent.isComposing && !e.repeat) {
            e.preventDefault();
            submit();
          }
        }}/>
      {message && <div className="compose-message" role="status">{message}</div>}
      {selection.failed && <div className="compose-message" role="alert">{t('media.presetLoadFailed')}
        <Button size="small" type="link" onClick={selection.retry}>{t('media.retry')}</Button></div>}
      <div className="compose-toolbar">
        <div className="compose-tools">
          <Popover open={panel==='model'} trigger="click" placement="bottomLeft" arrow={false} destroyOnHidden
            onOpenChange={open=>setPanel(open?'model':undefined)} classNames={{root:'pg26-pop-reset'}}
            content={<ModelPickerCompactPanel models={list} activeModel={model} favoriteMids={favoriteModelMids}
              onSelectModel={id=>{selection.select(id);update({modelMid:id});setPanel(undefined);}}
              onToggleFavorite={toggleFavoriteModel} onClose={()=>setPanel(undefined)}/>}>
            <button className="compose-action compose-model" type="button" title={title} aria-label={title}
              aria-expanded={panel==='model'}>
              <ProviderMark name={model.provider_name} modelId={model.model_id} size={20}/>
              <span>{model.name}</span><ChevronDown size={14}/>
            </button>
          </Popover>
          {hasSettings && <button type="button" className="compose-action compose-params"
            disabled={!ready} onClick={()=>setPanel('settings')} aria-haspopup="dialog" title={t('media.settings')}
            aria-label={t('media.settings')}>
            <SlidersHorizontal size={16}/><span>{ready && formatHomeParamSummary(mode,model,values).text}</span>
          </button>}
          {ready && !hasImageReference && <VoicePicker key={model.mid} {...voices} onChoose={id=>selection.patch({voice_id:id})}/>}
        </div>
        <div className="compose-submit">
          <Dictate key={i18n.language} append={text=>{
            const current = textarea.current?.value;
            update({prompt:current ? current+' '+text : text});
          }}/>
          <button type="submit" aria-keyshortcuts="Meta+Enter Control+Enter" className="compose-generate"
            disabled={!canSubmit}>{t('composer.create')}</button>
        </div>
      </div>
    </form>
    {panel==='settings' && <Settings selection={selection} close={()=>setPanel(undefined)}/>}
    <Ideas mode={mode} insert={text=>{update({prompt:text});textarea.current?.focus({preventScroll:true});}}/>
  </>;
}

export default function HomeView() {
  const { t } = useTranslation('studio');
  const user = useAuthStore(s=>s.user);
  const {models,navModules,loadingConfig} = usePlayground2026();
  const tools = useMemo(()=>availableTools(models,navModules),[models,navModules]);
  const [chosen,setChosen] = useState<HomeModality>();
  const [drafts,setDrafts] = useState<Partial<Record<HomeModality,Draft>>>({});
  const current=tools.find(g=>g.modes.some(m=>m===chosen)) || tools[0];
  const mode=current?.modes.find(m=>m===chosen) || current?.modes[0];
  const name=user?.nickname || user?.username;
  const links=navModules.filter(m=>m.enabled && m.id!=='home');
  return <div className="compose-page">
    <section className="compose-stage">
      <header className="compose-heading">
        <div>
          {name && <p>{t('composer.welcome',{name})}</p>}
          <h1>{t('composer.heading')}</h1>
        </div>
        <Tide/>
      </header>
      {loadingConfig ? <Spin/> : !mode ? <div className="compose-empty">
        <p>{t('media.noModel')}</p>
        {links.map(m=><Link key={m.id} to={userNavModuleDef(m.id).path}>
          {m.title || t(userNavModuleDef(m.id).i18nKey)}</Link>)}
        <Link to="/playground-2026/assets/all">{t('composer.browse')}</Link>
      </div> : <>
        <div className="compose-mode">
          <div className="compose-tabs" role="group" aria-label={t('composer.mode')}>
            {tools.map(group=>{
              const Icon=icons[group.id];
              return <button type="button" key={group.id} aria-pressed={group===current}
                onClick={()=>{if (group!==current) setChosen(group.modes[0]);}}>
                <Icon size={17} strokeWidth={1.6}/>{t('composer.'+group.id)}
              </button>;
            })}
          </div>
          {current.modes.length>1 && <Select variant="borderless" value={mode} aria-label={t('composer.mode')}
            onChange={setChosen} popupMatchSelectWidth={false} placement="bottomRight"
            options={current.modes.map(value=>({value,label:t(modeLabels[value])}))}/>}
        </div>
        <Composer key={mode} mode={mode} draft={drafts[mode] || {}}
          update={change=>setDrafts(old=>({...old,[mode]:{...old[mode],...change}}))}/>
      </>}
    </section>
  </div>;
}
