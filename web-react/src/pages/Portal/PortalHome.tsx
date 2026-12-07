import React, { useEffect, useMemo, useRef, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { Button } from 'antd';
import {
  ArrowRightOutlined,
  CopyOutlined,
  PlayCircleOutlined,
  ReadOutlined,
  RocketOutlined,
} from '@ant-design/icons';
import { Cpu, Globe2, Layers, Network, ShieldCheck } from 'lucide-react';
import useAuthStore from '../../store/auth';
import useSettingsStore from '../../store/settings';
import { copyWithFeedback } from '../../utils/clipboard';
import { localizeClassificationName } from '../../utils/language';
import PortalLayout from './PortalLayout';
import { usePortalI18n } from './portalI18n';
import { usePortalData } from './usePortalData';
import { ECOSYSTEM_TILES, ProviderBrandMark } from './ProviderBrandIcons';
import {
  BudgetDonutVisual,
  DottedWorldMapSvg,
  FailoverShieldVisual,
  HorizonCurveSvg,
  InteractiveProtocolKeymap,
  MultiPathSignalVisual,
  OrbitalHeroHalo,
  PortalStarCanvas,
  WireframeGlobeSvg,
} from './PortalSciFiVisuals';

type ProtocolTab = 'openai' | 'claude' | 'gemini' | 'seedance';
type SdkLang = 'curl' | 'python' | 'js';

function pickSampleModel(
  models: { model_id: string; name?: string }[],
  keywords: string[],
  fallback: string,
): string {
  for (const m of models) {
    const id = (m.model_id || '').toLowerCase();
    const nm = (m.name || '').toLowerCase();
    if (keywords.some((kw) => id.includes(kw) || nm.includes(kw))) {
      return m.model_id;
    }
  }
  return fallback;
}

const PortalHome: React.FC = () => {
  const navigate = useNavigate();
  const { pt, isEn } = usePortalI18n();
  const { settings } = useSettingsStore();
  const { token, user } = useAuthStore();
  const catalog = usePortalData();

  const [protocolTab, setProtocolTab] = useState<ProtocolTab>('openai');
  const [sdkLang, setSdkLang] = useState<SdkLang>('curl');
  const [simulating, setSimulating] = useState(false);
  const [simOutput, setSimOutput] = useState<string>('');
  const simTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (simTimerRef.current) window.clearInterval(simTimerRef.current);
    };
  }, []);

  const site = settings?.site;
  const siteName = site?.name || 'LAIAI';
  const adminPath = site?.admin_path || localStorage.getItem('laiai_admin_path') || 'admin';
  const isAdmin =
    user?.role === 'admin' || user?.plat_role === 'admin' || user?.plat_role === 'superadmin';
  const consolePath = isAdmin ? `/${adminPath}/dashboard` : '/dashboard';

  const originUrl = typeof window !== 'undefined' ? window.location.origin : 'https://api.laiai.ai';
  const apiBaseUrl = `${originUrl}/v1`;
  const heroSubtitle = site?.intro?.trim() || site?.description?.trim() || pt('hero_subtitle');

  const sampleModels = useMemo(
    () => ({
      openai: pickSampleModel(catalog.featuredModels, ['deepseek', 'gpt', 'doubao'], 'gpt-4o'),
      claude: pickSampleModel(catalog.featuredModels, ['claude'], 'claude-sonnet-4-5'),
      gemini: pickSampleModel(catalog.featuredModels, ['gemini'], 'gemini-2.5-pro'),
      seedance: pickSampleModel(catalog.featuredModels, ['seedance', 'video'], 'seedance-1.0-pro'),
    }),
    [catalog.featuredModels],
  );

  const codeSnippet = useMemo(() => {
    const modelId = sampleModels[protocolTab];
    if (protocolTab === 'openai') {
      if (sdkLang === 'python') {
        return `from openai import OpenAI

client = OpenAI(
    api_key="sk-laiai-...",
    base_url="${apiBaseUrl}",
)
resp = client.chat.completions.create(
    model="${modelId}",
    messages=[{"role": "user", "content": "Hello from ${siteName}"}],
)`;
      }
      if (sdkLang === 'js') {
        return `import OpenAI from "openai";

const client = new OpenAI({
  apiKey: "sk-laiai-...",
  baseURL: "${apiBaseUrl}",
});
const res = await client.chat.completions.create({
  model: "${modelId}",
  messages: [{ role: "user", content: "Hello from ${siteName}" }],
});`;
      }
      return `curl ${apiBaseUrl}/chat/completions \\
  -H "Authorization: Bearer sk-laiai-..." \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${modelId}",
    "stream": true,
    "messages": [{"role": "user", "content": "Hello from ${siteName}"}]
  }'`;
    }

    if (protocolTab === 'claude') {
      if (sdkLang === 'python') {
        return `import anthropic

client = anthropic.Anthropic(
    api_key="sk-laiai-...",
    base_url="${originUrl}",
)
msg = client.messages.create(
    model="${modelId}",
    max_tokens=1024,
    messages=[{"role": "user", "content": "Analyze system topology."}],
)`;
      }
      if (sdkLang === 'js') {
        return `import Anthropic from "@anthropic-ai/sdk";

const client = new Anthropic({
  apiKey: "sk-laiai-...",
  baseURL: "${originUrl}",
});
const msg = await client.messages.create({
  model: "${modelId}",
  max_tokens: 1024,
  messages: [{ role: "user", content: "Analyze system topology." }],
});`;
      }
      return `curl ${originUrl}/v1/messages \\
  -H "x-api-key: sk-laiai-..." \\
  -H "anthropic-version: 2023-06-01" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${modelId}",
    "max_tokens": 1024,
    "messages": [{"role": "user", "content": "Hello Claude"}]
  }'`;
    }

    if (protocolTab === 'gemini') {
      if (sdkLang === 'python') {
        return `from google import genai

client = genai.Client(
    api_key="sk-laiai-...",
    http_options={"base_url": "${originUrl}"},
)
res = client.models.generate_content(
    model="${modelId}",
    contents="Summarize multi-region routing.",
)`;
      }
      if (sdkLang === 'js') {
        return `const res = await fetch(
  "${originUrl}/v1beta/models/${modelId}:generateContent?key=sk-laiai-...",
  {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      contents: [{ parts: [{ text: "Summarize multi-region routing." }] }],
    }),
  }
);`;
      }
      return `curl "${originUrl}/v1beta/models/${modelId}:generateContent" \\
  -H "x-goog-api-key: sk-laiai-..." \\
  -H "Content-Type: application/json" \\
  -d '{
    "contents": [{"parts": [{"text": "Summarize multi-region routing."}]}]
  }'`;
    }

    if (sdkLang === 'python') {
      return `import requests

resp = requests.post(
    "${originUrl}/api/v3/contents/generations/tasks",
    headers={"Authorization": "Bearer sk-laiai-..."},
    json={
        "model": "${modelId}",
        "content": [{"type": "text", "text": "Cinematic drone orbit --ratio 16:9"}],
    },
)`;
    }
    if (sdkLang === 'js') {
      return `const task = await fetch("${originUrl}/api/v3/contents/generations/tasks", {
  method: "POST",
  headers: {
    "Authorization": "Bearer sk-laiai-...",
    "Content-Type": "application/json",
  },
  body: JSON.stringify({
    model: "${modelId}",
    content: [{ type: "text", text: "Cinematic drone orbit --ratio 16:9" }],
  }),
}).then(r => r.json());`;
    }
    return `curl ${originUrl}/api/v3/contents/generations/tasks \\
  -H "Authorization: Bearer sk-laiai-..." \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${modelId}",
    "content": [{"type": "text", "text": "Cinematic drone orbit --ratio 16:9"}]
  }'`;
  }, [apiBaseUrl, originUrl, protocolTab, sampleModels, sdkLang, siteName]);

  const handleSimulate = () => {
    if (simTimerRef.current) window.clearInterval(simTimerRef.current);
    setSimulating(true);
    setSimOutput('');

    const modelId = sampleModels[protocolTab];
    const targetPayload =
      protocolTab === 'seedance'
        ? JSON.stringify(
            {
              id: 'task_ark_01jv8x9k',
              model: modelId,
              status: 'succeeded',
              resolution: '1080p',
              duration: 5,
            },
            null,
            2,
          )
        : JSON.stringify(
            {
              id: 'chatcmpl-laiai-9a4e',
              model: modelId,
              latency_ms: 42,
              choices: [
                {
                  index: 0,
                  message: {
                    role: 'assistant',
                    content: `${siteName} Gateway routed ${modelId} seamlessly across multi-region upstream pools.`,
                  },
                },
              ],
              usage: { prompt_tokens: 18, completion_tokens: 24, cached_tokens: 0 },
            },
            null,
            2,
          );

    let cursor = 0;
    simTimerRef.current = window.setInterval(() => {
      cursor += 14;
      if (cursor >= targetPayload.length) {
        setSimOutput(targetPayload);
        setSimulating(false);
        if (simTimerRef.current) window.clearInterval(simTimerRef.current);
      } else {
        setSimOutput(targetPayload.slice(0, cursor));
      }
    }, 15);
  };

  const formatCount = (val: number, fallback: string) => (val > 0 ? `${val}+` : fallback);

  return (
    <PortalLayout activeKey="home">
      {/* ── LAYER 1: OBSIDIAN MINIMALIST HERO + INTERACTIVE PROTOCOL TERMINAL + CONSTRAINED MARQUEE ── */}
      <section
        className="portal-cosmos-stage portal-hero-vibrant"
        style={{
          minHeight: 'calc(100vh - 16px)',
          padding: '124px 0 36px',
          display: 'flex',
          flexDirection: 'column',
          justifyContent: 'space-between',
          borderBottom: '1px solid rgba(255, 255, 255, 0.08)',
        }}
      >
        <PortalStarCanvas forceCosmos count={72} />
        <OrbitalHeroHalo />

        <div
          className="portal-container"
          style={{
            position: 'relative',
            zIndex: 2,
            flex: 1,
            display: 'flex',
            flexDirection: 'column',
            justifyContent: 'center',
          }}
        >
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 480px), 1fr))',
              gap: '48px clamp(40px, 5vw, 96px)',
              alignItems: 'center',
              padding: '16px 0 28px',
            }}
          >
            {/* Left Minimalist Hero Column (RelayRouter clarity: concise, spacious, zero group clutter) */}
            <div style={{ maxWidth: 780 }}>
              <h1
                style={{
                  fontSize: 'clamp(2.05rem, 2.75vw, 3.25rem)',
                  fontWeight: 850,
                  lineHeight: 1.12,
                  letterSpacing: '-0.03em',
                  margin: '0 0 18px',
                }}
              >
                <span className="portal-gradient-text" style={{ display: 'block' }}>
                  {pt('hero_title_accent')}
                </span>
                <span style={{ color: '#f8fafc', display: 'block', marginTop: 4 }}>
                  {pt('hero_title_rest')}
                </span>
              </h1>

              <p
                style={{
                  fontSize: 16.5,
                  lineHeight: 1.7,
                  color: '#cbd5e1',
                  margin: '0 0 24px',
                  maxWidth: 560,
                }}
              >
                {heroSubtitle}
              </p>

              {/* Borderless Inline Telemetry Points */}
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  gap: '10px 22px',
                  marginBottom: 28,
                }}
              >
                {[pt('hero_pill_1'), pt('hero_pill_2'), pt('hero_pill_3')].map((label) => (
                  <div
                    key={label}
                    style={{
                      display: 'inline-flex',
                      alignItems: 'center',
                      gap: 8,
                      fontSize: 13.5,
                      fontWeight: 500,
                      color: '#cbd5e1',
                    }}
                  >
                    <span className="portal-hero-pill-dot" />
                    <span>{label}</span>
                  </div>
                ))}
              </div>

              {/* Slim API Base URL Bar + Primary Actions */}
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 10,
                  padding: '5px 5px 5px 16px',
                  borderRadius: 999,
                  background: 'rgba(13, 18, 32, 0.78)',
                  border: '1px solid rgba(124, 246, 248, 0.24)',
                  maxWidth: 440,
                  marginBottom: 22,
                  backdropFilter: 'blur(10px)',
                }}
              >
                <div style={{ display: 'flex', alignItems: 'center', gap: 10, minWidth: 0 }}>
                  <span style={{ fontSize: 11.5, fontWeight: 600, color: '#94a3b8', whiteSpace: 'nowrap' }}>
                    {pt('api_base_label')}
                  </span>
                  <code
                    style={{
                      fontSize: 12.5,
                      fontFamily: 'var(--mono)',
                      color: '#7cf6f8',
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                    }}
                  >
                    {apiBaseUrl}
                  </code>
                </div>
                <Button
                  type="primary"
                  size="small"
                  icon={<CopyOutlined />}
                  onClick={() => void copyWithFeedback(apiBaseUrl, pt('btn_copied'))}
                  style={{
                    borderRadius: 999,
                    height: 32,
                    paddingInline: 14,
                    fontWeight: 600,
                    background: '#2559f6',
                    borderColor: '#2559f6',
                    flexShrink: 0,
                  }}
                >
                  {pt('btn_copy_url')}
                </Button>
              </div>

              <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 12 }}>
                <Button
                  type="primary"
                  size="large"
                  icon={<ArrowRightOutlined />}
                  iconPlacement="end"
                  onClick={() => navigate(token ? consolePath : '/register')}
                  style={{
                    borderRadius: 999,
                    height: 46,
                    paddingInline: 26,
                    fontWeight: 700,
                    fontSize: 15,
                    background: 'linear-gradient(135deg, #2559f6, #1d4ed8)',
                    borderColor: 'rgba(124, 246, 248, 0.45)',
                    boxShadow: '0 8px 26px rgba(37, 89, 246, 0.44)',
                  }}
                >
                  {token ? pt('btn_go_console') : pt('btn_get_started')}
                </Button>

                <Button
                  size="large"
                  onClick={() => navigate('/home/models')}
                  style={{
                    borderRadius: 999,
                    height: 46,
                    paddingInline: 22,
                    fontWeight: 600,
                    color: '#f8fafc',
                    background: 'rgba(255, 255, 255, 0.06)',
                    borderColor: 'rgba(255, 255, 255, 0.18)',
                  }}
                >
                  {pt('btn_explore_models')}
                </Button>
              </div>
            </div>

            {/* Right Hero Column: Interactive Multi-Protocol Terminal */}
            <div style={{ minWidth: 0 }}>
              <div className="portal-code-window">
                <div
                  style={{
                    background: 'var(--p-term-bar)',
                    padding: '12px 16px',
                    borderBottom: '1px solid rgba(255, 255, 255, 0.08)',
                    display: 'flex',
                    flexWrap: 'wrap',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 10,
                  }}
                >
                  <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 4 }}>
                    {(
                      [
                        { id: 'openai', label: 'OpenAI' },
                        { id: 'claude', label: 'Claude' },
                        { id: 'gemini', label: 'Gemini' },
                        { id: 'seedance', label: 'Seedance' },
                      ] as { id: ProtocolTab; label: string }[]
                    ).map((tab) => {
                      const active = protocolTab === tab.id;
                      return (
                        <button
                          key={tab.id}
                          type="button"
                          onClick={() => {
                            setProtocolTab(tab.id);
                            setSimOutput('');
                          }}
                          style={{
                            padding: '5px 12px',
                            borderRadius: 999,
                            border: 'none',
                            cursor: 'pointer',
                            fontSize: 12.5,
                            fontWeight: active ? 700 : 500,
                            color: active ? '#ffffff' : '#94a3b8',
                            background: active ? '#2559f6' : 'transparent',
                            transition: 'all 0.16s ease',
                          }}
                        >
                          {tab.label}
                        </button>
                      );
                    })}
                  </div>

                  <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                    <div
                      style={{
                        display: 'inline-flex',
                        background: 'rgba(255,255,255,0.05)',
                        borderRadius: 999,
                        padding: 2,
                      }}
                    >
                      {(['curl', 'python', 'js'] as SdkLang[]).map((langItem) => {
                        const active = sdkLang === langItem;
                        return (
                          <button
                            key={langItem}
                            type="button"
                            onClick={() => setSdkLang(langItem)}
                            style={{
                              padding: '3px 9px',
                              borderRadius: 999,
                              border: 'none',
                              cursor: 'pointer',
                              fontSize: 11,
                              fontWeight: 600,
                              color: active ? '#7cf6f8' : '#94a3b8',
                              background: active ? 'rgba(37, 89, 246, 0.25)' : 'transparent',
                            }}
                          >
                            {langItem === 'curl' ? 'cURL' : langItem === 'python' ? 'Python' : 'JS'}
                          </button>
                        );
                      })}
                    </div>

                    <span
                      style={{
                        display: 'inline-flex',
                        alignItems: 'center',
                        gap: 6,
                        fontSize: 11,
                        fontWeight: 600,
                        color: '#34d399',
                        background: 'rgba(16, 185, 129, 0.12)',
                        border: '1px solid rgba(16, 185, 129, 0.28)',
                        padding: '3px 10px',
                        borderRadius: 999,
                      }}
                    >
                      <span
                        style={{
                          width: 6,
                          height: 6,
                          borderRadius: '50%',
                          background: '#34d399',
                          boxShadow: '0 0 8px #34d399',
                        }}
                      />
                      Live Streaming
                    </span>
                  </div>
                </div>

                <div style={{ padding: '18px 20px' }}>
                  <pre
                    style={{
                      margin: 0,
                      fontSize: 12.5,
                      lineHeight: 1.66,
                      fontFamily: 'var(--mono)',
                      color: '#e2e8f0',
                      overflowX: 'auto',
                      whiteSpace: 'pre-wrap',
                      wordBreak: 'break-word',
                    }}
                  >
                    <code>{codeSnippet}</code>
                  </pre>

                  <div
                    style={{
                      marginTop: 16,
                      paddingTop: 14,
                      borderTop: '1px solid rgba(255, 255, 255, 0.08)',
                      display: 'flex',
                      flexWrap: 'wrap',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      gap: 10,
                    }}
                  >
                    <span style={{ fontSize: 11.5, color: '#64748b', fontFamily: 'var(--mono)' }}>
                      model: {sampleModels[protocolTab]}
                    </span>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                      <Button
                        size="small"
                        icon={<CopyOutlined />}
                        onClick={() => void copyWithFeedback(codeSnippet, pt('btn_copied'))}
                        style={{
                          borderRadius: 999,
                          background: 'rgba(255, 255, 255, 0.07)',
                          borderColor: 'rgba(255, 255, 255, 0.14)',
                          color: '#e2e8f0',
                          fontSize: 12,
                        }}
                      >
                        {pt('terminal_copy')}
                      </Button>
                      <Button
                        type="primary"
                        size="small"
                        icon={<PlayCircleOutlined />}
                        loading={simulating}
                        onClick={handleSimulate}
                        style={{
                          borderRadius: 999,
                          background: '#2559f6',
                          borderColor: '#2559f6',
                          fontSize: 12,
                          fontWeight: 600,
                        }}
                      >
                        {simulating ? pt('terminal_running') : pt('terminal_run')}
                      </Button>
                    </div>
                  </div>

                  {simOutput && (
                    <pre
                      style={{
                        margin: '14px 0 0',
                        padding: '12px 14px',
                        borderRadius: 12,
                        background: '#06080f',
                        border: '1px solid rgba(52, 211, 153, 0.3)',
                        fontSize: 12,
                        lineHeight: 1.55,
                        fontFamily: 'var(--mono)',
                        color: '#6ee7b7',
                        overflowX: 'auto',
                        whiteSpace: 'pre-wrap',
                      }}
                    >
                      {simOutput}
                    </pre>
                  )}
                </div>
              </div>
            </div>
          </div>

          {/* Centered Constrained Double-Faded Model Ecosystem Marquee */}
          <div style={{ marginTop: 18, textAlign: 'center' }}>
            <div className="portal-marquee-stage">
              <div className="portal-marquee-track">
                {[...ECOSYSTEM_TILES, ...ECOSYSTEM_TILES].map((item, idx) => (
                  <button
                    key={`${item.key}-${idx}`}
                    type="button"
                    onClick={() => navigate(`/home/models?q=${encodeURIComponent(item.key)}`)}
                    style={{
                      display: 'inline-flex',
                      alignItems: 'center',
                      gap: 10,
                      background: 'transparent',
                      border: 'none',
                      padding: '4px 6px',
                      cursor: 'pointer',
                      color: 'rgba(226, 232, 240, 0.58)',
                      fontSize: 14.5,
                      fontWeight: 600,
                      letterSpacing: '0.01em',
                      transition: 'color 0.18s ease',
                      flexShrink: 0,
                    }}
                    onMouseEnter={(e) => {
                      e.currentTarget.style.color = '#ffffff';
                    }}
                    onMouseLeave={(e) => {
                      e.currentTarget.style.color = 'rgba(226, 232, 240, 0.58)';
                    }}
                  >
                    <ProviderBrandMark hint={item.key} size={17} />
                    <span>{isEn ? item.nameEn : item.name}</span>
                  </button>
                ))}
              </div>
            </div>
          </div>
        </div>
      </section>

      {/* ── LAYER 2: FULL-BLEED PURE WHITE UNBOXED 4-COLUMN SPREAD + EDGE SCALE ── */}
      <section className="portal-open-stage">
        <div className="portal-container">
          <div style={{ textAlign: 'center', maxWidth: 720, margin: '0 auto 68px' }}>
            <h2
              style={{
                fontSize: 'clamp(1.9rem, 3.1vw, 2.85rem)',
                fontWeight: 850,
                letterSpacing: '-0.03em',
                lineHeight: 1.16,
                margin: '0 0 12px',
                color: '#0a0d16',
              }}
            >
              {pt('bento_heading')}
            </h2>
            <p style={{ fontSize: 15, color: '#64748b', margin: '0 auto', lineHeight: 1.65 }}>
              {pt('bento_sub')}
            </p>
          </div>

          {/* Flat Borderless 4-Column Widescreen Showcase */}
          <div className="portal-open-grid-4">
            <div style={{ textAlign: 'center' }}>
              <div className="portal-open-visual-slot">
                <BudgetDonutVisual />
              </div>
              <h3 style={{ fontSize: 18, fontWeight: 800, margin: '0 0 8px', color: '#0a0d16' }}>
                {pt('bento_card1_t')}
              </h3>
              <p style={{ fontSize: 14, lineHeight: 1.65, color: '#475569', margin: 0 }}>
                {pt('bento_card1_d')}
              </p>
            </div>

            <div style={{ textAlign: 'center' }}>
              <div className="portal-open-visual-slot">
                <MultiPathSignalVisual />
              </div>
              <h3 style={{ fontSize: 18, fontWeight: 800, margin: '0 0 8px', color: '#0a0d16' }}>
                {pt('bento_card2_t')}
              </h3>
              <p style={{ fontSize: 14, lineHeight: 1.65, color: '#475569', margin: 0 }}>
                {pt('bento_card2_d')}
              </p>
            </div>

            <div style={{ textAlign: 'center' }}>
              <div className="portal-open-visual-slot">
                <InteractiveProtocolKeymap isEn={isEn} />
              </div>
              <h3 style={{ fontSize: 18, fontWeight: 800, margin: '0 0 8px', color: '#0a0d16' }}>
                {pt('bento_card3_t')}
              </h3>
              <p style={{ fontSize: 14, lineHeight: 1.65, color: '#475569', margin: 0 }}>
                {pt('bento_card3_d')}
              </p>
            </div>

            <div style={{ textAlign: 'center' }}>
              <div className="portal-open-visual-slot">
                <FailoverShieldVisual />
              </div>
              <h3 style={{ fontSize: 18, fontWeight: 800, margin: '0 0 8px', color: '#0a0d16' }}>
                {pt('bento_card4_t')}
              </h3>
              <p style={{ fontSize: 14, lineHeight: 1.65, color: '#475569', margin: 0 }}>
                {pt('bento_card4_d')}
              </p>
            </div>
          </div>

          {/* Open Scale Metrics + Dotted World Map seamlessly spanning full width */}
          <div
            style={{
              marginTop: 96,
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 380px), 1fr))',
              gap: '40px clamp(40px, 5vw, 88px)',
              alignItems: 'center',
            }}
          >
            <div>
              <h3
                style={{
                  fontSize: 'clamp(1.45rem, 2.2vw, 1.95rem)',
                  fontWeight: 850,
                  letterSpacing: '-0.025em',
                  color: '#0a0d16',
                  margin: '0 0 8px',
                }}
              >
                {pt('stats_heading')}
              </h3>
              <p style={{ fontSize: 14.5, color: '#475569', margin: '0 0 32px' }}>
                {pt('stats_sub')}
              </p>
              <div
                style={{
                  display: 'grid',
                  gridTemplateColumns: 'repeat(2, minmax(0, 1fr))',
                  gap: '28px 32px',
                }}
              >
                {[
                  {
                    value: formatCount(catalog.totalModels, '200+'),
                    label: pt('stats_models_label'),
                    accent: '#2559f6',
                  },
                  {
                    value: formatCount(catalog.providers.length, '25+'),
                    label: pt('stats_providers_label'),
                    accent: '#06b6d4',
                  },
                  {
                    value: pt('stats_protocols_val'),
                    label: pt('stats_protocols_label'),
                    accent: '#4f46e5',
                  },
                  {
                    value: pt('stats_sla_val'),
                    label: pt('stats_sla_sub'),
                    accent: '#0ea5e9',
                  },
                ].map((stat) => (
                  <div key={stat.label} style={{ borderLeft: `2px solid ${stat.accent}`, paddingLeft: 14 }}>
                    <div
                      style={{
                        fontSize: 'clamp(1.75rem, 2.6vw, 2.35rem)',
                        fontWeight: 850,
                        letterSpacing: '-0.03em',
                        lineHeight: 1.1,
                        color: '#0a0d16',
                      }}
                    >
                      {stat.value}
                    </div>
                    <div style={{ fontSize: 13, color: '#475569', marginTop: 6, fontWeight: 500 }}>
                      {stat.label}
                    </div>
                  </div>
                ))}
              </div>
            </div>

            <div>
              <DottedWorldMapSvg variant="light" />
            </div>
          </div>
        </div>
      </section>

      {/* ── LAYER 3: OPEN UNBOXED HORIZON ARCHITECTURE + GLOBE ── */}
      <section className="portal-cosmos-band" style={{ padding: '108px 0 92px' }}>
        <HorizonCurveSvg />
        <PortalStarCanvas forceCosmos count={42} />

        <div className="portal-container" style={{ position: 'relative', zIndex: 2 }}>
          <div style={{ textAlign: 'center', maxWidth: 740, margin: '0 auto 56px' }}>
            <div className="portal-eyebrow" style={{ marginBottom: 14 }}>
              {pt('feat_eyebrow')}
            </div>
            <h2
              style={{
                fontSize: 'clamp(1.9rem, 3.1vw, 2.75rem)',
                fontWeight: 850,
                letterSpacing: '-0.03em',
                lineHeight: 1.16,
                margin: '0 0 12px',
                color: '#f8fafc',
              }}
            >
              {pt('feat_title')}
            </h2>
            <p style={{ fontSize: 15, color: '#94a3b8', lineHeight: 1.65, margin: 0 }}>
              {pt('feat_subtitle')}
            </p>
          </div>

          <div className="portal-horizon-open">
            {[
              { code: '01', icon: <Network size={20} color="#7cf6f8" />, title: pt('feat1_title'), desc: pt('feat1_desc') },
              { code: '02', icon: <Layers size={20} color="#60a5fa" />, title: pt('feat2_title'), desc: pt('feat2_desc') },
              { code: '03', icon: <Cpu size={20} color="#7cf6f8" />, title: pt('feat3_title'), desc: pt('feat3_desc') },
            ].map((cell) => (
              <div key={cell.code} className="portal-horizon-item">
                <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginBottom: 12 }}>
                  <span>{cell.icon}</span>
                  <h3 style={{ fontSize: 17.5, fontWeight: 750, margin: 0, color: '#ffffff' }}>
                    {cell.title}
                  </h3>
                </div>
                <p style={{ fontSize: 14, lineHeight: 1.65, color: '#94a3b8', margin: 0 }}>
                  {cell.desc}
                </p>
              </div>
            ))}

            {/* Bottom Row Left */}
            <div className="portal-horizon-item">
              <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginBottom: 12 }}>
                <ShieldCheck size={20} color="#60a5fa" />
                <h3 style={{ fontSize: 17.5, fontWeight: 750, margin: 0, color: '#ffffff' }}>
                  {pt('feat4_title')}
                </h3>
              </div>
              <p style={{ fontSize: 14, lineHeight: 1.65, color: '#94a3b8', margin: 0 }}>
                {pt('feat4_desc')}
              </p>
            </div>

            {/* Bottom Row Center: Open Floating Wireframe Globe */}
            <div
              className="portal-horizon-item"
              style={{
                display: 'flex',
                flexDirection: 'column',
                alignItems: 'center',
                justifyContent: 'center',
                textAlign: 'center',
              }}
            >
              <WireframeGlobeSvg />
              <div
                style={{
                  marginTop: 10,
                  fontSize: 11.5,
                  fontFamily: 'var(--mono)',
                  letterSpacing: '0.08em',
                  color: '#7cf6f8',
                }}
              >
                {pt('globe_label')}
              </div>
            </div>

            {/* Bottom Row Right */}
            <div className="portal-horizon-item">
              <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginBottom: 12 }}>
                <Globe2 size={20} color="#7cf6f8" />
                <h3 style={{ fontSize: 17.5, fontWeight: 750, margin: 0, color: '#ffffff' }}>
                  {pt('feat5_title')}
                </h3>
              </div>
              <p style={{ fontSize: 14, lineHeight: 1.65, color: '#94a3b8', margin: 0 }}>
                {pt('feat5_desc')}
              </p>
            </div>
          </div>
        </div>
      </section>

      {/* ── LAYER 4: COOL SLATE CONTRAST + FLUSH LIVE MODELS & 3-STEP WORKFLOW ── */}
      <section className="portal-blk-slate">
        <div className="portal-container">
          <div
            style={{
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'flex-end',
              justifyContent: 'space-between',
              gap: 16,
              marginBottom: 32,
            }}
          >
            <div>
              <div className="portal-eyebrow portal-eyebrow-light" style={{ marginBottom: 10 }}>
                {pt('featured_eyebrow')}
              </div>
              <h2
                style={{
                  fontSize: 'clamp(1.7rem, 2.7vw, 2.35rem)',
                  fontWeight: 850,
                  letterSpacing: '-0.03em',
                  margin: '0 0 6px',
                  color: '#0a0d16',
                }}
              >
                {pt('featured_title')}
              </h2>
              <p style={{ fontSize: 14.5, color: '#475569', margin: 0 }}>
                {pt('featured_subtitle')}
              </p>
            </div>

            <Link
              to="/home/models"
              style={{
                fontSize: 14,
                fontWeight: 700,
                color: '#2559f6',
                textDecoration: 'none',
                padding: '8px 18px',
                borderRadius: 999,
                border: '1px solid #cbd5e1',
                background: '#ffffff',
              }}
            >
              {catalog.totalModels > 0
                ? pt('featured_view_all', { count: catalog.totalModels })
                : pt('featured_view_all_empty')}
            </Link>
          </div>

          {catalog.featuredModels.length > 0 ? (
            <div
              className="portal-open-grid-3"
              style={{
                marginBottom: 76,
              }}
            >
              {catalog.featuredModels.map((model) => {
                const providerLabel = localizeClassificationName(
                  { name: model.provider_name || '', name_en: model.provider_name_en },
                  isEn ? 'en' : 'zh',
                  (_k, d) => d,
                );
                const desc =
                  (isEn ? model.description_en : model.description) || model.description || model.type_name;

                return (
                  <div
                    key={model.id || model.model_id}
                    className="portal-open-model-item"
                    onClick={() =>
                      navigate(`/home/models?model=${encodeURIComponent(model.model_id)}`)
                    }
                  >
                    <div>
                      <div
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          justifyContent: 'space-between',
                          gap: 10,
                          marginBottom: 8,
                        }}
                      >
                        <div style={{ display: 'inline-flex', alignItems: 'center', gap: 10, minWidth: 0 }}>
                          <span style={{ color: '#2559f6', flexShrink: 0 }}>
                            <ProviderBrandMark
                              hint={`${model.provider_name || ''} ${model.model_id}`}
                              size={20}
                            />
                          </span>
                          <span
                            style={{
                              fontSize: 16,
                              fontWeight: 750,
                              color: '#0a0d16',
                              overflow: 'hidden',
                              textOverflow: 'ellipsis',
                              whiteSpace: 'nowrap',
                            }}
                          >
                            {model.name || model.model_id}
                          </span>
                        </div>
                        {providerLabel && (
                          <span style={{ fontSize: 12, fontWeight: 600, color: '#64748b', flexShrink: 0 }}>
                            {providerLabel}
                          </span>
                        )}
                      </div>

                      <div
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          justifyContent: 'space-between',
                          gap: 8,
                          marginBottom: 8,
                        }}
                        onClick={(e) => e.stopPropagation()}
                      >
                        <code
                          style={{
                            fontSize: 12,
                            fontFamily: 'var(--mono)',
                            color: '#475569',
                            overflow: 'hidden',
                            textOverflow: 'ellipsis',
                            whiteSpace: 'nowrap',
                          }}
                        >
                          {model.model_id}
                        </code>
                        <Button
                          type="text"
                          size="small"
                          icon={<CopyOutlined />}
                          aria-label={`Copy ${model.model_id}`}
                          onClick={() => void copyWithFeedback(model.model_id, pt('btn_copied'))}
                          style={{ color: '#2559f6' }}
                        />
                      </div>

                      {desc && (
                        <p
                          style={{
                            fontSize: 13.5,
                            lineHeight: 1.55,
                            color: '#475569',
                            margin: 0,
                            display: '-webkit-box',
                            WebkitLineClamp: 2,
                            WebkitBoxOrient: 'vertical',
                            overflow: 'hidden',
                          }}
                        >
                          {desc}
                        </p>
                      )}
                    </div>

                    <div
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        fontSize: 12.5,
                        fontWeight: 600,
                        color: '#2559f6',
                      }}
                    >
                      <span>{model.type_name || 'AI Model'}</span>
                      <ArrowRightOutlined />
                    </div>
                  </div>
                );
              })}
            </div>
          ) : (
            <div style={{ padding: '24px 0 56px', marginBottom: 48 }}>
              <h3 style={{ fontSize: 17.5, fontWeight: 750, margin: '0 0 6px', color: '#0a0d16' }}>
                {pt('featured_fallback_title')}
              </h3>
              <p style={{ fontSize: 14, color: '#475569', margin: 0 }}>{pt('featured_fallback_desc')}</p>
            </div>
          )}

          {/* Unboxed Horizontal 3-Step Workflow + Borderless Quick Links */}
          <h3
            style={{
              fontSize: 'clamp(1.45rem, 2.2vw, 1.95rem)',
              fontWeight: 850,
              margin: '0 0 28px',
              color: '#0a0d16',
            }}
          >
            {pt('step_heading')}
          </h3>

          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(260px, 1fr))',
              gap: '24px 48px',
              marginBottom: 56,
            }}
          >
            {[
              { num: pt('step1_num'), t: pt('step1_title'), d: pt('step1_desc') },
              { num: pt('step2_num'), t: pt('step2_title'), d: pt('step2_desc') },
              { num: pt('step3_num'), t: pt('step3_title'), d: pt('step3_desc') },
            ].map((s) => (
              <div key={s.num}>
                <div
                  style={{
                    fontFamily: 'var(--mono)',
                    fontSize: 13,
                    fontWeight: 800,
                    color: '#2559f6',
                    marginBottom: 8,
                  }}
                >
                  [{s.num}]
                </div>
                <div style={{ fontSize: 17, fontWeight: 750, color: '#0a0d16', marginBottom: 6 }}>
                  {s.t}
                </div>
                <p style={{ fontSize: 13.5, lineHeight: 1.62, color: '#475569', margin: 0 }}>
                  {s.d}
                </p>
              </div>
            ))}
          </div>

          <div className="portal-open-grid-3">
            {[
              { to: '/home/models', t: pt('qnav1_title'), d: pt('qnav1_desc') },
              { to: '/home/partners', t: pt('qnav2_title'), d: pt('qnav2_desc') },
              { to: '/home/about', t: pt('qnav3_title'), d: pt('qnav3_desc') },
            ].map((navCard) => (
              <Link key={navCard.to} to={navCard.to} className="portal-open-link-item">
                <div>
                  <div style={{ fontSize: 16, fontWeight: 750, color: '#0a0d16', marginBottom: 4 }}>
                    {navCard.t}
                  </div>
                  <div style={{ fontSize: 13.5, lineHeight: 1.55, color: '#475569' }}>
                    {navCard.d}
                  </div>
                </div>
                <ArrowRightOutlined style={{ color: '#2559f6', marginTop: 4, flexShrink: 0 }} />
              </Link>
            ))}
          </div>
        </div>
      </section>

      {/* ── LAYER 5: FULL-BLEED COSMIC CLOSING CTA FLOWING INTO FOOTER ── */}
      <section className="portal-cosmos-band" style={{ padding: '88px 0' }}>
        <PortalStarCanvas forceCosmos count={34} />
        <div
          className="portal-container"
          style={{ position: 'relative', zIndex: 2, textAlign: 'center', maxWidth: 820 }}
        >
          <h2
            style={{
              fontSize: 'clamp(1.75rem, 3vw, 2.65rem)',
              fontWeight: 850,
              letterSpacing: '-0.03em',
              margin: '0 0 14px',
              color: '#ffffff',
            }}
          >
            {pt('cta_title')}
          </h2>
          <p style={{ fontSize: 15.5, color: '#cbd5e1', margin: '0 auto 30px', maxWidth: 620 }}>
            {pt('cta_desc')}
          </p>

          <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'center', gap: 14 }}>
            <button
              type="button"
              className="portal-neon-cta"
              onClick={() => navigate(token ? consolePath : '/register')}
            >
              <RocketOutlined />
              <span>{token ? pt('cta_primary_user') : pt('cta_primary_guest')}</span>
            </button>
            <Button
              size="large"
              icon={<ReadOutlined />}
              onClick={() => navigate('/docs')}
              style={{
                height: 48,
                paddingInline: 26,
                borderRadius: 999,
                fontSize: 15,
                fontWeight: 600,
                color: '#f8fafc',
                background: 'rgba(255, 255, 255, 0.08)',
                borderColor: 'rgba(255, 255, 255, 0.2)',
              }}
            >
              {pt('cta_secondary')}
            </Button>
          </div>
        </div>
      </section>
    </PortalLayout>
  );
};

export default PortalHome;
