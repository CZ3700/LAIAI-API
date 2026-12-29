import { useState } from 'react';
import { useThemeStore } from '../../store/theme';
import SmartSvgIcon, { withLobeIconVersion } from '../../components/SmartSvgIcon';
import { ProviderBrandMark } from './ProviderBrandIcons';
import { catalogIconSource } from './brandIcons';
import { modelBrand, type PortalProviderItem } from './usePortalData';
import type { ModelIdentity } from './catalog';

// These vector marks have transparent backgrounds and can be printed as silhouettes.
const silhouettes = new Set([
  'gemini','bytedance','deepseek','claude','minimax','qwen','kimi','kling',
  'alibabacloud','doubao','volcengine','bailian','moonshot','anthropic',
]);

// Built-in product marks are monochrome. Keep custom provider uploads intact.
export function monochromeMark(src: string, size: number) {
  const key = /^\/assets\/icons\/lobe\/(openai|grok)\.svg$/i.exec(src)?.[1];
  return key ? <ProviderBrandMark hint={key} size={size} className="catalog-ink" /> : null;
}

// Accept the same site icon slugs and custom marks as the marketplace. Only the
// marks referenced by the live catalog are loaded, irrespective of library size.
export default function CatalogMark({model, provider, size = 22}: {
  model: ModelIdentity | PortalProviderItem; provider?: boolean; size?: number;
}) {
  const theme = useThemeStore(state => state.themeMode);
  const [missing, setMissing] = useState('');
  const isModel = 'model_id' in model;
  const hint = isModel ? modelBrand(model, provider) : model.name_en || model.name;
  const brandLogo = isModel ? model.provider_logo : model.logo;
  const source = catalogIconSource(provider ? null : model.logo, brandLogo, hint, withLobeIconVersion);
  const slug = /^\/assets\/icons\/lobe\/([\w-]+)\.svg$/i.exec(source)?.[1];
  const src = source === '/assets/icons/lobe/kimi.svg'
    ? '/assets/icons/lobe/kimi-' + theme + '.svg' : source;
  const mark = monochromeMark(src, size);
  if (mark) return mark;
  if (!src || missing === src) return <ProviderBrandMark hint={hint} size={size}/>;
  return (
    <SmartSvgIcon src={src} style={{width: size, height: size, objectFit: 'contain'}}
      className={provider && slug && silhouettes.has(slug) ? 'catalog-silhouette' : undefined}
      onError={() => setMissing(src)}/>
  );
}
