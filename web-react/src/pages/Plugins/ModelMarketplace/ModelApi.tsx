import { useId, useState } from 'react';
import { Link } from 'react-router-dom';
import { BookOpen, Check, Copy, KeyRound } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useDocLink } from '../DocsApi/useDocLink';
import { usePortalCraftCopy } from '../../Portal/portalCraftCopy';
import { clients, useApiPreferences } from '../../Portal/useApiPreferences';
import { useCopyFeedback } from '../../Portal/useCopyFeedback';
import { apiExamples, formatApiCode, type ApiModel } from './modelApiExamples';
import { apiCopy } from './modelApiCopy';
import './modelApi.css';

function CodeSample({ code }: { code: string }) {
  const tokens = /("(?:\\.|[^"\\])*"|'[^']*'|\b(?:curl|const|await|from|import|if|throw|new)\b)/g;
  return <code>{code.split('\n').map((line, index) => (
    <span key={index} className="mp-api-line">{line.split(tokens).map((part, i) =>
      i % 2 === 0 ? part : <span key={i} className={/^['"]/.test(part) ? 'mp-api-value' : 'mp-api-keyword'}>{part}</span>
    )}{'\n'}</span>
  ))}</code>;
}

export default function ModelApi({ model }: { model: ApiModel }) {
  const { client, protocol, setClient, setProtocol } = useApiPreferences();
  const { lang, copy: { home } } = usePortalCraftCopy();
  const text = apiCopy[lang] ?? apiCopy.en;
  const { feedback, copyValue } = useCopyFeedback();
  const { t } = useTranslation('model_marketplace');
  const inputId = useId();
  const [input, setInput] = useState('');
  const [voice, setVoice] = useState('');
  const examples = apiExamples(model, { greeting: home.greeting, scene: text.scene, input, voice });
  const example = examples.find(option => option.name === protocol) ?? examples[0];
  const preview = example.payload && ('messages' in example.payload || 'contents' in example.payload || example.audio)
    ? home.greeting : text.scene;
  const docs = useDocLink(lang, example.articles);
  const origin = window.location.origin;
  const code = formatApiCode(client, origin, example);
  const endpoint = origin + example.path;
  const codeCopied = feedback?.key === code && feedback.success;
  const urlCopied = feedback?.key === endpoint && feedback.success;
  const copyFailed = feedback && !feedback.success && (feedback.key === code || feedback.key === endpoint);

  return (
    <div className="mp-api">
      <div className="mp-api-layout">
        <section className="mp-api-info">
          <h2>{example.payload ? text.title : home.steps[1][0]}</h2>
          {examples.length > 1 && (
            <div className="mp-api-protocols" role="group" aria-label={text.protocol}>
              {examples.map(option => (
                <button key={option.name} type="button" aria-pressed={example === option}
                  onClick={() => setProtocol(option.name)}>{option.name}</button>
              ))}
            </div>
          )}
          <div className="mp-api-route">
            <b>{example.payload ? 'POST' : 'GET'}</b>
            <code>{example.path}</code>
            <button type="button" title={urlCopied ? home.copied : text.endpoint}
              aria-label={urlCopied ? home.copied : text.endpoint} onClick={() => copyValue(endpoint, endpoint)}>
              {urlCopied ? <Check size={15}/> : <Copy size={15}/>}
            </button>
          </div>
          {example.poll && <>
            <p>{text.poll}</p>
            <div className="mp-api-route"><b>GET</b><code>{example.poll}</code></div>
          </>}
          {example.transcription && <p>{text.transcription}</p>}
          {example.payload && !example.transcription && (
            <div className="mp-api-editor">
              <div>
                <label htmlFor={inputId}>{t('example_input')}</label>
                {(input || voice) && <button type="button" onClick={() => { setInput(''); setVoice(''); }}>
                  {t('example_reset')}
                </button>}
              </div>
              <textarea id={inputId} value={input} placeholder={preview} rows={2} autoComplete="off"
                maxLength={4000} onChange={event => setInput(event.target.value)} />
              {example.audio && (
                <label>
                  {text.voice}
                  <input autoComplete="off" value={voice} placeholder="<VOICE_ID>" maxLength={180}
                    onChange={event => setVoice(event.target.value)}/>
                </label>
              )}
              <small>{t('example_local')}</small>
            </div>
          )}
          {!example.payload && <p>{text.discovery}</p>}
          <p>{home.env.split(/(LAIAI_API_KEY)/).map((part, i) =>
            part === 'LAIAI_API_KEY' ? <kbd key={i}>{part}</kbd> : part)}</p>
          <nav aria-label={home.docs}>
            <Link to={docs}><BookOpen size={15}/>{home.docs}</Link>
            <Link to={'/apikeys?' + new URLSearchParams({ model: model.model_id })}><KeyRound size={15}/>{home.steps[0][0]}</Link>
          </nav>
        </section>
        <div className="mp-api-example">
          <div className="mp-api-controls">
            <div role="group" aria-label={text.client}>
              {clients.map(name => (
                <button key={name} type="button" aria-pressed={client === name}
                  onClick={() => setClient(name)}>{name}</button>
              ))}
            </div>
            <button type="button" className="mp-api-copy" aria-label={codeCopied ? home.copied : home.copy}
              title={codeCopied ? home.copied : home.copy} onClick={() => copyValue(code, code)}>
              {codeCopied ? <Check size={15}/> : <Copy size={15}/>}<span>{codeCopied ? home.copied : home.copy}</span>
            </button>
          </div>
          <pre key={client + example.name + model.model_id} tabIndex={0} aria-label={client + ' · ' + text.title}>
            <CodeSample code={code} />
          </pre>
          <div className="mp-api-footer">
            <span>{example.name} · {client === 'JavaScript' ? 'Node.js' : client === 'Python' ? 'Python requests' : 'cURL'}</span>
            <span role="status">{copyFailed ? home.failed : (urlCopied || codeCopied) && home.copied}</span>
          </div>
        </div>
      </div>
    </div>
  );
}
