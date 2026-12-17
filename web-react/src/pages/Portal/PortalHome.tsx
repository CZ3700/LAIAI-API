import React, { useEffect, useRef, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { Activity, ArrowRight, Check, Copy, KeyRound, Wallet } from 'lucide-react';
import useAuthStore from '../../store/auth';
import PortalLayout from './PortalLayout';
import { usePortalCraftCopy, type UsageRowItem } from './portalCraftCopy';
import { usePortalData } from './usePortalData';
import { ProviderBrandMark } from './ProviderBrandIcons';
import {
  BezierRoutingDiagram,
  HalftoneDotCanvas,
  HalftonePrismArt,
  useCountUp,
  useEditorialReveal,
} from './PortalHalftoneVisuals';

const SECTION_IDS = [
  'ed-hero',
  'ed-connect',
  'ed-routing',
  'ed-usage',
  'ed-capabilities',
  'ed-quickstart',
  'ed-cta',
] as const;

const FEATURE_ICONS = {
  wallet: Wallet,
  trace: Activity,
  key: KeyRound,
} as const;

const CLIENT_BRAND_HINTS = ['claude', 'openai', 'gemini', 'doubao'] as const;

const TOKEN_RE =
  /("(?:[^"\\]|\\.)*"|\b(?:export|const|new|OpenAI)\b|\b(?:ANTHROPIC_BASE_URL|ANTHROPIC_AUTH_TOKEN|GEMINI_API_BASE_URL|GEMINI_API_KEY|base_url|api_key|model|baseURL|apiKey)\b)/g;

