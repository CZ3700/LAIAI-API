import React from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { Button, Tag } from 'antd';
import { ArrowRightOutlined } from '@ant-design/icons';
import useSettingsStore from '../../store/settings';
import { localizeClassificationName } from '../../utils/language';
import PortalLayout from './PortalLayout';
import { usePortalI18n } from './portalI18n';
import { usePortalData } from './usePortalData';
import { ECOSYSTEM_TILES, ProviderBrandMark } from './ProviderBrandIcons';
import { DottedWorldMapSvg, PortalStarCanvas } from './PortalSciFiVisuals';

const PortalAbout: React.FC = () => {
  const navigate = useNavigate();
  const { pt, isEn } = usePortalI18n();
  const { settings } = useSettingsStore();
  const catalog = usePortalData();

  const site = settings?.site;
  const siteName = site?.name || 'LAIAI';

  const profileRows = pt('about_profile_rows');
  const missionCards = pt('about_mission_cards');
  const workloadCards = pt('about_trust_cards');

  return (
    <PortalLayout activeKey="about">
      {/* ── SEC 0: DARK COSMOS GLOBAL COVERAGE + UNBOXED METRICS ── */}
      <section
        className="portal-cosmos-stage"
        style={{
          padding: '136px 0 88px',
          borderBottom: '1px solid rgba(255, 255, 255, 0.08)',
        }}
      >
        <PortalStarCanvas forceCosmos count={46} />

        <div
          aria-hidden="true"
          style={{
            position: 'absolute',
            inset: '40px 0 auto 0',
            maxWidth: 1120,
            margin: '0 auto',
            opacity: 0.42,
            pointerEvents: 'none',
            zIndex: 0,
          }}
        >
          <DottedWorldMapSvg variant="dark" />
        </div>

        <div className="portal-container" style={{ position: 'relative', zIndex: 2 }}>
          <div style={{ maxWidth: 820, margin: '0 auto 52px', textAlign: 'center' }}>
            <div className="portal-eyebrow" style={{ marginBottom: 16 }}>
              {pt('about_eyebrow')}
            </div>
            <h1
              style={{
                fontSize: 'clamp(2.3rem, 4.3vw, 3.6rem)',
                fontWeight: 850,
                letterSpacing: '-0.035em',
                lineHeight: 1.12,
                margin: '0 0 16px',
                color: '#ffffff',
              }}
            >
              {pt('about_title_prefix')}
              <span className="portal-gradient-text">{siteName}</span>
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
              {pt('about_subtitle')}
            </p>
          </div>

          {/* Open 4-Column Unboxed Metrics Strip (RelayRouter /about Reach Style) */}
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))',
              gap: '24px 36px',
              maxWidth: 1020,
              margin: '0 auto 36px',
              padding: '28px 0',
              borderTop: '1px dashed rgba(255, 255, 255, 0.14)',
              borderBottom: '1px dashed rgba(255, 255, 255, 0.14)',
            }}
          >
            {[
              { value: '10B+', label: pt('about_stat_tokens'), color: '#7cf6f8' },
              {
                value: catalog.totalModels > 0 ? `${catalog.totalModels}+` : '200+',
                label: pt('about_stat_models'),
                color: '#ffffff',
              },
              {
                value: catalog.providers.length > 0 ? `${catalog.providers.length}+` : '25+',
                label: pt('about_stat_providers'),
                color: '#ffffff',
              },
              { value: '99.99%', label: pt('about_stat_uptime'), color: '#34d399' },
            ].map((item) => (
              <div key={item.label} style={{ textAlign: 'center' }}>
                <div
                  style={{
                    fontSize: 'clamp(2rem, 3.3vw, 2.75rem)',
                    fontWeight: 850,
                    letterSpacing: '-0.03em',
                    color: item.color,
                    lineHeight: 1.1,
                  }}
                >
                  {item.value}
                </div>
                <div style={{ marginTop: 6, fontSize: 13, color: '#94a3b8', fontWeight: 500 }}>
                  {item.label}
                </div>
              </div>
            ))}
          </div>

          {/* 4 Minimal Protocol Engine Pills */}
          <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'center', gap: 10 }}>
            {[
              { label: 'OpenAI Chat & Responses', dot: '#7cf6f8' },
              { label: 'Claude Messages Native', dot: '#60a5fa' },
              { label: 'Gemini Native /v1beta', dot: '#38bdf8' },
              { label: 'Seedance Async Video', dot: '#34d399' },
            ].map((eng) => (
              <div key={eng.label} className="portal-hero-pill">
                <span
                  style={{
                    width: 7,
                    height: 7,
                    borderRadius: '50%',
                    background: eng.dot,
                    boxShadow: `0 0 8px ${eng.dot}`,
                  }}
                />
                <span>{eng.label}</span>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* ── SEC 1: PURE WHITE ARCHITECTURE OVERVIEW (OPEN TWO-COLUMN SPLIT) ── */}
      <section className="portal-blk-white">
        <div className="portal-container">
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 420px), 1fr))',
              gap: '40px 64px',
              alignItems: 'start',
            }}
          >
            <div>
              <div className="portal-eyebrow portal-eyebrow-light" style={{ marginBottom: 14 }}>
                {pt('about_who_kicker')}
              </div>
              <h2
                style={{
                  fontSize: 'clamp(1.85rem, 3.1vw, 2.7rem)',
                  fontWeight: 850,
                  letterSpacing: '-0.03em',
                  lineHeight: 1.16,
                  margin: 0,
                  color: '#0a0d16',
                }}
              >
                <span className="portal-gradient-text-deep">{pt('about_who_title')}</span>
              </h2>
            </div>

            <div style={{ display: 'flex', flexDirection: 'column', gap: 22 }}>
              <p style={{ fontSize: 15.5, lineHeight: 1.72, color: '#334155', margin: 0 }}>
                {pt('about_who_p1')} {pt('about_who_p2')}
              </p>

              {/* Hairline Row Table (RelayRouter Entity Spec Table Style) */}
              <div
                style={{
                  borderRadius: 14,
                  border: '1px solid #e2e8f0',
                  overflow: 'hidden',
                  background: '#ffffff',
                }}
              >
                {profileRows.map((row, idx) => (
                  <div
                    key={row.k}
                    style={{
                      display: 'grid',
                      gridTemplateColumns: 'minmax(110px, 0.35fr) 1fr',
                      borderTop: idx > 0 ? '1px solid #e2e8f0' : 'none',
                      fontSize: 13.5,
                    }}
                  >
                    <span
                      style={{
                        padding: '13px 16px',
                        background: '#f8fafc',
                        borderRight: '1px solid #e2e8f0',
                        color: '#64748b',
                        fontWeight: 600,
                      }}
                    >
                      {row.k}
                    </span>
                    <span style={{ padding: '13px 18px', color: '#0a0d16', fontWeight: 600 }}>
                      {row.v}
                    </span>
                  </div>
                ))}
              </div>
            </div>
          </div>
        </div>
      </section>

      {/* ── SEC 2: COOL SLATE ENGINEERING FOCUS (FLUSH 3-COLUMN GRID) ── */}
      <section className="portal-blk-slate">
        <div className="portal-container">
          <div style={{ textAlign: 'center', maxWidth: 680, margin: '0 auto 42px' }}>
            <div className="portal-eyebrow portal-eyebrow-light" style={{ marginBottom: 12 }}>
              {pt('about_mission_tag')}
            </div>
            <h2
              style={{
                fontSize: 'clamp(1.75rem, 2.9vw, 2.55rem)',
                fontWeight: 850,
                letterSpacing: '-0.03em',
                margin: 0,
                color: '#0a0d16',
              }}
            >
              {pt('about_mission_title')}
            </h2>
          </div>

          <div
            className="portal-flush-grid"
            style={{
              gridTemplateColumns: 'repeat(auto-fit, minmax(260px, 1fr))',
              background: '#ffffff',
              borderColor: '#e2e8f0',
              marginBottom: 34,
            }}
          >
            {missionCards.map((card) => (
              <div key={card.n} className="portal-flush-cell" style={{ borderColor: '#e2e8f0' }}>
                <div
                  style={{
                    fontFamily: 'var(--mono)',
                    fontSize: 12.5,
                    fontWeight: 800,
                    color: '#2559f6',
                    marginBottom: 12,
                  }}
                >
                  [{card.n}]
                </div>
                <h3 style={{ fontSize: 18, fontWeight: 800, color: '#0a0d16', margin: '0 0 8px' }}>
                  {card.t}
                </h3>
                <p style={{ fontSize: 14, lineHeight: 1.65, color: '#475569', margin: 0 }}>
                  {card.d}
                </p>
              </div>
            ))}
          </div>

          <div style={{ textAlign: 'center' }}>
            <Link
              to="/home/models"
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 6,
                padding: '9px 22px',
                borderRadius: 999,
                background: '#ffffff',
                border: '1px solid #cbd5e1',
                color: '#2559f6',
                fontSize: 14,
                fontWeight: 700,
                textDecoration: 'none',
              }}
            >
              {pt('about_mission_cta')}
            </Link>
          </div>
        </div>
      </section>

      {/* ── SEC 3: PURE WHITE WORKLOADS + FLUSH 12-PROVIDER MODEL MATRIX ── */}
      <section className="portal-blk-white">
        <div className="portal-container">
          <div style={{ textAlign: 'center', maxWidth: 680, margin: '0 auto 38px' }}>
            <div className="portal-eyebrow portal-eyebrow-light" style={{ marginBottom: 12 }}>
              {pt('about_trust_kicker')}
            </div>
            <h2
              style={{
                fontSize: 'clamp(1.7rem, 2.7vw, 2.35rem)',
                fontWeight: 850,
                letterSpacing: '-0.03em',
                margin: 0,
                color: '#0a0d16',
              }}
            >
              {pt('about_trust_title')}
            </h2>
          </div>

          <div
            className="portal-flush-grid-3"
            style={{
              marginBottom: 56,
            }}
          >
            {workloadCards.map((card) => (
              <div key={card.t} className="portal-flush-cell" style={{ borderColor: '#e2e8f0' }}>
                <h3 style={{ fontSize: 16, fontWeight: 750, color: '#0a0d16', margin: '0 0 6px' }}>
                  {card.t}
                </h3>
                <p style={{ fontSize: 13.5, lineHeight: 1.6, color: '#475569', margin: 0 }}>
                  {card.d}
                </p>
              </div>
            ))}
          </div>

          <div style={{ textAlign: 'center', maxWidth: 660, margin: '0 auto 28px' }}>
            <h3
              style={{
                fontSize: 'clamp(1.5rem, 2.4vw, 2.05rem)',
                fontWeight: 850,
                margin: '0 0 8px',
                color: '#0a0d16',
              }}
            >
              {pt('about_ecosystem_title')}
            </h3>
            <p style={{ margin: 0, color: '#475569', fontSize: 14.5 }}>
              {pt('about_ecosystem_sub')}
            </p>
          </div>

          <div className="portal-flush-grid-4">
            {ECOSYSTEM_TILES.map((tile) => (
              <div
                key={tile.key}
                className="portal-flush-cell"
                onClick={() => navigate(`/home/models?q=${encodeURIComponent(tile.key)}`)}
                style={{
                  borderColor: '#e2e8f0',
                  cursor: 'pointer',
                  padding: '20px 22px',
                  display: 'flex',
                  alignItems: 'center',
                  gap: 14,
                }}
              >
                <span style={{ color: '#0a0d16', flexShrink: 0 }}>
                  <ProviderBrandMark hint={tile.key} size={22} />
                </span>
                <div style={{ minWidth: 0 }}>
                  <div style={{ fontWeight: 750, fontSize: 14.5, color: '#0a0d16' }}>
                    {isEn ? tile.nameEn : tile.name}
                  </div>
                  <div style={{ fontSize: 12, color: '#64748b', marginTop: 2 }}>
                    {isEn ? tile.roleEn : tile.roleZh}
                  </div>
                </div>
              </div>
            ))}
          </div>

          {catalog.providers.length > 0 && (
            <div style={{ marginTop: 26, textAlign: 'center' }}>
              <span style={{ fontSize: 13, color: '#475569', marginRight: 10 }}>
                {pt('about_live_providers_label')}
              </span>
              {catalog.providers.map((prov) => {
                const label = localizeClassificationName(
                  { name: prov.name, name_en: prov.name_en },
                  isEn ? 'en' : 'zh',
                  (_k, d) => d,
                );
                return (
                  <Tag
                    key={prov.id}
                    onClick={() => navigate(`/home/models?q=${encodeURIComponent(label)}`)}
                    style={{
                      cursor: 'pointer',
                      borderRadius: 999,
                      marginBottom: 6,
                      padding: '2px 10px',
                      background: '#ffffff',
                      borderColor: '#cbd5e1',
                      color: '#0a0d16',
                    }}
                  >
                    {label}
                    {prov.model_count ? ` (${prov.model_count})` : ''}
                  </Tag>
                );
              })}
            </div>
          )}

          {/* Clean Hairline NDA Strip */}
          <div
            style={{
              marginTop: 36,
              paddingTop: 24,
              borderTop: '1px solid #cbd5e1',
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 16,
            }}
          >
            <span style={{ fontSize: 14, fontWeight: 650, color: '#0a0d16' }}>
              {pt('about_trust_note')}
            </span>
            <Button
              type="primary"
              icon={<ArrowRightOutlined />}
              iconPlacement="end"
              onClick={() => navigate('/home/contact?topic=ent')}
              style={{ borderRadius: 999, fontWeight: 600 }}
            >
              {pt('nav_contact')}
            </Button>
          </div>
        </div>
      </section>

      {/* ── SEC 5: DARK COSMOS VISION CLOSING ── */}
      <section className="portal-cosmos-stage" style={{ padding: '88px 0' }}>
        <PortalStarCanvas forceCosmos count={34} />
        <div
          className="portal-container"
          style={{ position: 'relative', zIndex: 2, textAlign: 'center', maxWidth: 780 }}
        >
          <div className="portal-eyebrow" style={{ marginBottom: 14 }}>
            {pt('about_vision_kicker')}
          </div>
          <h2
            style={{
              fontSize: 'clamp(1.75rem, 3vw, 2.55rem)',
              fontWeight: 850,
              letterSpacing: '-0.03em',
              margin: '0 0 12px',
              color: '#ffffff',
            }}
          >
            {pt('about_vision_title')}
          </h2>
          <p style={{ fontSize: 15, lineHeight: 1.7, color: '#94a3b8', margin: '0 0 30px' }}>
            {pt('about_vision_desc')}
          </p>
          <div style={{ display: 'flex', justifyContent: 'center', gap: 12, flexWrap: 'wrap' }}>
            <button
              type="button"
              className="portal-neon-cta"
              onClick={() => navigate('/home/models')}
            >
              <span>{pt('btn_explore_models')}</span>
              <ArrowRightOutlined />
            </button>
            <Button
              size="large"
              onClick={() => navigate('/home/contact?topic=deploy')}
              style={{
                height: 48,
                paddingInline: 26,
                borderRadius: 999,
                fontWeight: 600,
                color: '#f8fafc',
                background: 'rgba(255, 255, 255, 0.08)',
                borderColor: 'rgba(255, 255, 255, 0.2)',
              }}
            >
              {pt('nav_contact')}
            </Button>
          </div>
        </div>
      </section>
    </PortalLayout>
  );
};

export default PortalAbout;
