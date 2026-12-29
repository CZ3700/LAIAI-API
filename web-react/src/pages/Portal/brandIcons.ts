// Match whole family names or versioned prefixes (e.g. Wan3 and GPT4o).
// A provider name placed before a model ID wins when the two differ.
const families: Record<string, string[]> = {
  openai: ['chatgpt', 'gpt', 'sora', 'dall-e', 'whisper', 'text-embedding-ada', 'text-embedding-3'],
  gemini: ['google', 'veo', 'imagen', 'gemma', '谷歌'],
  claude: ['anthropic'], grok: ['xai'], deepseek: ['深度求索'],
  doubao: ['volc', 'volcengine', 'modelark', 'ark', 'bytedance', 'byteplus', 'seedream',
    'seed-tts', 'seed-audio', '字节', '字節', '火山引擎', '豆包'],
  seedance: [], jimeng: ['dreamina', '即梦', '即夢'],
  qwen: ['ali', 'aliyun', 'alibaba', 'alibabacloud', 'bailian', 'dashscope', '通义', '通義', '千问', '千問', '阿里', '百炼', '百煉'],
  wan: ['happywan', 'wanx', '万相', '萬相'],
  minimax: ['hailuo', 'abab', '海螺'], kimi: ['moonshot', '月之暗面'],
  glm: ['zhipu', 'zai', 'chatglm', 'cogview', 'cogvideo', '智谱', '智譜'],
  kling: ['kuaishou', '可灵', '可靈', '快手'], vidu: [], spark: ['讯飞', '訊飛'],
  tencent: ['tencentcloud', 'qcloud', '腾讯', '騰訊'], hunyuan: ['混元'],
  baichuan: ['百川'], baidu: ['百度', '文心'], stepfun: ['阶跃星辰', '階躍星辰'],
  sensenova: ['商汤', '商湯', '日日新'], yi: ['零一万物', '零一萬物'],
  meta: ['llama'], mistral: [], cohere: [], stability: [], midjourney: ['niji'],
  magic: ['magi'], flux: ['black-forest'], runway: [], suno: ['chirp'], udio: [],
};

const aliases = new Map<string, string>();
for (const [brand, names] of Object.entries(families)) {
  for (const name of [brand, ...names]) aliases.set(name, brand);
}
const names = [...aliases.keys()];
const latin = names.filter(name => /^[a-z]/.test(name)).join('|');
const chinese = names.filter(name => !/^[a-z]/.test(name)).join('|');
const brandPattern = new RegExp('(?:^|[^a-z0-9])(?:(o[134])(?![0-9])|(' + latin + '))(?![a-z])|(' + chinese + ')');

export function resolveBrandKey(hint?: string) {
  const match = hint?.toLowerCase().match(brandPattern);
  if (!match) return '';
  return match[1] ? 'openai' : aliases.get(match[2] || match[3]) || '';
}

const builtInSlugs: Record<string, string> = { seedance: 'bytedance', wan: 'alibabacloud', glm: 'zai' };
const iconPath = (name: string) => '/assets/icons/lobe/' + name + '.svg';
export const defaultIcon = iconPath('default-model');

export function catalogIconSource(
  logo?: string | null, providerLogo?: string | null, hint?: string | null,
  withVersion: (src: string) => string = src => src,
) {
  for (const candidate of [logo, providerLogo]) {
    const value = candidate?.trim();
    if (!value) continue;
    if (/^(?:https?:\/\/|\/|data:image\/)/i.test(value)) return withVersion(value);
    const slug = value.replace(/\.svg$/i, '');
    if (!/^[\w-]+$/.test(slug)) continue;
    const lower = iconPath(slug.toLowerCase());
    const src = withVersion(lower);
    if (src === lower && slug !== slug.toLowerCase()) {
      const original = iconPath(slug);
      const custom = withVersion(original);
      if (custom !== original) return custom;
    }
    return src;
  }
  const brand = resolveBrandKey(hint || logo || providerLogo || '');
  return withVersion(brand ? iconPath(builtInSlugs[brand] || brand) : defaultIcon);
}
