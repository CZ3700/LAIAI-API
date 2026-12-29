// Public vendor names can differ from product names. Keep the API's provider
// IDs and model metadata intact, including when reading old catalog snapshots.
const alibabaName = '阿里巴巴';
const vendorNames = [
  alibabaName, '阿里', '阿里云', '阿里雲', '阿里百炼', '阿里百煉', '百炼', '百煉',
  'aliyun', 'alibaba', 'alibaba cloud', 'alibabacloud', 'bailian', 'dashscope',
];
const familyNames = ['通义千问', '通義千問', '通义', '通義', 'qwen'];

// Legacy provider links may use the old product name. A text search for
// Qwen, on the other hand, should not return every Wan model.
export function isAlibaba(name?: string, includeFamily = true) {
  const token = name?.trim().toLowerCase() || '';
  return vendorNames.includes(token) || (includeFamily && familyNames.includes(token));
}

type Provider = { name?: string; name_en?: string; logo?: string };
type Model = {
  name?: string;
  model_id?: string;
  provider_name?: string;
  provider_name_en?: string;
  provider_logo?: string;
  variants?: Model[];
};

export function publicProvider<T extends Provider>(provider: T): T {
  if (!isAlibaba(provider.name?.trim() || provider.name_en)) return provider;
  const logo = provider.logo?.trim();
  const standard = !logo || /^(?:qwen|bailian|alibaba|aliyun)(?:\.svg)?$/i.test(logo);
  return { ...provider, name: alibabaName, name_en: 'Alibaba', logo: standard ? 'alibabacloud' : provider.logo };
}

export function publicModel<T extends Model>(model: T): T {
  const provider = { name: model.provider_name, name_en: model.provider_name_en, logo: model.provider_logo };
  const brand = publicProvider(provider);
  if (brand === provider && !model.variants?.length) return model;
  return {
    ...model,
    provider_name: brand.name,
    provider_name_en: brand.name_en,
    provider_logo: brand.logo,
    ...(model.variants?.length && { variants: model.variants.map(publicModel) }),
  };
}

export function providerTerms(model: Model) {
  if (model.provider_name !== alibabaName) return [model.provider_name, model.provider_name_en];
  const qwen = /qwen|千问|千問/i.test([model.model_id, model.name].join(' '));
  return qwen ? vendorNames.concat(familyNames) : vendorNames;
}

export function providerMatches(model: Model, keyword: string) {
  return providerTerms(model).some(term => term?.toLowerCase().includes(keyword));
}
