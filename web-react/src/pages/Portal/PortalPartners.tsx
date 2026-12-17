import React from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { ArrowRight, Check } from 'lucide-react';
import PortalLayout from './PortalLayout';
import { usePortalCraftCopy } from './portalCraftCopy';
import { HalftoneDotCanvas, HalftonePrismArt, useEditorialReveal } from './PortalHalftoneVisuals';

const PortalPartners: React.FC = () => {
  const navigate = useNavigate();
  const { copy } = usePortalCraftCopy();
  useEditorialReveal();

  return (
    <PortalLayout activeKey="partners">
      {/* Editorial Header */}
      <section className="ed-subhero">
        <div className="ed-wrap">
          <div style={{ maxWidth: 680 }} data-reveal="">
            <h1 className="ed-h1">{copy.partners.title}</h1>
            <p className="ed-lead">{copy.partners.subtitle}</p>
            <div className="ed-hero-actions">
              <button
                type="button"
                onClick={() => navigate('/home/contact?topic=partner')}
                className="ed-btn-primary"
              >
                <span>{copy.partners.primaryCta}</span>
                <ArrowRight size={15} />
              </button>
              <Link to="/docs" className="ed-btn-secondary">
                {copy.partners.secondaryCta}
              </Link>
            </div>
          </div>
        </div>
      </section>

      {/* 01 — Three Partnership Tracks (3-Col Hairline Grid) */}
      <section className="ed-section">
        <div className="ed-wrap">
          <div className="ed-section-head" data-reveal="">
            <span className="ed-index">{copy.partners.tracks.index}</span>
            <h2 className="ed-h2">{copy.partners.tracks.title}</h2>
          </div>

          <div className="ed-hairline-grid-3" data-reveal="">
            {copy.partners.tracks.items.map((item) => (
              <div key={item.num} className="ed-cell">
                <span className="ed-index" style={{ marginBottom: 4 }}>
                  {item.num}
                </span>
                <h3 className="ed-h3">{item.title}</h3>
                <p className="ed-body-muted">{item.desc}</p>
                <ul className="ed-check-list" style={{ marginTop: 14 }}>
                  {item.bullets.map((bullet) => (
                    <li key={bullet}>
                      <Check size={14} className="ed-check-icon" aria-hidden="true" />
                      <span>{bullet}</span>
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* 02 — Onboarding 3-Step Horizontal Strip */}
      <section className="ed-section">
        <div className="ed-wrap">
          <div className="ed-section-head" data-reveal="">
            <span className="ed-index">{copy.partners.steps.index}</span>
            <h2 className="ed-h2">{copy.partners.steps.title}</h2>
          </div>

          <div className="ed-steps-grid">
            {copy.partners.steps.items.map((step, idx) => (
              <div
                key={step.num}
                className="ed-step-item"
                data-reveal=""
                style={{ '--reveal-delay': `${idx * 100}ms` } as React.CSSProperties}
              >
                <div className="ed-step-top">
                  <span className="ed-step-num">{step.num}</span>
                  <span className="ed-step-line" aria-hidden="true" />
                </div>
                <h3 className="ed-h3">{step.title}</h3>
                <p className="ed-body-muted">{step.desc}</p>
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
              <h2 className="ed-h2">{copy.partners.cta.title}</h2>
              <p className="ed-lead">{copy.partners.cta.subtitle}</p>
              <div className="ed-hero-actions">
                <button
                  type="button"
                  onClick={() => navigate('/home/contact?topic=partner')}
                  className="ed-btn-primary"
                >
                  <span>{copy.partners.cta.primary}</span>
                  <ArrowRight size={15} />
                </button>
                <Link to="/home/models" className="ed-btn-secondary">
                  {copy.partners.cta.secondary}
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

export default PortalPartners;
