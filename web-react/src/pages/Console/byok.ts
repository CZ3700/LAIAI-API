// Accepted provider IDs are the intersection of the BYOK allowlist and the
// registered relay profiles. The public console cannot call /admin/providers.
export const byokProviders = {
  openai: 'OpenAI',
  anthropic: 'Anthropic',
  gemini: 'Google Gemini',
  azure: 'Azure OpenAI',
  groq: 'Groq',
  mistral: 'Mistral',
  xai: 'xAI',
  deepseek: 'DeepSeek',
  moonshot: 'Moonshot',
  zhipu: 'Zhipu GLM',
  minimax: 'MiniMax',
  siliconflow: 'SiliconFlow',
  volcengine: 'Volcengine',
  modelark: 'BytePlus ModelArk',
};

export function byokModels(raw = '') {
  return Array.from(new Set(raw.split(/[,，\r\n]/).map(id => id.trim()).filter(Boolean)));
}

export interface ByokValues {
  name?: string;
  provider: string;
  api_key: string;
  base_url?: string;
  models: string;
}

export function byokPayload(values: ByokValues) {
  return {
    name: values.name?.trim() || '',
    provider: values.provider,
    base_url: values.base_url?.trim() || '',
    api_key: values.api_key.trim(),
    models: byokModels(values.models),
  };
}
