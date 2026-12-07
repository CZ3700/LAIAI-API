import React, { useEffect, useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { Button, Input, Select, Tag, message } from 'antd';
import {
  ArrowRightOutlined,
  CheckCircleOutlined,
  CopyOutlined,
  DashboardOutlined,
  EnvironmentOutlined,
  MailOutlined,
  PhoneOutlined,
  ReadOutlined,
  SendOutlined,
} from '@ant-design/icons';
import useAuthStore from '../../store/auth';
import useSettingsStore from '../../store/settings';
import { copyWithFeedback } from '../../utils/clipboard';
import PortalLayout from './PortalLayout';
import { usePortalI18n } from './portalI18n';
import { PortalStarCanvas } from './PortalSciFiVisuals';

const { TextArea } = Input;

const VALID_TOPICS = new Set(['tech', 'ent', 'partner', 'deploy']);

const PortalContact: React.FC = () => {
  const [searchParams] = useSearchParams();
  const { pt } = usePortalI18n();
  const { settings } = useSettingsStore();
  const { token, user } = useAuthStore();

  const initialTopicParam = (searchParams.get('topic') || '').toLowerCase();
  const [topic, setTopic] = useState<string>(
    VALID_TOPICS.has(initialTopicParam) ? initialTopicParam : 'tech',
  );
  const [orgName, setOrgName] = useState<string>('');
  const [replyTo, setReplyTo] = useState<string>('');
  const [notes, setNotes] = useState<string>('');

  useEffect(() => {
    const param = (searchParams.get('topic') || '').toLowerCase();
    if (VALID_TOPICS.has(param)) {
      setTopic(param);
    }
  }, [searchParams]);

  const site = settings?.site;
  const siteName = site?.name || 'LAIAI';
  const configuredEmail = (site?.support_email || '').trim();
  const displayEmail = configuredEmail || 'support@laiai.ai';
  const contactPhone = (site?.contact_phone || '').trim();
  const contactAddress = (site?.contact_address || '').trim();
  const adminPath = site?.admin_path || localStorage.getItem('laiai_admin_path') || 'admin';
  const isAdmin =
    user?.role === 'admin' || user?.plat_role === 'admin' || user?.plat_role === 'superadmin';
  const consolePath = isAdmin ? `/${adminPath}/dashboard` : '/dashboard';

  const topicLabels = useMemo(
    () => ({
      tech: pt('contact_topic_tech'),
      ent: pt('contact_topic_ent'),
      partner: pt('contact_topic_partner'),
      deploy: pt('contact_topic_deploy'),
    }),
    [pt],
  );

  const structuredBrief = useMemo(() => {
    const topicTitle = topicLabels[topic as keyof typeof topicLabels] || topicLabels.tech;
    return [
      `[${siteName}] ${topicTitle}`,
      `Team/Project: ${orgName.trim() || '-'}`,
      `Reply Contact: ${replyTo.trim() || '-'}`,
      `Details: ${notes.trim() || '-'}`,
    ].join('\n');
  }, [notes, orgName, replyTo, siteName, topic, topicLabels]);

  const handleOpenMail = () => {
    const topicTitle = topicLabels[topic as keyof typeof topicLabels] || topicLabels.tech;
    const subject = encodeURIComponent(`[${siteName}] ${topicTitle}`);
    const body = encodeURIComponent(structuredBrief);
    if (!configuredEmail) {
      void copyWithFeedback(structuredBrief, pt('contact_brief_copied'));
      message.info(`${pt('contact_email_fallback_hint')}: ${displayEmail}`);
      return;
    }
    window.location.href = `mailto:${configuredEmail}?subject=${subject}&body=${body}`;
  };

  return (
    <PortalLayout activeKey="contact">
      {/* 1. Deep Cosmos Hero Header */}
      <section
        className="portal-cosmos-stage"
        style={{
          padding: '136px 0 72px',
          borderBottom: '1px solid rgba(255, 255, 255, 0.08)',
        }}
      >
        <PortalStarCanvas forceCosmos count={42} />
        <div
          className="portal-container"
          style={{ position: 'relative', zIndex: 2, maxWidth: 820, textAlign: 'center' }}
        >
          <div className="portal-eyebrow" style={{ marginBottom: 16 }}>
            {pt('contact_eyebrow')}
          </div>
          <h1
            style={{
              fontSize: 'clamp(2.2rem, 4.2vw, 3.35rem)',
              fontWeight: 850,
              letterSpacing: '-0.04em',
              lineHeight: 1.12,
              margin: '0 0 14px',
              color: '#ffffff',
            }}
          >
            {pt('contact_title')}
          </h1>
          <p
            style={{
              fontSize: 16,
              lineHeight: 1.7,
              color: '#cbd5e1',
              margin: '0 auto',
              maxWidth: 640,
            }}
          >
            {pt('contact_subtitle')}
          </p>
        </div>
      </section>

      {/* 2. Pure White Contrast Split Hub (Open Left Column Hairlines + Clean Right Brief Form) */}
      <section className="portal-blk-white">
        <div className="portal-container">
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 400px), 1fr))',
              gap: '44px 64px',
              alignItems: 'start',
            }}
          >
            {/* Left: Open Hairline Support Rows & SLA */}
            <div style={{ display: 'flex', flexDirection: 'column', gap: 28 }}>
              <div>
                <h2 style={{ fontSize: 22, fontWeight: 850, margin: '0 0 20px', color: '#0a0d16' }}>
                  {pt('contact_channels_title')}
                </h2>

                <div style={{ borderTop: '1px solid #e2e8f0' }}>
                  {/* Email Row */}
                  <div
                    style={{
                      padding: '18px 0',
                      borderBottom: '1px solid #e2e8f0',
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      gap: 12,
                    }}
                  >
                    <div style={{ display: 'flex', alignItems: 'center', gap: 14, minWidth: 0 }}>
                      <MailOutlined style={{ fontSize: 18, color: '#2559f6', flexShrink: 0 }} />
                      <div style={{ minWidth: 0 }}>
                        <div style={{ fontSize: 12.5, fontWeight: 600, color: '#64748b' }}>
                          {pt('contact_email_label')}
                        </div>
                        <div
                          style={{
                            fontSize: 15.5,
                            fontWeight: 700,
                            color: '#0a0d16',
                            wordBreak: 'break-all',
                          }}
                        >
                          {displayEmail}
                        </div>
                        {!configuredEmail && (
                          <div style={{ fontSize: 11.5, color: '#64748b', marginTop: 2 }}>
                            {pt('contact_email_fallback_hint')}
                          </div>
                        )}
                      </div>
                    </div>
                    <div style={{ display: 'flex', gap: 6, flexShrink: 0 }}>
                      <Button
                        size="small"
                        icon={<CopyOutlined />}
                        onClick={() => void copyWithFeedback(displayEmail, pt('btn_copied'))}
                      >
                        {pt('contact_copy_btn')}
                      </Button>
                      <Button size="small" type="primary" href={`mailto:${displayEmail}`}>
                        {pt('contact_mail_btn')}
                      </Button>
                    </div>
                  </div>

                  {/* Optional Phone Row */}
                  {contactPhone && (
                    <div
                      style={{
                        padding: '18px 0',
                        borderBottom: '1px solid #e2e8f0',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: 12,
                      }}
                    >
                      <div style={{ display: 'flex', alignItems: 'center', gap: 14 }}>
                        <PhoneOutlined style={{ fontSize: 18, color: '#2559f6' }} />
                        <div>
                          <div style={{ fontSize: 12.5, fontWeight: 600, color: '#64748b' }}>
                            {pt('contact_phone_label')}
                          </div>
                          <a
                            href={`tel:${contactPhone}`}
                            style={{ fontSize: 15, fontWeight: 650, color: '#0a0d16', textDecoration: 'none' }}
                          >
                            {contactPhone}
                          </a>
                        </div>
                      </div>
                      <Button
                        size="small"
                        icon={<CopyOutlined />}
                        onClick={() => void copyWithFeedback(contactPhone, pt('btn_copied'))}
                      >
                        {pt('contact_copy_btn')}
                      </Button>
                    </div>
                  )}

                  {/* Optional Address Row */}
                  {contactAddress && (
                    <div
                      style={{
                        padding: '18px 0',
                        borderBottom: '1px solid #e2e8f0',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: 12,
                      }}
                    >
                      <div style={{ display: 'flex', alignItems: 'center', gap: 14 }}>
                        <EnvironmentOutlined style={{ fontSize: 18, color: '#2559f6' }} />
                        <div>
                          <div style={{ fontSize: 12.5, fontWeight: 600, color: '#64748b' }}>
                            {pt('contact_address_label')}
                          </div>
                          <div style={{ fontSize: 14.5, color: '#0a0d16' }}>{contactAddress}</div>
                        </div>
                      </div>
                      <Button
                        size="small"
                        icon={<CopyOutlined />}
                        onClick={() => void copyWithFeedback(contactAddress, pt('btn_copied'))}
                      >
                        {pt('contact_copy_btn')}
                      </Button>
                    </div>
                  )}
                </div>
              </div>

              {/* Flush 2-Column Docs & Console Links */}
              <div
                className="portal-flush-grid"
                style={{
                  gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))',
                  background: '#ffffff',
                  borderColor: '#e2e8f0',
                }}
              >
                <Link
                  to="/docs"
                  className="portal-flush-cell"
                  style={{ borderColor: '#e2e8f0', textDecoration: 'none', padding: 20 }}
                >
                  <ReadOutlined style={{ fontSize: 18, color: '#2559f6', marginBottom: 8 }} />
                  <div style={{ fontSize: 14.5, fontWeight: 750, color: '#0a0d16', marginBottom: 4 }}>
                    {pt('contact_docs_label')}
                  </div>
                  <div style={{ fontSize: 12.5, color: '#475569', lineHeight: 1.55 }}>
                    {pt('contact_docs_val')}
                  </div>
                </Link>

                <Link
                  to={token ? consolePath : '/login'}
                  className="portal-flush-cell"
                  style={{ borderColor: '#e2e8f0', textDecoration: 'none', padding: 20 }}
                >
                  <DashboardOutlined style={{ fontSize: 18, color: '#2559f6', marginBottom: 8 }} />
                  <div style={{ fontSize: 14.5, fontWeight: 750, color: '#0a0d16', marginBottom: 4 }}>
                    {pt('contact_console_label')}
                  </div>
                  <div style={{ fontSize: 12.5, color: '#475569', lineHeight: 1.55 }}>
                    {pt('contact_console_val')}
                  </div>
                </Link>
              </div>

              {/* Open Unboxed SLA Scope Section */}
              <div style={{ paddingTop: 22, borderTop: '1px dashed #cbd5e1' }}>
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: 16 }}>
                  <span style={{ fontSize: 15.5, fontWeight: 750, color: '#0a0d16' }}>
                    {pt('contact_sla_title')}
                  </span>
                  <Tag color="blue" style={{ margin: 0, borderRadius: 999 }}>
                    SLA Active
                  </Tag>
                </div>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
                  {[
                    { title: pt('contact_sla_1_t'), desc: pt('contact_sla_1_d') },
                    { title: pt('contact_sla_2_t'), desc: pt('contact_sla_2_d') },
                    { title: pt('contact_sla_3_t'), desc: pt('contact_sla_3_d') },
                  ].map((item) => (
                    <div key={item.title} style={{ display: 'flex', alignItems: 'flex-start', gap: 10 }}>
                      <CheckCircleOutlined style={{ color: '#2559f6', marginTop: 4 }} />
                      <div>
                        <div style={{ fontSize: 14, fontWeight: 700, color: '#0a0d16' }}>
                          {item.title}
                        </div>
                        <div style={{ fontSize: 13, color: '#475569', lineHeight: 1.55 }}>
                          {item.desc}
                        </div>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            </div>

            {/* Right: Clean Flush Brief Generator */}
            <div
              style={{
                padding: '32px 30px',
                borderRadius: 16,
                background: '#f8fafc',
                border: '1px solid #e2e8f0',
              }}
            >
              <h2 style={{ fontSize: 20, fontWeight: 850, margin: '0 0 6px', color: '#0a0d16' }}>
                {pt('contact_form_title')}
              </h2>
              <p style={{ fontSize: 13.5, color: '#475569', lineHeight: 1.6, margin: '0 0 22px' }}>
                {pt('contact_form_sub')}
              </p>

              <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
                <div>
                  <label style={labelStyle}>{pt('contact_topic_label')}</label>
                  <Select
                    value={topic}
                    onChange={setTopic}
                    style={{ width: '100%' }}
                    size="large"
                    options={[
                      { value: 'tech', label: pt('contact_topic_tech') },
                      { value: 'ent', label: pt('contact_topic_ent') },
                      { value: 'partner', label: pt('contact_topic_partner') },
                      { value: 'deploy', label: pt('contact_topic_deploy') },
                    ]}
                  />
                </div>

                <div>
                  <label style={labelStyle}>{pt('contact_org_label')}</label>
                  <Input
                    size="large"
                    value={orgName}
                    onChange={(e) => setOrgName(e.target.value)}
                    placeholder={pt('contact_org_ph')}
                  />
                </div>

                <div>
                  <label style={labelStyle}>{pt('contact_reply_label')}</label>
                  <Input
                    size="large"
                    value={replyTo}
                    onChange={(e) => setReplyTo(e.target.value)}
                    placeholder={pt('contact_reply_ph')}
                  />
                </div>

                <div>
                  <label style={labelStyle}>{pt('contact_note_label')}</label>
                  <TextArea
                    rows={4}
                    value={notes}
                    onChange={(e) => setNotes(e.target.value)}
                    placeholder={pt('contact_note_ph')}
                  />
                </div>

                <pre
                  style={{
                    margin: 0,
                    padding: 14,
                    borderRadius: 10,
                    background: '#ffffff',
                    border: '1px solid #e2e8f0',
                    fontSize: 12,
                    fontFamily: 'var(--mono)',
                    color: '#334155',
                    whiteSpace: 'pre-wrap',
                    wordBreak: 'break-word',
                  }}
                >
                  {structuredBrief}
                </pre>

                <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10, marginTop: 4 }}>
                  <Button
                    type="primary"
                    size="large"
                    icon={<CopyOutlined />}
                    onClick={() => void copyWithFeedback(structuredBrief, pt('contact_brief_copied'))}
                    style={{ flex: '1 1 180px', borderRadius: 999, fontWeight: 600 }}
                  >
                    {pt('contact_btn_copy_brief')}
                  </Button>
                  <Button
                    size="large"
                    icon={<SendOutlined />}
                    onClick={handleOpenMail}
                    style={{ flex: '1 1 160px', borderRadius: 999, fontWeight: 600 }}
                  >
                    {pt('contact_btn_send_mail')}
                  </Button>
                </div>

                <div style={{ textAlign: 'right', marginTop: 4 }}>
                  <Link
                    to="/home/models"
                    style={{
                      fontSize: 13,
                      color: '#2559f6',
                      textDecoration: 'none',
                      fontWeight: 600,
                      display: 'inline-flex',
                      alignItems: 'center',
                      gap: 4,
                    }}
                  >
                    <span>{pt('btn_explore_models')}</span>
                    <ArrowRightOutlined style={{ fontSize: 11 }} />
                  </Link>
                </div>
              </div>
            </div>
          </div>
        </div>
      </section>
    </PortalLayout>
  );
};

const labelStyle: React.CSSProperties = {
  display: 'block',
  fontSize: 13,
  fontWeight: 600,
  color: '#0a0d16',
  marginBottom: 6,
};

export default PortalContact;
