import React, { useEffect, useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { message } from 'antd';
import { Check, Copy, Mail, MapPin, Phone, Send } from 'lucide-react';
import useSettingsStore from '../../store/settings';
import PortalLayout from './PortalLayout';
import { usePortalCraftCopy } from './portalCraftCopy';
import { useEditorialReveal } from './PortalHalftoneVisuals';

const DEFAULT_SUPPORT_EMAIL = 'support@laiai.ai';

const PortalContact: React.FC = () => {
  const [searchParams] = useSearchParams();
  const { settings } = useSettingsStore();
  const { copy } = usePortalCraftCopy();
  useEditorialReveal();
  const site = settings?.site;

  const initialTopicParam = searchParams.get('topic');
  const resolvedInitialTopic = useMemo(() => {
    const found = copy.contact.topics.find((t) => t.id === initialTopicParam);
    return found ? found.id : copy.contact.topics[0].id;
  }, [copy.contact.topics, initialTopicParam]);

  const [topicId, setTopicId] = useState(resolvedInitialTopic);
  const [selectedModIndices, setSelectedModIndices] = useState<number[]>([0, 1]);
  const [scaleIdx, setScaleIdx] = useState<number>(1);
  const [orgName, setOrgName] = useState('');
  const [replyContact, setReplyContact] = useState('');
  const [note, setNote] = useState('');
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  useEffect(() => {
    setTopicId(resolvedInitialTopic);
  }, [resolvedInitialTopic]);

  const supportEmail = site?.support_email?.trim() || DEFAULT_SUPPORT_EMAIL;
  const hasConfiguredEmail = Boolean(site?.support_email?.trim());
  const contactPhone = site?.contact_phone?.trim() || '';
  const contactAddress = site?.contact_address?.trim() || copy.contact.addressFallback;

  const selectedModalities = selectedModIndices
    .map((idx) => copy.contact.modalities[idx])
    .filter(Boolean);
  const scaleTier = copy.contact.scales[scaleIdx] || copy.contact.scales[0];
  const activeTopicLabel =
    copy.contact.topics.find((t) => t.id === topicId)?.label || copy.contact.topics[0].label;

  const toggleModalityIdx = (idx: number) => {
    setSelectedModIndices((prev) =>
      prev.includes(idx)
        ? prev.length > 1
          ? prev.filter((item) => item !== idx)
          : prev
        : [...prev, idx].sort((a, b) => a - b),
    );
  };

  const formattedBrief = useMemo(() => {
    const lines = [
      `[${site?.name || 'LAIAI'} Global Relay Inquiry]`,
      `Topic: ${activeTopicLabel}`,
      `Modalities: ${selectedModalities.join(' / ')}`,
      `Scale: ${scaleTier}`,
      `Team / Org: ${orgName.trim() || '-'}`,
      `Reply Contact: ${replyContact.trim() || '-'}`,
      `Requirements: ${note.trim() || '-'}`,
    ];
    return lines.join('\n');
  }, [site?.name, activeTopicLabel, selectedModalities, scaleTier, orgName, replyContact, note]);

  const copyValue = (key: string, text: string, notifyToast = false) => {
    void navigator.clipboard?.writeText(text);
    setCopiedKey(key);
    if (notifyToast) {
      message.success(copy.contact.briefCopiedToast);
    }
    window.setTimeout(() => {
      setCopiedKey((cur) => (cur === key ? null : cur));
    }, 1800);
  };

  const mailtoHref = useMemo(() => {
    const subject = `[${site?.name || 'LAIAI'}] ${activeTopicLabel}`;
    return `mailto:${encodeURIComponent(supportEmail)}?subject=${encodeURIComponent(subject)}&body=${encodeURIComponent(formattedBrief)}`;
  }, [site?.name, activeTopicLabel, supportEmail, formattedBrief]);

  return (
    <PortalLayout activeKey="contact">
      {/* Editorial Header */}
      <section className="ed-subhero">
        <div className="ed-wrap">
          <div style={{ maxWidth: 640 }} data-reveal="">
            <h1 className="ed-h1">{copy.contact.title}</h1>
            <p className="ed-lead">{copy.contact.subtitle}</p>
          </div>
        </div>
      </section>

      {/* Direct Channels + Brief Composer */}
      <section className="ed-section" style={{ paddingTop: 0, borderTop: 0 }}>
        <div className="ed-wrap">
          <div className="ed-split-5-7" style={{ alignItems: 'start' }}>
            {/* Left: Clean Hairline Direct Contact List */}
            <div className="ed-col" data-reveal="">
              <div
                className="ed-hairline-grid-2"
                style={{ gridTemplateColumns: 'minmax(0, 1fr)' }}
              >
                <div className="ed-cell">
                  <span className="ed-field-label" style={{ marginBottom: 4 }}>
                    {copy.contact.emailLabel}
                  </span>
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      gap: 12,
                      flexWrap: 'wrap',
                    }}
                  >
                    <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
                      <Mail size={16} className="ed-cell-icon" style={{ marginBottom: 0 }} />
                      <span className="ed-mono-num" style={{ fontSize: 15, fontWeight: 500 }}>
                        {supportEmail}
                      </span>
                    </div>
                    <button
                      type="button"
                      onClick={() => copyValue('email', supportEmail)}
                      className="ed-btn-icon"
                      style={{ height: 32, padding: '0 12px', gap: 6 }}
                    >
                      {copiedKey === 'email' ? <Check size={13} /> : <Copy size={13} />}
                      <span>
                        {copiedKey === 'email' ? copy.contact.copiedBtn : copy.contact.copyBtn}
                      </span>
                    </button>
                  </div>
                  {!hasConfiguredEmail && (
                    <span className="ed-body-muted" style={{ fontSize: 13 }}>
                      {copy.contact.emailDefaultHint}
                    </span>
                  )}
                </div>

                {contactPhone && (
                  <div className="ed-cell">
                    <span className="ed-field-label" style={{ marginBottom: 4 }}>
                      {copy.contact.phoneLabel}
                    </span>
                    <div
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: 12,
                        flexWrap: 'wrap',
                      }}
                    >
                      <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
                        <Phone size={16} className="ed-cell-icon" style={{ marginBottom: 0 }} />
                        <span className="ed-mono-num" style={{ fontSize: 15, fontWeight: 500 }}>
                          {contactPhone}
                        </span>
                      </div>
                      <button
                        type="button"
                        onClick={() => copyValue('phone', contactPhone)}
                        className="ed-btn-icon"
                        style={{ height: 32, padding: '0 12px', gap: 6 }}
                      >
                        {copiedKey === 'phone' ? <Check size={13} /> : <Copy size={13} />}
                        <span>
                          {copiedKey === 'phone' ? copy.contact.copiedBtn : copy.contact.copyBtn}
                        </span>
                      </button>
                    </div>
                  </div>
                )}

                <div className="ed-cell">
                  <span className="ed-field-label" style={{ marginBottom: 4 }}>
                    {copy.contact.addressLabel}
                  </span>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
                    <MapPin size={16} className="ed-cell-icon" style={{ marginBottom: 0 }} />
                    <span style={{ fontSize: 14, color: 'var(--ed-fg-75)' }}>
                      {contactAddress}
                    </span>
                  </div>
                </div>
              </div>

              <div style={{ marginTop: 20 }}>
                <Link to="/docs" className="ed-btn-secondary">
                  {copy.contact.docsCta}
                </Link>
              </div>
            </div>

            {/* Right: Brief Composer */}
            <div
              className="ed-col"
              data-reveal=""
              style={{ '--reveal-delay': '90ms' } as React.CSSProperties}
            >
              <div className="ed-form-card">
                <h2 className="ed-h3" style={{ fontSize: 18, marginBottom: 22 }}>
                  {copy.contact.composerTitle}
                </h2>

                <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
                  <div>
                    <span className="ed-field-label">{copy.contact.topicLabel}</span>
                    <div className="ed-choice-row">
                      {copy.contact.topics.map((topic) => (
                        <button
                          key={topic.id}
                          type="button"
                          onClick={() => setTopicId(topic.id)}
                          aria-pressed={topicId === topic.id}
                          className={`ed-choice-btn ${topicId === topic.id ? 'is-active' : ''}`}
                        >
                          {topic.label}
                        </button>
                      ))}
                    </div>
                  </div>

                  <div>
                    <span className="ed-field-label">{copy.contact.modalityLabel}</span>
                    <div className="ed-choice-row">
                      {copy.contact.modalities.map((mod, idx) => {
                        const active = selectedModIndices.includes(idx);
                        return (
                          <button
                            key={mod}
                            type="button"
                            onClick={() => toggleModalityIdx(idx)}
                            aria-pressed={active}
                            className={`ed-choice-btn ${active ? 'is-active' : ''}`}
                          >
                            {mod}
                          </button>
                        );
                      })}
                    </div>
                  </div>

                  <div>
                    <span className="ed-field-label">{copy.contact.scaleLabel}</span>
                    <div className="ed-choice-row">
                      {copy.contact.scales.map((tier, idx) => (
                        <button
                          key={tier}
                          type="button"
                          onClick={() => setScaleIdx(idx)}
                          aria-pressed={scaleIdx === idx}
                          className={`ed-choice-btn ${scaleIdx === idx ? 'is-active' : ''}`}
                        >
                          {tier}
                        </button>
                      ))}
                    </div>
                  </div>

                  <div
                    style={{
                      display: 'grid',
                      gridTemplateColumns: 'repeat(auto-fit, minmax(210px, 1fr))',
                      gap: 14,
                    }}
                  >
                    <div>
                      <label htmlFor="ed-org-input" className="ed-field-label">
                        {copy.contact.orgLabel}
                      </label>
                      <input
                        id="ed-org-input"
                        type="text"
                        value={orgName}
                        onChange={(e) => setOrgName(e.target.value)}
                        placeholder={copy.contact.orgPlaceholder}
                        className="ed-input"
                      />
                    </div>
                    <div>
                      <label htmlFor="ed-reply-input" className="ed-field-label">
                        {copy.contact.replyLabel}
                      </label>
                      <input
                        id="ed-reply-input"
                        type="text"
                        value={replyContact}
                        onChange={(e) => setReplyContact(e.target.value)}
                        placeholder={copy.contact.replyPlaceholder}
                        className="ed-input"
                      />
                    </div>
                  </div>

                  <div>
                    <label htmlFor="ed-note-input" className="ed-field-label">
                      {copy.contact.noteLabel}
                    </label>
                    <textarea
                      id="ed-note-input"
                      rows={3}
                      value={note}
                      onChange={(e) => setNote(e.target.value)}
                      placeholder={copy.contact.notePlaceholder}
                      className="ed-textarea"
                    />
                  </div>
                </div>

                <div style={{ marginTop: 22 }}>
                  <span className="ed-field-label" style={{ marginBottom: 6 }}>
                    {copy.contact.previewLabel}
                  </span>
                  <div className="ed-brief-box">{formattedBrief}</div>
                </div>

                <div className="ed-hero-actions" style={{ marginTop: 20 }}>
                  <a href={mailtoHref} className="ed-btn-primary">
                    <Send size={14} />
                    <span>{copy.contact.mailtoBtn}</span>
                  </a>
                  <button
                    type="button"
                    onClick={() => copyValue('brief', formattedBrief, true)}
                    className="ed-btn-secondary"
                  >
                    {copiedKey === 'brief' ? <Check size={14} /> : <Copy size={14} />}
                    <span>
                      {copiedKey === 'brief'
                        ? copy.contact.copiedBtn
                        : copy.contact.copyBriefBtn}
                    </span>
                  </button>
                </div>
              </div>
            </div>
          </div>
        </div>
      </section>
    </PortalLayout>
  );
};

export default PortalContact;
