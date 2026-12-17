import React from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { ArrowRight, Layers, Radio, Terminal, Video } from 'lucide-react';
import PortalLayout from './PortalLayout';
import { usePortalCraftCopy } from './portalCraftCopy';
import { usePortalData } from './usePortalData';
import { ECOSYSTEM_TILES, ProviderBrandMark } from './ProviderBrandIcons';
import { HalftoneDotCanvas, HalftonePrismArt, useEditorialReveal } from './PortalHalftoneVisuals';

const MODALITY_ICONS = [Terminal, Radio, Video, Layers] as const;

const PortalAbout: React.FC = () => {
  const navigate = useNavigate();
  const { copy, isEn } = usePortalCraftCopy();
  const catalog = usePortalData();
  useEditorialReveal();

  const stats = [
    {
      value: catalog.totalModels > 0 ? `${catalog.totalModels}+` : '80+',
      label: copy.about.statsLabels.models,
    },
    {
      value: catalog.providers.length > 0 ? `${catalog.providers.length}+` : '12+',
      label: copy.about.statsLabels.providers,
    },
    {
      value: catalog.publicGroups.length > 0 ? `${catalog.publicGroups.length}` : '4',
      label: copy.about.statsLabels.groups,
    },
  ];

  return (
    <PortalLayout activeKey="about">
      {/* Editorial Header */}
      <section className="ed-subhero">
        <div className="ed-wrap">
          <div style={{ maxWidth: 680 }} data-reveal="">
            <h1 className="ed-h1">{copy.about.title}</h1>
            <p className="ed-lead">{copy.about.subtitle}</p>
            <div className="ed-hero-actions">
              <Link to="/home/models" className="ed-btn-primary">
                <span>{copy.about.primaryCta}</span>
                <ArrowRight size={15} />
              </Link>
              <Link to="/home/contact" className="ed-btn-secondary">
                {copy.about.secondaryCta}
              </Link>
            </div>
          </div>
        </div>
      </section>

      {/* Live Hairline Stats */}
      <section className="ed-section" style={{ paddingTop: 0, borderTop: 0 }}>
        <div className="ed-wrap">
          <div className="ed-hairline-grid-3" data-reveal="">
            {stats.map((item) => (
              <div key={item.label} className="ed-cell">
                <div className="ed-kpi-num">{item.value}</div>
                <p className="ed-body-muted">{item.label}</p>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* 01 — Four Modality Domains (2x2 Hairline Grid) */}
      <section className="ed-section">
        <div className="ed-wrap">
          <div className="ed-section-head" data-reveal="">
            <span className="ed-index">{copy.about.modalities.index}</span>
            <h2 className="ed-h2">{copy.about.modalities.title}</h2>
          </div>

          <div className="ed-hairline-grid-2" data-reveal="">
            {copy.about.modalities.items.map((item, idx) => {
              const IconComp = MODALITY_ICONS[idx % MODALITY_ICONS.length];
              return (
                <div key={item.title} className="ed-cell">
                  <IconComp size={18} className="ed-cell-icon" aria-hidden="true" />
                  <h3 className="ed-h3">{item.title}</h3>
                  <p className="ed-body-muted">{item.desc}</p>
                </div>
              );
            })}
          </div>
        </div>
      </section>

      {/* 02 — Upstream Ecosystem (4x3 Hairline Grid) */}
      <section className="ed-section">
        <div className="ed-wrap">
          <div className="ed-section-head" data-reveal="">
            <span className="ed-index">{copy.about.ecosystem.index}</span>
            <h2 className="ed-h2">{copy.about.ecosystem.title}</h2>
            <p className="ed-lead">{copy.about.ecosystem.subtitle}</p>
          </div>

          <div className="ed-hairline-grid-4" data-reveal="">
            {ECOSYSTEM_TILES.map((item) => (
              <div key={item.key} className="ed-cell">
                <div className="ed-provider-icon-box">
                  <ProviderBrandMark hint={item.key} size={18} />
                </div>
                <h3 className="ed-h3">{isEn ? item.nameEn : item.name}</h3>
                <p className="ed-body-muted">{isEn ? item.roleEn : item.roleZh}</p>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* 03 — Engineering Principles (3-Step Horizontal Strip) */}
      <section className="ed-section">
        <div className="ed-wrap">
          <div className="ed-section-head" data-reveal="">
            <span className="ed-index">{copy.about.principles.index}</span>
            <h2 className="ed-h2">{copy.about.principles.title}</h2>
          </div>

          <div className="ed-steps-grid">
            {copy.about.principles.items.map((item, idx) => (
              <div
                key={item.num}
                className="ed-step-item"
                data-reveal=""
                style={{ '--reveal-delay': `${idx * 100}ms` } as React.CSSProperties}
              >
                <div className="ed-step-top">
                  <span className="ed-step-num">{item.num}</span>
                  <span className="ed-step-line" aria-hidden="true" />
                </div>
                <h3 className="ed-h3">{item.title}</h3>
                <p className="ed-body-muted">{item.desc}</p>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* Bottom CTA */}
      <section className="ed-section">
        <div className="ed-wrap">
          <div className="ed-cta-card" data-reveal="">
            <HalftoneDotCanvas variant="cta" className="ed-cta-backdrop" />

            <div className="ed-cta-copy">
              <h2 className="ed-h2">{copy.about.cta.title}</h2>
              <p className="ed-lead">{copy.about.cta.subtitle}</p>
              <div className="ed-hero-actions">
                <button
                  type="button"
                  onClick={() => navigate('/docs')}
                  className="ed-btn-primary"
                >
                  <span>{copy.about.cta.primary}</span>
                  <ArrowRight size={15} />
                </button>
                <Link to="/home/models" className="ed-btn-secondary">
                  {copy.about.cta.secondary}
                </Link>
              </div>
            </div>

            <div className="ed-cta-art" aria-hidden="true">
              <HalftonePrismArt compact />
            </div>
          </div>
        </div>
      </section>
    </PortalLayout>
  );
};

export default PortalAbout;
