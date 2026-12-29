import { useTranslation } from 'react-i18next';
import { localizeClassificationName, localizeGroupName } from '../../utils/language';
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { UsersRound } from 'lucide-react';
import useSettingsStore from '../../store/settings';
import { InfoLink, PortalInfoPage } from './PortalInfoPage';
import { usePortalInfo } from './portalInfoCopy';
import { modelHref, usePortalData } from './usePortalData';
import CatalogMark from './CatalogMark';
import { overviewModels, variantsOf } from './catalog';

function CatalogPreview({ view, setView }: { view: number; setView: (value: number) => void }) {
  const { lang, copy } = usePortalInfo();
  const { t } = useTranslation();
  const catalog = usePortalData();
  const models = variantsOf(catalog.models);
  const counts = [models.length, catalog.providers.length, catalog.publicGroups.length];
  const perProvider = new Map<string, number>();
  if (view === 1) {
    for (const model of models) {
      const key = String(model.provider_id);
      perProvider.set(key, (perProvider.get(key) ?? 0) + 1);
    }
  }
  const links = view === 0
    ? overviewModels(models, null, models.length).map(model => ({
      href: modelHref(model),
      title: model.name || model.original_id || model.model_id,
      mark: <CatalogMark model={model} size={21}/>,
      note: localizeClassificationName({name: model.type_name, name_en: model.type_name_en}, lang, t),
    }))
    : view === 1 ? catalog.providers.map(provider => ({
      href: '/home/models?tab=models&provider=' + encodeURIComponent(provider.id),
      title: localizeClassificationName(provider, lang, t),
      mark: <CatalogMark provider model={provider} size={21}/>,
      note: perProvider.get(String(provider.id)) ?? provider.model_count,
    }))
    : catalog.publicGroups.map(group => ({
      href: '/home/models?tab=models&group=' + encodeURIComponent(group.name),
      title: localizeGroupName(group, lang, t('model_marketplace:default_group')),
      mark: null,
      note: group.model_count,
    }));

  const modelCount = (count: number) => {
    const number = count.toLocaleString(lang);
    if (lang === 'zh') return number + ' 个模型';
    if (lang === 'zh-TW') return number + ' 個模型';
    if (lang === 'ko') return '모델 ' + number + '개';
    if (lang === 'ja') return number + ' モデル';
    const noun = copy.counts[0].toLocaleLowerCase(lang);
    const singular = count === 1 && ['en', 'es', 'pt'].includes(lang);
    return number + ' ' + (singular ? noun.replace(/s$/, '') : noun);
  };

  return (
    <div className="info-catalog" aria-busy={catalog.loading}>
      <div className="info-catalog-heading">
        <h2>{copy.catalog}</h2>
        <InfoLink to="/home/models?tab=models">{copy.all}</InfoLink>
      </div>
      {catalog.loading || catalog.unavailable ? (
        <p role="status">{catalog.loading ? copy.loading : copy.unavailable}</p>
      ) : (
        <>
          <div role="group" aria-label={copy.catalog} className="info-counts">
            {counts.map((count, i) => (
              <button key={i} type="button" aria-controls="info-preview" aria-pressed={view === i} onClick={() => setView(i)}>
                <strong>{count.toLocaleString(lang)}</strong>{copy.counts[i]}
              </button>
            ))}
          </div>
          <div id="info-preview" key={view} className="info-list" role="region" aria-label={copy.counts[view]}>
            {links.length ? links.map(({ href, title, mark, note }) => (
              <Link to={href} key={href}>
                <span aria-hidden="true">{mark || <UsersRound size={21} />}</span>
                <span>{title}</span>
                {note != null && <small>{typeof note === 'number' ? modelCount(note) : note}</small>}
              </Link>
            )) : <p role="status">{copy.empty}</p>}
          </div>
        </>
      )}
    </div>
  );
}

export default function PortalAbout() {
  const { copy } = usePortalInfo();
  const [view, setView] = useState(0);
  const name = useSettingsStore(state => state.settings?.site?.name || 'LAIAI');
  return (
    <PortalInfoPage
      page="about" route={view} brand={name}
      title={copy.about(name)}
      intro={copy.aboutIntro}
      aside={
        <>
          <div className="info-actions">
            <InfoLink to="/docs">{copy.docs}</InfoLink>
            <Link to="/home/contact">{copy.contact}</Link>
          </div>
          <div className="info-note">
            <h2>{copy.aboutStory}</h2>
            <p>{copy.workflow}</p>
          </div>
        </>
      }
    >
      <CatalogPreview view={view} setView={setView} />
    </PortalInfoPage>
  );
}
