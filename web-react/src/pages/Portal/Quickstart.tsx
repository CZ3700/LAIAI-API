import { useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { Check, ChevronDown, ChevronRight, Copy, ScrollText } from 'lucide-react';
import CatalogMark from './CatalogMark';
import ModelPicker from './ModelPicker';
import ModelRate from './ModelRate';
import { apiCopy } from '../Plugins/ModelMarketplace/modelApiCopy';
import { useDocLink } from '../Plugins/DocsApi/useDocLink';
import { modelLogsHref } from '../Plugins/ModelMarketplace/modelLinks';
import { usePortalCraftCopy } from './portalCraftCopy';
import { useCopyFeedback } from './useCopyFeedback';
import { modelHref, type PortalModelItem, type PortalTypeItem } from './usePortalData';
import Current from './atlas/Current';
import { quickstartRequest } from './requests';
import { clients, useApiPreferences } from './useApiPreferences';

interface Props {
  models: PortalModelItem[];
  types: PortalTypeItem[];
  baseUrl: string;
  paused: boolean;
  selected: string;
  permissions: boolean;
  setSelected: (id: string) => void;
}

export default function Quickstart({ models, types, baseUrl, selected, permissions, setSelected, paused }: Props) {
  const { lang, copy: { home } } = usePortalCraftCopy();
  const text = apiCopy[lang] ?? apiCopy.en;
  const [pickerOpen, setPickerOpen] = useState(false);
  const { feedback, copyValue } = useCopyFeedback();
  const { client, protocol, setClient, setProtocol } = useApiPreferences();

  const { model, keyHref, options, example, method, endpoint, code } = quickstartRequest({
    models, types, baseUrl, selected: permissions ? '' : selected,
    client, protocol, greeting: home.greeting, scene: text.scene,
  });
  const section = useRef<HTMLElement>(null);
  const docs = useDocLink(lang, example.articles, section);
  const currentStep = model ? 2 : 1;
  const codeCopied = feedback?.key === code && feedback.success;
  const endpointCopied = feedback?.key === endpoint && feedback.success;
  const failed = feedback && !feedback.success && (feedback.key === code || feedback.key === endpoint);

  function changeStep(step: number) {
    if (step === currentStep) return;
    setSelected(step === 1 ? '' : selected || models[0].model_id);
  }

  return (
    <section ref={section} id="quickstart" className="relay-connect" aria-labelledby="relay-start" tabIndex={-1}>
      <div className="ed-wrap">
        <div className="relay-steps">
          <h2 id="relay-start">{home.start}</h2>
          <ol>
            {home.steps.map(([title, subtitle], i) => (
              <li key={i} data-current={currentStep === i}>
                {i === 0 || (i === 2 && !models.length) ? (
                  <Link title={subtitle} to={i === 0 ? keyHref : '/docs'}>
                    <span>0{i + 1}</span>{title}
                  </Link>
                ) : (
                  <button type="button" aria-pressed={currentStep === i} aria-controls="relay-example"
                    onClick={() => changeStep(i)}>
                    <span>0{i + 1}</span>{title}<ChevronRight size={16} aria-hidden/>
                  </button>
                )}
                <div className="relay-explain" aria-hidden={currentStep !== i}>
                  <p>{i === 2 && !example.payload ? text.discovery : subtitle}</p>
                </div>
              </li>
            ))}
          </ol>
          <div className="relay-links">
            {model && <Link to={modelHref(model, 'api')}>{home.apiDetails}</Link>}
            <Link to={docs}>{home.docs}</Link>
            <Link to={modelLogsHref(model?.model_id)}>{home.logs}<ScrollText size={15} aria-hidden/></Link>
          </div>
        </div>
        <div className="relay-code" id="relay-example" tabIndex={-1} role="region" aria-label={text.title}>
          {models.length > 0 && (
            <div className="relay-options">
              <button type="button" className="relay-choose" aria-haspopup="dialog" onClick={() => setPickerOpen(true)}>
                {model && <CatalogMark model={model} size={17}/>}
                <span>{model?.model_id || home.model}</span><ChevronDown size={16}/>
              </button>
              {pickerOpen && <ModelPicker models={models} types={types} selected={model?.model_id || ''}
                price={item => <ModelRate model={item}/>} onClose={() => setPickerOpen(false)}
                onPick={item => { setPickerOpen(false); setSelected(item.model_id); }}/>}
              {options.length > 1 && (
                <div role="group" className="relay-protocol" aria-label={text.protocol}>
                  {options.map(option => (
                    <button key={option.name} type="button" aria-pressed={option === example}
                      onClick={() => setProtocol(option.name)}>{option.name}</button>
                  ))}
                </div>
              )}
            </div>
          )}
          <div className="relay-route">
            <code aria-live="polite"><b>{method}</b>{example.path}</code>
            <button type="button" aria-label={endpointCopied ? home.copied : text.endpoint}
              title={endpointCopied ? home.copied : text.endpoint} onClick={() => copyValue(endpoint, endpoint)}>
              {endpointCopied ? <Check size={15}/> : <Copy size={15}/>}
            </button>
          </div>
          <div className="relay-terminal">
            <div className="relay-toolbar">
              <div role="group" aria-label={text.client}>
                {clients.map(name => (
                    <button key={name} type="button" aria-pressed={name === client}
                      onClick={() => setClient(name)}>{name}</button>
                ))}
              </div>
              <button type="button" className="relay-code-copy" onClick={() => copyValue(code, code)}
                aria-label={codeCopied ? home.copied : home.copy} title={codeCopied ? home.copied : home.copy}>
                {codeCopied ? <Check size={15}/> : <Copy size={15}/>}
                <span>{codeCopied ? home.copied : home.copy}</span>
              </button>
            </div>
            <pre tabIndex={0} key={client + example.name + model?.model_id + lang} aria-label={client + ' · ' + text.title}>
              <code>{code.split('\n').map((line, i) => (
                <span key={i}><span>{(line || ' ').split(/("[^"]*"|'[^']*'|\b(?:import|await|const|curl)\b)/g)
                  .map((part, index) => index % 2 ? <em key={index}>{part}</em> : part)}</span></span>
              ))}</code>
            </pre>
            <p role="status">
              {failed ? home.failed : home.env.split(/(LAIAI_API_KEY)/).map((part, i) =>
                part === 'LAIAI_API_KEY' ? <kbd key={i}>{part}</kbd> : part)}
              {example.audio && <span>{text.voice}</span>}
              {example.poll && <span>{text.poll} <kbd>GET {example.poll}</kbd></span>}
            </p>
          </div>
        </div>
      </div>
      <Current paused={paused} request={method + ' ' + example.path + ' ' + (example.payload ? selected + ' ' : '')}/>
    </section>
  );
}
