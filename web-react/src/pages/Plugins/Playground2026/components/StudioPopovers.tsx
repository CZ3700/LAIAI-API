import { useState, type ReactNode } from 'react';
import { Input, Select } from 'antd';
import { Check, Heart, Pause, Play, Search, Sparkles, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import CatalogMark from '../../../Portal/CatalogMark';
import type { PlaygroundModel } from '../../components/scheme/types';
import type { StudioVoiceItem } from '../composer/voices';
import '../composer/choices.css';

export { getVoicesForCatalog, type StudioVoiceItem } from '../composer/voices';

export function ProviderMark({ name, modelId, size = 22 }: { name?: string; modelId?: string; size?: number }) {
  return <span className="studio-mark" aria-hidden="true">
    <CatalogMark model={{ name: name || '', model_id: modelId || '' }} size={size} />
  </span>;
}

export function AspectRatioGrid({options, value, onChange}: {
  options: string[]; value: string; onChange: (ratio: string) => void;
}) {
  const { t } = useTranslation('studio');
  return <div className="studio-ratios">
    {options.map(opt => {
      const [w,h] = opt.split(/:|x/).map(Number);
      const label = opt === 'adaptive' ? t('composer.adaptive')
        : /^(auto|smart)$/.test(opt) ? t('composer.smart') : opt;
      return <button key={opt} type="button" onClick={()=>onChange(opt)} aria-pressed={value===opt}>
        {w>0 && h>0 ? <svg width="19" height="19" viewBox="-10 -10 20 20" aria-hidden="true">
          <rect x={-8*w/Math.max(w,h)} y={-8*h/Math.max(w,h)} width={16*w/Math.max(w,h)}
            height={16*h/Math.max(w,h)} rx="1.5" stroke="currentColor" strokeWidth="1.35" fill="none"/>
        </svg> : <Sparkles size={17} aria-hidden="true"/>}
        <span>{label}</span>
      </button>;
    })}
  </div>;
}

type ModelPanelProps = {
  title?: string;
  models: PlaygroundModel[];
  activeModel?: PlaygroundModel;
  favoriteMids: Set<string>;
  onSelectModel: (mid: string) => void;
  onToggleFavorite: (mid: string) => void;
  onClose?: () => void;
  onReset?: () => void;
  onSavePreset?: () => void;
  isLocked?: boolean;
  renderParams?: () => ReactNode;
};

export function ModelSettingsPanel({
  title, models, activeModel, favoriteMids, onSelectModel, onToggleFavorite, onClose,
  onReset, onSavePreset, isLocked, renderParams,
}: ModelPanelProps) {
  const { t } = useTranslation('studio');
  const [filter,setFilter] = useState('');
  const [favorites,setFavorites] = useState(false);
  const query = filter.trim().toLowerCase();
  const shown = models.filter(m => (!favorites || favoriteMids.has(m.mid))
    && [m.model_id,m.name,m.mid,m.provider_name].some(s => s?.toLowerCase().includes(query)));
  const label = title || t('media.selectModel');
  return <div className="pg26-theme-scope studio-choice" role="group" aria-label={label}
    onKeyDown={e => { if (e.key === 'Escape' && !filter) onClose?.(); }}>
    <header><strong>{label}</strong>{onClose && <button type="button" aria-label={t('library.close')}
      onClick={onClose}><X size={17}/></button>}</header>
    <div className="studio-choice-search">
      <Input allowClear value={filter} onChange={e=>setFilter(e.target.value)}
        prefix={<Search size={15}/>} placeholder={t('composer.searchModel')} aria-label={t('composer.searchModel')} />
      <button type="button" aria-pressed={favorites} aria-label={t('library.favorites')} title={t('library.favorites')}
        onClick={()=>setFavorites(v=>!v)}><Heart size={16} fill={favorites?'currentColor':'none'}/></button>
    </div>
    <div className="studio-models">
      {shown.map(model=>{
        const active = model.mid===activeModel?.mid;
        const liked = favoriteMids.has(model.mid);
        return <div className="studio-model" key={model.mid} data-active={active}>
          <button type="button" onClick={()=>onSelectModel(model.mid)} aria-pressed={active}>
            <span className="studio-mark" aria-hidden="true"><CatalogMark model={model} size={23}/></span>
            <span>{model.name}<small>{model.model_id}</small></span>
            {active && <Check size={15}/>}
          </button>
          <button type="button" aria-pressed={liked} aria-label={t('media.favorite')+' · '+model.name}
            onClick={()=>onToggleFavorite(model.mid)}><Heart size={15} fill={liked?'currentColor':'none'}/></button>
        </div>;
      })}
      {!shown.length && <p role="status">{t('media.noItems')}</p>}
    </div>
    {renderParams && activeModel && !!activeModel.params?.length && <div className="studio-choice-extra">
      <header><strong>{t('media.settings')}</strong>
        {onReset && <button type="button" onClick={onReset}>{t('media.reset')}</button>}
        {onSavePreset && <button type="button" onClick={onSavePreset}>
          {isLocked ? t('composer.locked') : t('media.savePreset')}</button>}
      </header>
      {renderParams()}
    </div>}
  </div>;
}

export const ModelPickerCompactPanel = ModelSettingsPanel;

const scenes: Record<string,string> = {
  '通用':'general','配音':'dubbing','角色':'character','有声':'story','教育':'learning','客服':'service','多语种':'multilingual',
};

type VoiceProps = {
  voices: StudioVoiceItem[];
  selectedVoiceId: string;
  favoriteVoiceIds: Set<string>;
  playingVoiceId: string | null;
  onSelectVoice: (id:string) => void;
  onToggleFavorite: (id:string) => void;
  onAudition: (voice:StudioVoiceItem) => void;
  maxItems?: number;
};

export function VoiceLibraryBrowser({voices,selectedVoiceId,favoriteVoiceIds,playingVoiceId,
  onSelectVoice,onToggleFavorite,onAudition,maxItems}: VoiceProps) {
  const { t } = useTranslation('studio');
  const [search,setSearch] = useState('');
  const [scene,setScene] = useState('');
  const [gender,setGender] = useState('');
  const [favorites,setFavorites] = useState(false);
  const categories = Array.from(new Set(voices.map(v=>v.category).filter((s):s is string=>!!s)));
  const sceneLabel = (value:string) => scenes[value] ? t('composer.' + scenes[value]) : value;
  const filtered = voices.filter(v=>{
    if (favorites && !favoriteVoiceIds.has(v.id)) return false;
    if (scene && scene!==v.category) return false;
    if (gender && !(gender==='female'?/female|女/i:/^male|男/i).test(v.gender || '')) return false;
    return [v.name,v.id,sceneLabel(v.category || ''),...v.tags || []]
      .some(s => s.toLowerCase().includes(search.trim().toLowerCase()));
  });
  return <section className="studio-voice" aria-label={t('media.voices')}>
    <div className="studio-choice-search">
      <Input prefix={<Search size={15}/>} allowClear value={search} onChange={e=>setSearch(e.target.value)}
        aria-label={t('composer.voiceSearch')} placeholder={t('composer.voiceSearch')}/>
      <button type="button" aria-label={t('library.favorites')} title={t('library.favorites')} aria-pressed={favorites}
        onClick={()=>setFavorites(v=>!v)}><Heart size={16} fill={favorites?'currentColor':'none'}/></button>
    </div>
    <div className="studio-voice-filter">
      <Select value={scene} onChange={setScene} aria-label={t('composer.category')}
        options={[{label:t('composer.category')+' · '+t('library.all'),value:''},...categories.map(value=>({value,label:sceneLabel(value)}))]}/>
      <Select value={gender} onChange={setGender} aria-label={t('composer.gender')}
        options={['','female','male'].map(value=>({value,label:value?t('composer.'+value):t('composer.gender')+' · '+t('library.all')}))}/>
    </div>
    <div className="studio-voices">
      {filtered.slice(0,maxItems ?? filtered.length).map(v=>{
        const playing=playingVoiceId===v.id;
        const liked=favoriteVoiceIds.has(v.id);
        const selected=selectedVoiceId===v.id;
        return <div className="studio-model" key={v.id} data-active={selected}>
          <button type="button" aria-pressed={selected} onClick={()=>onSelectVoice(v.id)}>
            <span>{v.name}<small>{sceneLabel(v.category || '')}</small></span>{selected && <Check size={15}/>}
          </button>
          {v.sample_url && <button type="button" aria-label={t(playing?'composer.pause':'composer.listen')+' · '+v.name}
            onClick={()=>onAudition(v)}>{playing?<Pause size={15}/>:<Play size={15}/>}</button>}
          <button type="button" aria-label={t('media.favorite')+' · '+v.name} aria-pressed={liked}
            onClick={()=>onToggleFavorite(v.id)}><Heart size={15} fill={liked?'currentColor':'none'}/></button>
        </div>;
      })}
    </div>
    {!filtered.length && <p role="status">{t('media.noItems')}</p>}
  </section>;
}
