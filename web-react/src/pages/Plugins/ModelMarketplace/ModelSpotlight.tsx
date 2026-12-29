import type { ReactNode } from 'react';
import { ArrowLeft, ArrowRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import ModelLandscape from './ModelLandscape';

interface Slide {
  model_id: string;
  type_id: number | string;
  provider_id: number | string;
}

export function ModelSpotlight<T extends Slide>({ entries, render, onSelect, index, setIndex }: {
  entries: T[];
  index: number;
  setIndex: (value: number) => void;
  render: (item: T) => { name: string; meta: ReactNode; description: string; prices: ReactNode };
  onSelect: (item: T) => void;
}) {
  const { t } = useTranslation('model_marketplace');
  const current = entries[index % entries.length];
  if (!current) return null;
  const { name, meta, description, prices } = render(current);
  return (
    <section className="mp-spotlight" aria-label={t('browse')}>
      <ModelLandscape edition={current.model_id || name} />
      <div key={current.model_id} className="mp-spotlight-copy" aria-live="polite">
        <div className="mp-spotlight-meta">{meta}</div>
        <h2>
          <button type="button" id="mp-spotlight-link" onClick={() => onSelect(current)} title={t('model_details')}>
            <span>{name}</span>
          </button>
        </h2>
        {description && <p>{description}</p>}
        <div className="mp-spotlight-prices">{prices}</div>
      </div>
      {entries.length > 1 && (
        <div className="mp-pager">
          <button type="button" aria-label={t('previous_model')} onClick={() => setIndex((index + entries.length - 1) % entries.length)}>
            <ArrowLeft size={15} />
          </button>
          <span>{String(index % entries.length + 1).padStart(2, '0')} / {String(entries.length).padStart(2, '0')}</span>
          <button type="button" aria-label={t('next_model')} onClick={() => setIndex((index + 1) % entries.length)}>
            <ArrowRight size={15} />
          </button>
        </div>
      )}
    </section>
  );
}