function renderHighlightedLine(line: string, lineIdx: number, isLast: boolean): React.ReactNode {
  const parts: React.ReactNode[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  TOKEN_RE.lastIndex = 0;

  while ((match = TOKEN_RE.exec(line)) !== null) {
    if (match.index > lastIndex) {
      parts.push(
        <span key={`${lineIdx}-t-${lastIndex}`} className="ed-tok-cmd">
          {line.slice(lastIndex, match.index)}
        </span>,
      );
    }
    const token = match[0];
    let cls = 'ed-tok-cmd';
    if (token.startsWith('"')) cls = 'ed-tok-str';
    else if (token === 'export' || token === 'const' || token === 'new' || token === 'OpenAI') {
      cls = 'ed-tok-kw';
    } else {
      cls = 'ed-tok-key';
    }
    parts.push(
      <span key={`${lineIdx}-m-${match.index}`} className={cls}>
        {token}
      </span>,
    );
    lastIndex = match.index + token.length;
  }

  if (lastIndex < line.length) {
    parts.push(
      <span key={`${lineIdx}-e-${lastIndex}`} className="ed-tok-cmd">
        {line.slice(lastIndex)}
      </span>,
    );
  }

  return (
    <span key={lineIdx} style={{ display: 'block' }}>
      {parts.length > 0 ? parts : line}
      {isLast && <span className="ed-terminal-cursor" aria-hidden="true" />}
    </span>
  );
}

interface AuditDisplayRow extends UsageRowItem {
  rowKey: string;
}

const PortalHome: React.FC = () => {
  const navigate = useNavigate();
  const { copy } = usePortalCraftCopy();
  const catalog = usePortalData();
  const { user, token } = useAuthStore();

  useEditorialReveal();

  const [activeTabId, setActiveTabId] = useState<string>(copy.home.connect.tabs[0]?.id || 'claude');
  const [copiedCode, setCopiedCode] = useState(false);
  const [activeSection, setActiveSection] = useState<string>('ed-hero');

  // Section 03 Live Audit Stream State (single pure state prevents StrictMode double-key rows)
  const usageRef = useRef<HTMLElement>(null);
  const [usageInView, setUsageInView] = useState(false);
  const [streamPaused, setStreamPaused] = useState(false);
  const [hoverPaused, setHoverPaused] = useState(false);
  const [auditState, setAuditState] = useState<{
    tick: number;
    addedCost: number;
    rows: AuditDisplayRow[];
  }>(() => ({
    tick: 0,
    addedCost: 0,
    rows: copy.home.usage.rows.map((r, i) => ({ ...r, rowKey: `init-${i}` })),
  }));

  // Section 04 KPI Count-Up Trigger
  const capsRef = useRef<HTMLElement>(null);
  const [capsInView, setCapsInView] = useState(false);

  const isLoggedIn = Boolean(token && user);
  const activeTab =
    copy.home.connect.tabs.find((tab) => tab.id === activeTabId) || copy.home.connect.tabs[0];

  // Track active rail section
  useEffect(() => {
    if (typeof IntersectionObserver === 'undefined') return;
    const elements = SECTION_IDS.map((id) => document.getElementById(id)).filter(
      (el): el is HTMLElement => Boolean(el),
    );
    if (elements.length === 0) return;

    const io = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (entry.isIntersecting) {
            setActiveSection(entry.target.id);
          }
        }
      },
      { rootMargin: '-38% 0px -38% 0px', threshold: 0.05 },
    );

    elements.forEach((el) => io.observe(el));
    return () => io.disconnect();
  }, []);

  // Track Section 03 & 04 viewport presence
  useEffect(() => {
    if (typeof IntersectionObserver === 'undefined') {
      setUsageInView(true);
      setCapsInView(true);
      return;
    }

    const usageEl = usageRef.current;
    const capsEl = capsRef.current;
    const io = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (entry.target === usageEl) setUsageInView(entry.isIntersecting);
          if (entry.target === capsEl && entry.isIntersecting) setCapsInView(true);
        }
      },
      { threshold: 0.15 },
    );

    if (usageEl) io.observe(usageEl);
    if (capsEl) io.observe(capsEl);
    return () => io.disconnect();
  }, []);

  // Live streaming rows tick in Section 03 while visible & unpaused
  useEffect(() => {
    if (!usageInView || streamPaused || hoverPaused) return;
    if (
      typeof window !== 'undefined' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      return;
    }

    const pool = copy.home.usage.streamPool;
    if (!pool.length) return;

    const timer = window.setInterval(() => {
      const now = new Date();
      const timeStr = [
        String(now.getHours()).padStart(2, '0'),
        String(now.getMinutes()).padStart(2, '0'),
        String(now.getSeconds()).padStart(2, '0'),
      ].join(':');

      setAuditState((prev) => {
        const nextTick = prev.tick + 1;
        const incoming = pool[(nextTick - 1) % pool.length];
        const row: AuditDisplayRow = {
          ...incoming,
          time: timeStr,
          rowKey: `stream-${nextTick}`,
        };
        return {
          tick: nextTick,
          addedCost: prev.addedCost + incoming.costNum,
          rows: [row, ...prev.rows.slice(0, 4)],
        };
      });
    }, 3800);

    return () => window.clearInterval(timer);
  }, [usageInView, streamPaused, hoverPaused, copy.home.usage.streamPool]);

  const handleCopyCode = () => {
    if (!activeTab) return;
    void navigator.clipboard?.writeText(activeTab.code);
    setCopiedCode(true);
    window.setTimeout(() => setCopiedCode(false), 1600);
  };

  const scrollToSection = (id: string) => {
    const el = document.getElementById(id);
    if (!el) return;
    const reduced =
      typeof window !== 'undefined' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    el.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
  };

  const latCount = useCountUp(35, capsInView, 680);
  const keepCount = useCountUp(600, capsInView, 780);
  const modelTarget = catalog.totalModels > 0 ? catalog.totalModels : 4;
  const modelCount = useCountUp(modelTarget, capsInView, 760);

  const metricsDisplay = copy.home.capabilities.metrics.map((item, idx) => {
    if (idx === 0) return { value: `<${capsInView ? latCount : 35}ms`, label: item.label };
    if (idx === 1) return { value: `${capsInView ? keepCount : 600}s`, label: item.label };
    if (idx === 2 && catalog.totalModels > 0) {
      return {
        value: `${capsInView ? modelCount : catalog.totalModels}+`,
        label: copy.home.capabilities.modelCountLabel,
      };
    }
    return item;
  });

  const codeLines = (activeTab?.code || '').split('\n');
  const todayReqTotal = 1284 + auditState.tick;
  const todayUsdTotal = (18.42 + auditState.addedCost).toFixed(2);

  return (
    <PortalLayout activeKey="home">
      {/* Desktop Right-Edge 7-Tick Vertical Progress Rail */}
      <nav className="ed-section-rail" aria-label="Page sections">
        {SECTION_IDS.map((id, idx) => {
          const isActive = activeSection === id;
          return (
            <button
              key={id}
              type="button"
              onClick={() => scrollToSection(id)}
              aria-label={copy.home.railLabels[idx] || id}
              title={copy.home.railLabels[idx] || id}
              className={`ed-rail-btn ${isActive ? 'is-active' : ''}`}
            >
              <span className="ed-rail-dash" aria-hidden="true" />
            </button>
          );
        })}
      </nav>

      {/* Hero Section */}
      <section id="ed-hero" className="ed-hero">
        <HalftoneDotCanvas variant="hero" className="ed-hero-backdrop" />

        <div className="ed-wrap">
          <div className="ed-hero-grid">
            <div className="ed-col">
              <div className="ed-status-pill" data-reveal="">
                <span className="ed-status-dot" aria-hidden="true" />
                <span>{copy.home.hero.status}</span>
              </div>

              <h1
                className="ed-h1"
                data-reveal=""
                style={{ '--reveal-delay': '60ms' } as React.CSSProperties}
              >
                <span>{copy.home.hero.titleLine1}</span>
                <span className="ed-h1-accent">{copy.home.hero.titleLine2}</span>
              </h1>

              <p
                className="ed-lead"
                data-reveal=""
                style={{ '--reveal-delay': '120ms' } as React.CSSProperties}
              >
                {copy.home.hero.subtitle}
              </p>

              <div
                className="ed-hero-actions"
                data-reveal=""
                style={{ '--reveal-delay': '180ms' } as React.CSSProperties}
              >
                <button
                  type="button"
                  onClick={() => navigate(isLoggedIn ? '/dashboard' : '/register')}
                  className="ed-btn-primary"
                >
                  <span>
                    {isLoggedIn ? copy.home.hero.dashboardCta : copy.home.hero.primaryCta}
                  </span>
                  <ArrowRight size={15} />
                </button>
                <a href="#ed-connect" className="ed-btn-secondary">
                  {copy.home.hero.secondaryCta}
                </a>
              </div>

              <div
                className="ed-client-row"
                aria-label="Supported clients"
                data-reveal=""
                style={{ '--reveal-delay': '240ms' } as React.CSSProperties}
              >
                {copy.home.hero.clients.map((client, idx) => (
                  <span key={client} className="ed-client-item">
                    <ProviderBrandMark
                      hint={CLIENT_BRAND_HINTS[idx % CLIENT_BRAND_HINTS.length]}
                      size={15}
                    />
                    <span>{client}</span>
                  </span>
                ))}
              </div>
            </div>

            <div
              className="ed-hero-visual"
              data-reveal=""
              style={{ '--reveal-delay': '140ms' } as React.CSSProperties}
            >
              <HalftonePrismArt interactive />
            </div>
          </div>
        </div>
      </section>

      {/* 01 — Connect (4:8 Left Copy / Right Always-Dark Syntax Terminal) */}
      <section id="ed-connect" className="ed-section">
        <div className="ed-wrap">
          <div className="ed-split-4-8">
            <div className="ed-col" data-reveal="">
              <span className="ed-index">{copy.home.connect.index}</span>
              <h2 className="ed-h2">{copy.home.connect.title}</h2>
              <p className="ed-lead">{copy.home.connect.subtitle}</p>
              <ul className="ed-check-list">
                {copy.home.connect.bullets.map((line) => (
                  <li key={line}>
                    <Check size={15} className="ed-check-icon" aria-hidden="true" />
                    <span>{line}</span>
                  </li>
                ))}
              </ul>
            </div>

            <div
              className="ed-col"
              data-reveal=""
              style={{ '--reveal-delay': '110ms' } as React.CSSProperties}
            >
              <div className="ed-terminal">
                <div className="ed-terminal-bar">
                  <div className="ed-terminal-tabs" role="tablist" aria-label="SDK quickstart">
                    {copy.home.connect.tabs.map((tab) => {
                      const isActive = tab.id === activeTab?.id;
                      return (
                        <button
                          key={tab.id}
                          type="button"
                          role="tab"
                          aria-selected={isActive}
                          onClick={() => {
                            setActiveTabId(tab.id);
                            setCopiedCode(false);
                          }}
                          className={`ed-terminal-tab ${isActive ? 'is-active' : ''}`}
                        >
                          {tab.label}
                        </button>
                      );
                    })}
                  </div>

                  <button type="button" onClick={handleCopyCode} className="ed-terminal-copy">
                    {copiedCode ? <Check size={13} /> : <Copy size={13} />}
                    <span>
                      {copiedCode ? copy.home.connect.copiedBtn : copy.home.connect.copyBtn}
                    </span>
                  </button>
                </div>

                <div className="ed-terminal-body">
                  <pre key={activeTab?.id} className="ed-terminal-fade">
                    <code>
                      {codeLines.map((line, idx) =>
                        renderHighlightedLine(line, idx, idx === codeLines.length - 1),
                      )}
                    </code>
                  </pre>
                </div>

                <div className="ed-terminal-foot">
                  <span>{activeTab?.filename}</span>
                  <span>{copy.home.connect.footNote}</span>
                </div>
              </div>
            </div>
          </div>
        </div>
      </section>

      {/* 02 — Routing (5:7 Left Copy / Right Animated Bezier Topology) */}
      <section id="ed-routing" className="ed-section">
        <div className="ed-wrap">
          <div className="ed-split-5-7">
            <div className="ed-col" data-reveal="">
              <span className="ed-index">{copy.home.routing.index}</span>
              <h2 className="ed-h2">{copy.home.routing.title}</h2>
              <p className="ed-lead">{copy.home.routing.subtitle}</p>
              <ul className="ed-check-list">
                {copy.home.routing.bullets.map((line) => (
                  <li key={line}>
                    <Check size={15} className="ed-check-icon" aria-hidden="true" />
                    <span>{line}</span>
                  </li>
                ))}
              </ul>
            </div>

            <div
              className="ed-col"
              data-reveal=""
              style={{ '--reveal-delay': '110ms' } as React.CSSProperties}
            >
              <BezierRoutingDiagram
                entries={copy.home.routing.entries}
                channels={copy.home.routing.channels}
                hubLabel={copy.home.routing.hubLabel}
                activeNotePrefix={copy.home.routing.activeNotePrefix}
              />
            </div>
          </div>
        </div>
      </section>

      {/* 03 — Usage (Reversed 7:5 Left Live Streaming Table / Right Copy) */}
      <section id="ed-usage" ref={usageRef} className="ed-section">
        <div className="ed-wrap">
          <div className="ed-split-7-5">
            <div
              className="ed-col"
              data-reveal=""
              onMouseEnter={() => setHoverPaused(true)}
              onMouseLeave={() => setHoverPaused(false)}
            >
              <div className="ed-audit-card">
                <div className="ed-audit-head">
                  <span className="ed-audit-live">
                    <span className="ed-status-dot" aria-hidden="true" />
                    <span>{copy.home.usage.liveLabel}</span>
                  </span>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
                    <button
                      type="button"
                      onClick={() => setStreamPaused((p) => !p)}
                      className="ed-audit-toggle"
                    >
                      {streamPaused ? copy.home.usage.resumeLabel : copy.home.usage.pauseLabel}
                    </button>
                    <span className="ed-audit-sample">{copy.home.usage.sampleLabel}</span>
                  </div>
                </div>

                <div className="ed-table-scroll">
                  <table className="ed-table">
                    <thead>
                      <tr>
                        <th>{copy.home.usage.columns.time}</th>
                        <th>{copy.home.usage.columns.model}</th>
                        <th>{copy.home.usage.columns.key}</th>
                        <th>{copy.home.usage.columns.tokens}</th>
                        <th>{copy.home.usage.columns.cost}</th>
                        <th>{copy.home.usage.columns.duration}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {auditState.rows.map((row, idx) => (
                        <tr
                          key={row.rowKey}
                          className={auditState.tick > 0 && idx === 0 ? 'ed-row-enter' : undefined}
                        >
                          <td>{row.time}</td>
                          <td>{row.model}</td>
                          <td>{row.keyName}</td>
                          <td>{row.tokens}</td>
                          <td className="is-cost">{row.cost}</td>
                          <td>{row.duration}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>

                <div className="ed-audit-foot">
                  <span className="ed-mono-num">
                    {copy.home.usage.summaryRequestsLabel} {todayReqTotal.toLocaleString()} ·{' '}
                    {copy.home.usage.summaryTotalLabel} ${todayUsdTotal}
                  </span>
                  <span className="ed-mono-num">{copy.home.usage.summaryAvgLabel}</span>
                </div>
              </div>
            </div>

            <div
              className="ed-col"
              data-reveal=""
              style={{ '--reveal-delay': '110ms' } as React.CSSProperties}
            >
              <span className="ed-index">{copy.home.usage.index}</span>
              <h2 className="ed-h2">{copy.home.usage.title}</h2>
              <p className="ed-lead">{copy.home.usage.subtitle}</p>
              <ul className="ed-check-list">
                {copy.home.usage.bullets.map((line) => (
                  <li key={line}>
                    <Check size={15} className="ed-check-icon" aria-hidden="true" />
                    <span>{line}</span>
                  </li>
                ))}
              </ul>
            </div>
          </div>
        </div>
      </section>

      {/* 04 — Capabilities (Unified 3x2 Hairline Grid with Count-Up KPIs) */}
      <section id="ed-capabilities" ref={capsRef} className="ed-section">
        <div className="ed-wrap">
          <div className="ed-section-head" data-reveal="">
            <span className="ed-index">{copy.home.capabilities.index}</span>
            <h2 className="ed-h2">{copy.home.capabilities.title}</h2>
          </div>

          <div
            className="ed-hairline-grid-3"
            data-reveal=""
            style={{ '--reveal-delay': '90ms' } as React.CSSProperties}
          >
            {metricsDisplay.map((metric) => (
              <div key={metric.label} className="ed-cell">
                <div className="ed-kpi-num">{metric.value}</div>
                <p className="ed-body-muted">{metric.label}</p>
              </div>
            ))}

            {copy.home.capabilities.features.map((feat) => {
              const IconComp = FEATURE_ICONS[feat.icon];
              return (
                <div key={feat.title} className="ed-cell">
                  <IconComp size={18} className="ed-cell-icon" aria-hidden="true" />
                  <h3 className="ed-h3">{feat.title}</h3>
                  <p className="ed-body-muted">{feat.desc}</p>
                </div>
              );
            })}
          </div>
        </div>
      </section>

      {/* 05 — Quickstart 3-Step Horizontal Strip */}
      <section id="ed-quickstart" className="ed-section">
        <div className="ed-wrap">
          <div className="ed-section-head" data-reveal="">
            <span className="ed-index">{copy.home.quickstart.index}</span>
            <h2 className="ed-h2">{copy.home.quickstart.title}</h2>
          </div>

          <div className="ed-steps-grid">
            {copy.home.quickstart.steps.map((step, idx) => (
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

      {/* Bottom CTA Card */}
      <section id="ed-cta" className="ed-section">
        <div className="ed-wrap">
          <div className="ed-cta-card" data-reveal="">
            <HalftoneDotCanvas variant="cta" className="ed-cta-backdrop" />

            <div className="ed-cta-copy">
              <h2 className="ed-h2">{copy.home.cta.title}</h2>
              <p className="ed-lead">{copy.home.cta.subtitle}</p>

              <div className="ed-hero-actions">
                <button
                  type="button"
                  onClick={() => navigate(isLoggedIn ? '/dashboard' : '/register')}
                  className="ed-btn-primary"
                >
                  <span>{isLoggedIn ? copy.home.cta.dashboardCta : copy.home.cta.primary}</span>
                  <ArrowRight size={15} />
                </button>
                <Link to="/home/models" className="ed-btn-secondary">
                  {copy.home.cta.secondary}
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

export default PortalHome;
