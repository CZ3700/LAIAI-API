import React, { useEffect, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { Grid } from 'antd';
import { ArrowRightOutlined, CheckOutlined } from '@ant-design/icons';
import PortalLayout from './PortalLayout';
import { usePortalI18n } from './portalI18n';
import { EclipseOrbitSvg, PortalStarCanvas } from './PortalSciFiVisuals';

const { useBreakpoint } = Grid;

const GUIDE_SECTION_IDS = ['sec-01', 'sec-02', 'sec-03', 'sec-04'] as const;

const PortalPartners: React.FC = () => {
  const navigate = useNavigate();
  const screens = useBreakpoint();
  const { pt } = usePortalI18n();
  const [activeRuleIdx, setActiveRuleIdx] = useState<number>(0);
  const [activeGuideIdx, setActiveGuideIdx] = useState<number>(0);

  // Synchronize sticky left index highlight as visitor scrolls through /01–/04
  useEffect(() => {
    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (entry.isIntersecting) {
            const idx = GUIDE_SECTION_IDS.indexOf(entry.target.id as (typeof GUIDE_SECTION_IDS)[number]);
            if (idx >= 0) {
              setActiveGuideIdx(idx);
            }
          }
        }
      },
      { rootMargin: '-22% 0px -55% 0px', threshold: 0.1 },
    );

    for (const id of GUIDE_SECTION_IDS) {
      const el = document.getElementById(id);
      if (el) observer.observe(el);
    }

    return () => observer.disconnect();
  }, []);

  const rules = [
    {
      id: '01',
      tag: pt('partners_rule_1_tag'),
      title: pt('partners_rule_1_title'),
      desc: pt('partners_rule_1_desc'),
    },
    {
      id: '02',
      tag: pt('partners_rule_2_tag'),
      title: pt('partners_rule_2_title'),
      desc: pt('partners_rule_2_desc'),
    },
    {
      id: '03',
      tag: pt('partners_rule_3_tag'),
      title: pt('partners_rule_3_title'),
      desc: pt('partners_rule_3_desc'),
    },
    {
      id: '04',
      tag: pt('partners_rule_4_tag'),
      title: pt('partners_rule_4_title'),
      desc: pt('partners_rule_4_desc'),
    },
  ];

  const cases = [
    { title: pt('partners_case_1_t'), desc: pt('partners_case_1_d') },
    { title: pt('partners_case_2_t'), desc: pt('partners_case_2_d') },
    { title: pt('partners_case_3_t'), desc: pt('partners_case_3_d') },
    { title: pt('partners_case_4_t'), desc: pt('partners_case_4_d') },
  ];

  const guideNav = [
    { id: 'sec-01', num: pt('partners_s1_num'), title: pt('partners_s1_title') },
    { id: 'sec-02', num: pt('partners_s2_num'), title: pt('partners_s2_title') },
    { id: 'sec-03', num: pt('partners_s3_num'), title: pt('partners_s3_title') },
    { id: 'sec-04', num: pt('partners_s4_num'), title: pt('partners_s4_title') },
  ];

  const stepsList = pt('partners_s2_steps');
  const stabilityList = pt('partners_s3_bullets');
  const slaList = pt('partners_s4_bullets');

  const scrollToSection = (secId: string, idx: number) => {
    setActiveGuideIdx(idx);
    const el = document.getElementById(secId);
    if (el) {
      el.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
  };

  return (
    <PortalLayout activeKey="partners">
      {/* ── SEC 1: DARK COSMOS HERO STAGE (SPACIOUS & MINIMALIST) ── */}
      <section
        className="portal-cosmos-stage"
        style={{
          padding: '138px 0 92px',
          borderBottom: '1px solid rgba(255, 255, 255, 0.08)',
        }}
      >
        <PortalStarCanvas forceCosmos count={62} />

        <div className="portal-container" style={{ position: 'relative', zIndex: 2, textAlign: 'center' }}>
          <div style={{ maxWidth: 820, margin: '0 auto' }}>
            <div className="portal-eyebrow" style={{ marginBottom: 20 }}>
              {pt('partners_badge')}
            </div>

            <h1
              style={{
                fontSize: 'clamp(2.35rem, 4.15vw, 3.7rem)',
                fontWeight: 850,
                lineHeight: 1.1,
                letterSpacing: '-0.035em',
                margin: '0 0 18px',
                color: '#ffffff',
              }}
            >
              <span>{pt('partners_hero_title_1')}</span>
              <span className="portal-gradient-text" style={{ display: 'block', marginTop: 4 }}>
                {pt('partners_hero_title_2')}
              </span>
            </h1>

            <p
              style={{
                fontSize: 16,
                lineHeight: 1.7,
                color: '#cbd5e1',
                margin: '0 auto 28px',
                maxWidth: 600,
              }}
            >
              {pt('partners_hero_sub')}
            </p>

            <div
              style={{
                display: 'flex',
                flexWrap: 'wrap',
                justifyContent: 'center',
                gap: 10,
                marginBottom: 34,
              }}
            >
              {[pt('partners_pill_1'), pt('partners_pill_2'), pt('partners_pill_3')].map((pill) => (
                <div key={pill} className="portal-hero-pill">
                  <span className="portal-hero-pill-dot" />
                  <span>{pill}</span>
                </div>
              ))}
            </div>

            <button
              type="button"
              className="portal-neon-cta"
              onClick={() => navigate('/home/contact?topic=partner')}
            >
              <span>{pt('partners_hero_cta')}</span>
              <ArrowRightOutlined />
            </button>
          </div>
        </div>
      </section>

      {/* ── SEC 2: PURE WHITE CONTRAST STAGE · INTERACTIVE 4-CARD INTEGRATION MATRIX ── */}
      <section className="portal-blk-white" style={{ borderBottom: '1px solid rgba(15, 23, 42, 0.08)' }}>
        <div className="portal-container">
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 400px), 1fr))',
              gap: '40px 56px',
              alignItems: 'center',
            }}
          >
            {/* Left Minimalist Heading & Live Summary */}
            <div>
              <div className="portal-eyebrow portal-eyebrow-light" style={{ marginBottom: 16 }}>
                {pt('partners_rules_kicker')}
              </div>
              <h2
                style={{
                  fontSize: 'clamp(1.85rem, 3vw, 2.65rem)',
                  fontWeight: 850,
                  letterSpacing: '-0.03em',
                  lineHeight: 1.16,
                  margin: '0 0 12px',
                  color: '#0a0d16',
                }}
              >
                {pt('partners_rules_title')}
              </h2>
              <p style={{ fontSize: 15, lineHeight: 1.68, color: '#475569', margin: '0 0 24px', maxWidth: 440 }}>
                {pt('partners_rules_sub')}
              </p>

              {/* Clean unboxed top-ruled focused summary */}
              <div
                style={{
                  paddingTop: 18,
                  borderTop: '1px dashed #cbd5e1',
                }}
              >
                <div
                  style={{
                    fontSize: 12,
                    fontFamily: 'var(--mono)',
                    fontWeight: 700,
                    color: '#2559f6',
                    marginBottom: 6,
                  }}
                >
                  /{rules[activeRuleIdx].id} · {rules[activeRuleIdx].tag}
                </div>
                <div style={{ fontSize: 16.5, fontWeight: 800, color: '#0a0d16', marginBottom: 4 }}>
                  {rules[activeRuleIdx].title}
                </div>
                <div style={{ fontSize: 14, lineHeight: 1.6, color: '#475569' }}>
                  {rules[activeRuleIdx].desc}
                </div>
              </div>
            </div>

            {/* Right Interactive 4-Card Showcase (Frost Slate vs Luminous Electric Blue) */}
            <div className="portal-rule-stage">
              {rules.map((item, idx) => {
                const isFront = activeRuleIdx === idx;
                return (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => setActiveRuleIdx(idx)}
                    className={`portal-rule-card-light ${isFront ? 'is-front' : ''}`}
                  >
                    <div
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        marginBottom: 14,
                      }}
                    >
                      <span
                        style={{
                          fontFamily: 'var(--mono)',
                          fontSize: 12.5,
                          fontWeight: 700,
                          color: isFront ? '#dbeafe' : '#2559f6',
                        }}
                      >
                        /{item.id}
                      </span>
                      <span
                        style={{
                          fontSize: 11.5,
                          fontWeight: 700,
                          padding: '3px 10px',
                          borderRadius: 999,
                          background: isFront ? 'rgba(255,255,255,0.2)' : '#e0e7ff',
                          color: isFront ? '#ffffff' : '#1d4ed8',
                        }}
                      >
                        {item.tag}
                      </span>
                    </div>
                    <div
                      style={{
                        fontSize: 17,
                        fontWeight: 800,
                        color: isFront ? '#ffffff' : '#0a0d16',
                        marginBottom: 6,
                      }}
                    >
                      {item.title}
                    </div>
                    <div
                      style={{
                        fontSize: 13.5,
                        lineHeight: 1.6,
                        color: isFront ? 'rgba(255,255,255,0.92)' : '#475569',
                      }}
                    >
                      {item.desc}
                    </div>
                  </button>
                );
              })}
            </div>
          </div>
        </div>
      </section>

      {/* ── SEC 3: DARK COSMOS UNBOXED 2x2 ECOSYSTEM TRACKS + ECLIPSED PLANET ── */}
      <section
        className="portal-cosmos-stage"
        style={{
          padding: '104px 0',
          borderBottom: '1px solid rgba(255, 255, 255, 0.08)',
        }}
      >
        <div className="portal-container" style={{ position: 'relative', zIndex: 2 }}>
          {screens.lg && (
            <div
              aria-hidden="true"
              style={{
                position: 'absolute',
                right: -32,
                top: '50%',
                transform: 'translateY(-48%)',
                zIndex: 0,
                opacity: 0.94,
                pointerEvents: 'none',
              }}
            >
              <EclipseOrbitSvg />
            </div>
          )}

          <div style={{ position: 'relative', zIndex: 2, maxWidth: 740 }}>
            <h2
              style={{
                fontSize: 'clamp(1.85rem, 3vw, 2.65rem)',
                fontWeight: 850,
                letterSpacing: '-0.03em',
                margin: '0 0 10px',
                color: '#ffffff',
              }}
            >
              {pt('partners_cases_title')}
            </h2>
            <p style={{ fontSize: 15, color: '#94a3b8', margin: '0 0 46px', maxWidth: 560 }}>
              {pt('partners_cases_sub')}
            </p>

            {/* Unboxed Open Typography Items (Zero Card Borders, Vertical Blue Accent Bar Only) */}
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 280px), 1fr))',
                gap: '38px 44px',
              }}
            >
              {cases.map((c) => (
                <div key={c.title} className="portal-accent-item">
                  <h3 style={{ fontSize: 17.5, fontWeight: 750, color: '#ffffff', margin: '0 0 8px' }}>
                    {c.title}
                  </h3>
                  <p style={{ fontSize: 14, lineHeight: 1.65, color: '#94a3b8', margin: 0 }}>
                    {c.desc}
                  </p>
                </div>
              ))}
            </div>
          </div>
        </div>
      </section>

      {/* ── SEC 4: COOL SLATE CONTRAST · STICKY INDEX + SCROLLABLE UNBOXED /01–/04 PANELS ── */}
      <section className="portal-blk-slate">
        <div className="portal-container">
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: screens.lg ? 'minmax(260px, 0.7fr) 1.4fr' : '1fr',
              gap: '40px 64px',
              alignItems: 'start',
            }}
          >
            {/* Left Sticky Minimalist Navigation Index (Zero Boxed Pill Frames, Synced on Scroll) */}
            <div style={screens.lg ? { position: 'sticky', top: 96 } : undefined}>
              <div className="portal-eyebrow portal-eyebrow-light" style={{ marginBottom: 14 }}>
                {pt('partners_rules_kicker')}
              </div>
              <h2
                style={{
                  fontSize: 'clamp(1.75rem, 2.7vw, 2.35rem)',
                  fontWeight: 850,
                  letterSpacing: '-0.03em',
                  margin: '0 0 12px',
                  color: '#0a0d16',
                }}
              >
                {pt('partners_guide_title')}
              </h2>
              <p style={{ fontSize: 13.5, lineHeight: 1.65, color: '#64748b', margin: '0 0 28px', maxWidth: 320 }}>
                {pt('partners_guide_warn')}
              </p>

              <nav aria-label="Integration spec sections" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
                {guideNav.map((nav, idx) => {
                  const active = activeGuideIdx === idx;
                  return (
                    <button
                      key={nav.id}
                      type="button"
                      onClick={() => scrollToSection(nav.id, idx)}
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        gap: 12,
                        padding: '4px 0',
                        border: 'none',
                        background: 'transparent',
                        cursor: 'pointer',
                        textAlign: 'left',
                        color: active ? '#0a0d16' : '#64748b',
                        fontWeight: active ? 750 : 500,
                        fontSize: 14.5,
                        transition: 'color 0.16s ease',
                      }}
                    >
                      <span
                        style={{
                          width: 8,
                          height: 8,
                          borderRadius: 2,
                          background: active ? '#2559f6' : 'transparent',
                          border: active ? '1px solid #2559f6' : '1px solid #94a3b8',
                          flexShrink: 0,
                          transition: 'all 0.16s ease',
                        }}
                      />
                      <span style={{ fontFamily: 'var(--mono)', fontSize: 12.5, color: active ? '#2559f6' : '#94a3b8' }}>
                        {nav.num}
                      </span>
                      <span>{nav.title}</span>
                    </button>
                  );
                })}
              </nav>
            </div>

            {/* Right Clean Scrollable /01–/04 Panels (Zero Nested Boxes Inside!) */}
            <div style={{ display: 'flex', flexDirection: 'column', gap: 22 }}>
              {/* /01 Core Stack Capabilities: Flat 2x2 Bullet Grid (No Nested Boxes) */}
              <div
                id="sec-01"
                className={`portal-detail-panel ${activeGuideIdx === 0 ? 'is-highlighted' : ''}`}
              >
                <div
                  style={{
                    paddingBottom: 16,
                    marginBottom: 24,
                    borderBottom: '1px dashed #cbd5e1',
                  }}
                >
                  <div style={{ fontSize: 13, fontWeight: 800, color: '#2559f6', fontFamily: 'var(--mono)', marginBottom: 6 }}>
                    /01
                  </div>
                  <h3 style={{ fontSize: 21, fontWeight: 800, color: '#0a0d16', margin: 0 }}>
                    {pt('partners_s1_title')}
                  </h3>
                </div>

                <div
                  style={{
                    display: 'grid',
                    gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 240px), 1fr))',
                    gap: '24px 36px',
                  }}
                >
                  {[
                    { t: pt('partners_s1_d1_t'), d: pt('partners_s1_d1_d') },
                    { t: pt('partners_s1_d2_t'), d: pt('partners_s1_d2_d') },
                    { t: pt('partners_s1_d3_t'), d: pt('partners_s1_d3_d') },
                    { t: pt('partners_s1_d4_t'), d: pt('partners_s1_d4_d') },
                  ].map((item) => (
                    <div key={item.t}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 4 }}>
                        <span
                          style={{
                            width: 6,
                            height: 6,
                            borderRadius: '50%',
                            background: '#2559f6',
                            flexShrink: 0,
                          }}
                        />
                        <span style={{ fontSize: 15, fontWeight: 750, color: '#0a0d16' }}>{item.t}</span>
                      </div>
                      <div style={{ fontSize: 13.5, lineHeight: 1.6, color: '#475569', paddingLeft: 14 }}>
                        {item.d}
                      </div>
                    </div>
                  ))}
                </div>
              </div>

              {/* /02 Four Steps to Integrate: Concise Flat Numbered List (No Nested Boxes) */}
              <div
                id="sec-02"
                className={`portal-detail-panel ${activeGuideIdx === 1 ? 'is-highlighted' : ''}`}
              >
                <div
                  style={{
                    paddingBottom: 16,
                    marginBottom: 20,
                    borderBottom: '1px dashed #cbd5e1',
                  }}
                >
                  <div style={{ fontSize: 13, fontWeight: 800, color: '#2559f6', fontFamily: 'var(--mono)', marginBottom: 6 }}>
                    /02
                  </div>
                  <h3 style={{ fontSize: 21, fontWeight: 800, color: '#0a0d16', margin: 0 }}>
                    {pt('partners_s2_title')}
                  </h3>
                </div>

                <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                  {stepsList.map((stepText, idx) => (
                    <div key={idx} style={{ display: 'flex', alignItems: 'baseline', gap: 10 }}>
                      <span
                        style={{
                          fontFamily: 'var(--mono)',
                          fontSize: 13,
                          fontWeight: 700,
                          color: '#2559f6',
                          flexShrink: 0,
                        }}
                      >
                        {idx + 1}.
                      </span>
                      <span style={{ fontSize: 14.5, lineHeight: 1.65, color: '#334155' }}>
                        {stepText}
                      </span>
                    </div>
                  ))}
                </div>
              </div>

              {/* /03 Protocol Guarantees: Flat Clean List */}
              <div
                id="sec-03"
                className={`portal-detail-panel ${activeGuideIdx === 2 ? 'is-highlighted' : ''}`}
              >
                <div
                  style={{
                    paddingBottom: 16,
                    marginBottom: 20,
                    borderBottom: '1px dashed #cbd5e1',
                  }}
                >
                  <div style={{ fontSize: 13, fontWeight: 800, color: '#2559f6', fontFamily: 'var(--mono)', marginBottom: 6 }}>
                    /03
                  </div>
                  <h3 style={{ fontSize: 21, fontWeight: 800, color: '#0a0d16', margin: 0 }}>
                    {pt('partners_s3_title')}
                  </h3>
                </div>

                <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                  {stabilityList.map((bullet, idx) => (
                    <div key={idx} style={{ display: 'flex', alignItems: 'flex-start', gap: 10 }}>
                      <CheckOutlined style={{ color: '#2559f6', marginTop: 4, flexShrink: 0 }} />
                      <span style={{ fontSize: 14.5, lineHeight: 1.65, color: '#334155' }}>
                        {bullet}
                      </span>
                    </div>
                  ))}
                </div>
              </div>

              {/* /04 Enterprise SLA: Flat Clean List */}
              <div
                id="sec-04"
                className={`portal-detail-panel ${activeGuideIdx === 3 ? 'is-highlighted' : ''}`}
              >
                <div
                  style={{
                    paddingBottom: 16,
                    marginBottom: 20,
                    borderBottom: '1px dashed #cbd5e1',
                  }}
                >
                  <div style={{ fontSize: 13, fontWeight: 800, color: '#2559f6', fontFamily: 'var(--mono)', marginBottom: 6 }}>
                    /04
                  </div>
                  <h3 style={{ fontSize: 21, fontWeight: 800, color: '#0a0d16', margin: 0 }}>
                    {pt('partners_s4_title')}
                  </h3>
                </div>

                <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                  {slaList.map((bullet, idx) => (
                    <div key={idx} style={{ display: 'flex', alignItems: 'flex-start', gap: 10 }}>
                      <CheckOutlined style={{ color: '#0891b2', marginTop: 4, flexShrink: 0 }} />
                      <span style={{ fontSize: 14.5, lineHeight: 1.65, color: '#334155' }}>
                        {bullet}
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            </div>
          </div>
        </div>
      </section>

      {/* ── SEC 5: DARK COSMOS CLOSING CTA ── */}
      <section className="portal-cosmos-stage" style={{ padding: '88px 0' }}>
        <div className="portal-container" style={{ textAlign: 'center', position: 'relative', zIndex: 2 }}>
          <div style={{ maxWidth: 700, margin: '0 auto' }}>
            <h2
              style={{
                fontSize: 'clamp(1.75rem, 3vw, 2.55rem)',
                fontWeight: 850,
                letterSpacing: '-0.03em',
                color: '#ffffff',
                margin: '0 0 12px',
              }}
            >
              {pt('partners_closing_title')}
            </h2>
            <p style={{ fontSize: 15, color: '#94a3b8', lineHeight: 1.7, margin: '0 0 28px' }}>
              {pt('partners_closing_sub')}
            </p>
            <button
              type="button"
              className="portal-neon-cta"
              onClick={() => navigate('/home/contact?topic=partner')}
            >
              <span>{pt('partners_closing_btn')}</span>
              <ArrowRightOutlined />
            </button>
          </div>
        </div>
      </section>
    </PortalLayout>
  );
};

export default PortalPartners;
