import { Link } from 'react-router-dom';
import { ArrowUp, Plus } from 'lucide-react';
import { usePortalCraftCopy } from './portalCraftCopy';
import { guides, type GuideTopic } from './guideCopy';
import { focusExample } from './focusExample';
import { directoryFor } from './shelf';
import { modelHref, type PortalModelItem } from './usePortalData';
import { modelLogsHref } from '../Plugins/ModelMarketplace/modelLinks';

interface Props {
  model?: PortalModelItem;
  onAccess: () => void;
}

export default function IntegrationGuide({ model, onAccess }: Props) {
  const { lang, copy: { home } } = usePortalCraftCopy();
  const guide = guides[lang] ?? guides.en;
  const entries: [GuideTopic, string, string?][] = [
    ['access', home.steps[1][0]],
    ['format', model ? home.apiDetails : home.docs, model ? modelHref(model, 'api') : '/docs'],
    ['rate', home.directory, directoryFor()],
    ['trace', home.logs, modelLogsHref(model?.model_id)],
  ];

  return (
    <section className="ed-wrap relay-guide" aria-labelledby="relay-questions">
      <div>
        <h2 id="relay-questions">{guide.title}</h2>
        <Link to="/docs">{home.docs}</Link>
      </div>
      <div>
        {entries.map(([topic, action, href]) => {
          const [question, answer] = guide[topic];
          return (
            <details key={topic} id={'relay-question-' + topic}>
              <summary>{question}<Plus size={18} aria-hidden/></summary>
              <p>{answer.split(/(GET \/v1\/models)/).map((part, i) =>
                i % 2 ? <code key={i}>{part}</code> : part)}</p>
              {href ? (
                <Link to={href}>{action}
                  {model && (topic === 'format' || topic === 'trace') && <code>{model.model_id}</code>}
                </Link>
              ) : (
                <button type="button" aria-controls="relay-example" onClick={() => { onAccess(); focusExample(true); }}>
                  {action}<ArrowUp size={15} aria-hidden/>
                </button>
              )}
            </details>
          );
        })}
      </div>
    </section>
  );
}
