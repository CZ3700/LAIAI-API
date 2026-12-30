import type { PlaygroundModel } from '../../components/scheme/types';
import officialVoices from '../../components/scheme/data/doubaoTts2Voices.json';

export interface StudioVoiceItem {
  id: string;
  name: string;
  category?: string;
  gender?: string;
  sample_url?: string;
  tags?: string[];
}

const DOUBAO_TTS_VOICES: StudioVoiceItem[] = officialVoices.map(v => ({
  id: v.id, name: v.name, category: v.scene, gender: v.gender,
}));

export const QWEN_TTS_VOICES: StudioVoiceItem[] = [
  { id: 'qwen_longanhuan_3_1', name: '龙安欢 3.1', category: '通用', gender: '女声', tags: ['亲切', '自然'] },
  { id: 'qwen_zhiyue_3_1', name: '知悦 3.1', category: '配音', gender: '女声', tags: ['温柔', '叙事'] },
  { id: 'qwen_qingyang_3_1', name: '清扬 3.1', category: '通用', gender: '男声', tags: ['播报', '清晰'] },
  { id: 'qwen_wenrun_3_1', name: '温润男声 3.1', category: '有声', gender: '男声', tags: ['沉稳', '电台'] },
  { id: 'qwen_chuxia_3_1', name: '初夏 3.1', category: '角色', gender: '女声', tags: ['活力', '青春'] },
  { id: 'qwen_xinyue_3_1', name: '心悦 3.1', category: '客服', gender: '女声', tags: ['专业', '礼貌'] },
  { id: 'qwen_mochen_3_1', name: '墨尘 3.1', category: '角色', gender: '男声', tags: ['故事', '低沉'] },
  { id: 'qwen_lingxi_3_1', name: '灵溪 3.1', category: '教育', gender: '女声', tags: ['舒缓', '讲解'] },
];

export function getVoicesForCatalog(catalog?: string): StudioVoiceItem[] {
  if (String(catalog || '').toLowerCase().includes('qwen')) {
    return QWEN_TTS_VOICES;
  }
  return DOUBAO_TTS_VOICES;
}

export function voicesForModel(library: PlaygroundModel['voice_library'], catalog: string) {
  if (library?.enabled === false) return [];
  const base = library?.custom?.length && !library.catalog ? [] : getVoicesForCatalog(library?.catalog || catalog);
  const allowed = library?.allowlist?.length ? base.filter(v => library.allowlist!.includes(v.id)) : base;
  return [...new Map<string, StudioVoiceItem>([...allowed, ...library?.custom || []].map(v => [v.id, v])).values()];
}
