import { useContext } from 'react';
import { PortalCurrency } from './portalCurrency';
import { usePortalCraftCopy } from './portalCraftCopy';
import { quote } from './quote';
import type { PortalModelItem } from './usePortalData';
import './modelRate.css';

export default function ModelRate({ model, label = false }: { model: PortalModelItem; label?: boolean }) {
  const { lang, copy: { home } } = usePortalCraftCopy();
  const text = home.rate;
  const { symbol, convert } = useContext(PortalCurrency);
  const rate = quote(model, lang, convert);

  return (
    <span className="relay-rate" data-unit={rate ? rate.unit : undefined} title={home.terms}>
      {label && rate && <small>{home.price}</small>}
      {!rate ? <span>{text.details}</span> : rate.unit === 'tokens' ? (
        <>
          {rate.input && <span><b>{symbol}{rate.input}</b> {text.input}</span>}
          {rate.output && <span><b>{symbol}{rate.output}</b> {text.output}</span>}
          <small>/ {text.tokens}</small>
        </>
      ) : (
        <><span><b>{symbol}{rate.price}</b></span><small>/ {text[rate.unit]}</small></>
      )}
    </span>
  );
}
