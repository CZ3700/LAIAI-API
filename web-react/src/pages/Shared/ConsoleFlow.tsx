import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import './consoleFlow.css';

export function ModelLink({ model }: { model?: string }) {
  const { t } = useTranslation();
  return (
    <Link
      className="flow-link"
      to={model ? '/home/models?' + new URLSearchParams({ model }) : '/home/models'}
      title={model && t('menu.model_marketplace') + ' · ' + model}
      onClick={event => event.stopPropagation()}
    >
      <span>{model || t('menu.model_marketplace')}</span>
    </Link>
  );
}

export function LedgerLink() {
  const { t } = useTranslation();
  return (
    <Link to="/wallet?tab=ledger" className="flow-link">
      {t('menu.wallet_ledger')}
    </Link>
  );
}
