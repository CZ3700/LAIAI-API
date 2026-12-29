import { apiExamples, formatApiCode } from '../Plugins/ModelMarketplace/modelApiExamples.ts';
import type { PortalModelItem, PortalTypeItem } from './usePortalData';

export type Client = 'cURL' | 'Python' | 'JavaScript';

// The public catalog may carry the classification on the variant or in its
// type table. Never guess a route from the ID or from a provider's name.
export function modelType(model: PortalModelItem, types: PortalTypeItem[]) {
  const type = types.find(item => String(item.id) === String(model.type_id));
  return {
    name: model.type_name?.trim() || type?.name,
    name_en: model.type_name_en?.trim() || type?.name_en,
  };
}

export function quickstartRequest({
  models, types, selected, client, protocol, baseUrl, greeting, scene,
}: {
  models: PortalModelItem[];
  types: PortalTypeItem[];
  selected: string;
  client: Client;
  protocol: string;
  baseUrl: string;
  greeting: string;
  scene: string;
}) {
  const model = selected ? models.find(item => item.model_id === selected) : undefined;
  const type = model && modelType(model, types);
  const options = apiExamples(model ? {
    ...model, type_name: type?.name, type_name_en: type?.name_en,
  } : { model_id: '' }, { greeting, scene });
  const example = options.find(option => option.name === protocol) ?? options[0];
  // The examples already include the protocol prefix (/v1 or /v1beta).
  const origin = baseUrl.replace(/\/$/, '').replace(/\/v1$/, '');
  const keyHref = model ? '/apikeys?' + new URLSearchParams({ model: model.model_id }) : '/apikeys';
  return {
    model, keyHref, options, example,
    method: example.payload ? 'POST' : 'GET',
    endpoint: origin + example.path,
    code: formatApiCode(client, origin, example),
  };
}
