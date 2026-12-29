import { useEffect, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Check, ChevronDown, Copy, Mail, MapPin, Phone } from 'lucide-react';
import useSettingsStore from '../../store/settings';
import { InfoLink, PortalInfoPage } from './PortalInfoPage';
import { TOPICS, usePortalInfo } from './portalInfoCopy';
import { useCopyFeedback } from './useCopyFeedback';

export default function PortalContact() {
  const { copy, lang } = usePortalInfo();
  const site = useSettingsStore(state => state.settings?.site);
  const email = site?.support_email?.trim() || 'support@laiai.ai';
  const phone = site?.contact_phone?.trim();
  const address = site?.contact_address?.trim();
  const [params, setParams] = useSearchParams();
  const topic = TOPICS.find(value => value === params.get('topic')) || TOPICS[0];
  const [selected, setSelected] = useState<number[]>([]);
  const [scale, setScale] = useState('');
  const [org, setOrg] = useState('');
  const [reply, setReply] = useState('');
  const [note, setNote] = useState('');
  const { feedback, copyValue } = useCopyFeedback();
  const preview = useRef<HTMLDetailsElement>(null);
  useEffect(() => {
    if (feedback?.key === 'draft' && !feedback.success && preview.current) {
      preview.current.open = true;
    }
  }, [feedback]);

  const field = (label: string, value: string) => label + (lang.startsWith('zh') || lang === 'ja' ? '：' : ': ') + value;
  const subject = `[${site?.name || 'LAIAI'}] ${copy.topics[topic]}`;
  const body = [
    subject,
    selected.length && field(copy.modality, selected.map(index => copy.modalities[index]).join(' / ')),
    scale && field(copy.scale, copy.scales[Number(scale)]),
    org.trim() && field(copy.org, org.trim()),
    reply.trim() && field(copy.reply, reply.trim()),
    note.trim() && '\n' + note.trim(),
  ].filter(Boolean).join('\n');
  const mailto = 'mailto:' + encodeURIComponent(email).replace(/%40/g, '@');
  const draft = mailto + '?subject=' + encodeURIComponent(subject) + '&body=' + encodeURIComponent(body);
  function copyButton(key: string, value: string, label = copy.copy) {
    const state = feedback?.key === key ? feedback : null;
    return (
      <button type="button" aria-live="polite" onClick={() => copyValue(key, value)} className="info-copy">
        {state?.success ? <Check size={16} /> : <Copy size={16} />}
        {state ? (state.success ? copy.copied : copy.failed) : label}
      </button>
    );
  }

  return (
    <PortalInfoPage
      page="contact" route={TOPICS.indexOf(topic)}
      title={copy.contact}
      intro={copy.contactIntro}
      aside={
        <address className="info-channels">
          <span>{site?.support_email?.trim() ? copy.email : copy.defaultEmail}</span>
          <div className="info-channel">
            <Mail size={18} />
            <a href={mailto}>{email}</a>
            {copyButton('email', email)}
          </div>
          {phone && (
            <div className="info-channel">
              <Phone aria-label={copy.phone} size={17} />
              <a href={'tel:' + phone}>{phone}</a>
              {copyButton('phone', phone)}
            </div>
          )}
          {address && <div className="info-channel"><MapPin aria-label={copy.address} size={17} />{address}</div>}
          <InfoLink to="/docs">{copy.docs}</InfoLink>
        </address>
      }
    >
      <h2 id="info-draft-title">{copy.write}</h2>
      <p>{copy.draftHint}</p>
      <div className="info-form" role="group" aria-labelledby="info-draft-title">
        <fieldset>
          <legend>{copy.topic}</legend>
          <div className="info-options">
            {TOPICS.map(value => (
              <label key={value}>
                <input type="radio" name="topic" checked={topic === value} onChange={() => {
                  const next = new URLSearchParams(params);
                  next.set('topic', value);
                  setParams(next, { replace: true });
                }} />
                <span>{copy.topics[value]}</span>
              </label>
            ))}
          </div>
        </fieldset>
        <label className="info-field">
          {copy.message}
          <textarea rows={4} value={note} onChange={event => setNote(event.target.value)} placeholder={copy.note[topic]} />
        </label>
        <fieldset>
          <legend>{copy.modality} <small>{copy.optional}</small></legend>
          <div className="info-options">
            {copy.modalities.map((label, i) => (
              <label key={i}>
                <input type="checkbox" checked={selected.includes(i)}
                  onChange={event => setSelected(event.target.checked ? [...selected, i] : selected.filter(value => value !== i))} />
                <span><Check size={14} aria-hidden />{label}</span>
              </label>
            ))}
          </div>
        </fieldset>
        <label className="info-field">
          {copy.scale}
          <select value={scale} onChange={event => setScale(event.target.value)}>
            <option value="">{copy.undecided}</option>
            {copy.scales.map((option, i) => <option key={i} value={i}>{option}</option>)}
          </select>
        </label>
        <div className="info-fields">
          <label className="info-field">
            {copy.org}
            <input value={org} onChange={event => setOrg(event.target.value)} placeholder={copy.optional} autoComplete="organization" />
          </label>
          <label className="info-field">
            {copy.reply}
            <input value={reply} onChange={event => setReply(event.target.value)} placeholder={copy.replyHint} />
          </label>
        </div>
        <details ref={preview}>
          <summary>{copy.preview}<ChevronDown size={16} /></summary>
          <div>{body}</div>
        </details>
        <div className="info-actions">
          <a className="info-link" href={draft}><Mail size={17} />{copy.emailAction}</a>
          {copyButton('draft', body, copy.copyBrief)}
        </div>
      </div>
    </PortalInfoPage>
  );
}
