import React, { useEffect, useMemo, useRef } from 'react';
import { ConfigProvider, Dropdown, theme } from 'antd';
import type { MenuProps } from 'antd';
import { Globe, Moon, Sun } from 'lucide-react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import LaiaiBrandMark from '../../components/LaiaiBrandMark';
import useSettingsStore from '../../store/settings';
import { useThemeStore } from '../../store/theme';
import { LANG_NAME_MAP, persistUserLanguagePreference, resolveContentLang } from '../../utils/language';
import './authEditorial.css';

interface AuthEditorialShellProps {
  title: React.ReactNode;
  subtitle: React.ReactNode;
  asideBadge?: string;
  asideHeadline?: string;
  asideDescription?: string;
  bottomSlot?: React.ReactNode;
  children: React.ReactNode;
}

const AuthWaveCanvas: React.FC<{ isLight: boolean }> = ({ isLight }) => {
  const canvasRef = useRef<HTMLCanvasElement | null>(null);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    const prefersReduced =
      typeof window !== 'undefined' &&
      window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;

    let rafId = 0;
    let phase = 0;
    let width = 0;
    let height = 0;

    const resize = () => {
      const rect = canvas.getBoundingClientRect();
      if (!rect.width || !rect.height) return;
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      width = rect.width;
      height = rect.height;
      canvas.width = Math.round(width * dpr);
      canvas.height = Math.round(height * dpr);
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    };

    const drawFrame = (t: number) => {
      if (!width || !height) return;

      // Base warm surface gradient
      const bgGrad = ctx.createLinearGradient(0, 0, width, height);
      if (isLight) {
        bgGrad.addColorStop(0, '#F5F2EB');
        bgGrad.addColorStop(0.55, '#EFECE4');
        bgGrad.addColorStop(1, '#EADFD3');
      } else {
        bgGrad.addColorStop(0, '#181715');
        bgGrad.addColorStop(0.55, '#1F1D1A');
        bgGrad.addColorStop(1, '#26211D');
      }
      ctx.fillStyle = bgGrad;
      ctx.fillRect(0, 0, width, height);

      // Ambient warm terracotta glow orb
      const glow = ctx.createRadialGradient(
        width * (0.55 + 0.08 * Math.sin(t * 0.4)),
        height * (0.42 + 0.06 * Math.cos(t * 0.35)),
        12,
        width * 0.55,
        height * 0.44,
        Math.max(width, height) * 0.65,
      );
      if (isLight) {
        glow.addColorStop(0, 'rgba(201, 100, 66, 0.24)');
        glow.addColorStop(0.5, 'rgba(217, 119, 87, 0.11)');
        glow.addColorStop(1, 'rgba(201, 100, 66, 0)');
      } else {
        glow.addColorStop(0, 'rgba(220, 122, 84, 0.28)');
        glow.addColorStop(0.45, 'rgba(181, 80, 46, 0.14)');
        glow.addColorStop(1, 'rgba(27, 26, 24, 0)');
      }
      ctx.fillStyle = glow;
      ctx.fillRect(0, 0, width, height);

      // Flowing silk wave bands
      const ribbons = isLight
        ? [
            { yFrac: 0.38, amp: 44, freq: 0.0042, speed: 0.9, fill: 'rgba(217, 119, 87, 0.13)', stroke: 'rgba(201, 100, 66, 0.24)' },
            { yFrac: 0.48, amp: 52, freq: 0.0034, speed: -0.75, fill: 'rgba(201, 100, 66, 0.15)', stroke: 'rgba(181, 80, 46, 0.26)' },
            { yFrac: 0.58, amp: 38, freq: 0.005, speed: 0.65, fill: 'rgba(232, 178, 152, 0.22)', stroke: 'rgba(201, 100, 66, 0.20)' },
            { yFrac: 0.68, amp: 30, freq: 0.0038, speed: -0.5, fill: 'rgba(181, 80, 46, 0.10)', stroke: 'rgba(143, 61, 34, 0.16)' },
          ]
        : [
            { yFrac: 0.36, amp: 46, freq: 0.0042, speed: 0.9, fill: 'rgba(220, 122, 84, 0.12)', stroke: 'rgba(241, 179, 151, 0.26)' },
            { yFrac: 0.47, amp: 54, freq: 0.0034, speed: -0.75, fill: 'rgba(201, 100, 66, 0.15)', stroke: 'rgba(220, 122, 84, 0.28)' },
            { yFrac: 0.58, amp: 40, freq: 0.005, speed: 0.65, fill: 'rgba(163, 77, 48, 0.16)', stroke: 'rgba(230, 154, 120, 0.22)' },
            { yFrac: 0.68, amp: 32, freq: 0.0038, speed: -0.5, fill: 'rgba(220, 122, 84, 0.09)', stroke: 'rgba(241, 179, 151, 0.14)' },
          ];

      for (let i = 0; i < ribbons.length; i += 1) {
        const r = ribbons[i];
        const baseY = height * r.yFrac;
        ctx.beginPath();
        ctx.moveTo(0, height);
        for (let x = 0; x <= width; x += 12) {
          const y =
            baseY +
            Math.sin(x * r.freq + t * r.speed + i * 1.4) * r.amp +
            Math.cos(x * r.freq * 0.55 - t * 0.6 + i) * (r.amp * 0.45);
          ctx.lineTo(x, y);
        }
        ctx.lineTo(width, height);
        ctx.closePath();
        ctx.fillStyle = r.fill;
        ctx.fill();

        ctx.beginPath();
        for (let x = 0; x <= width; x += 12) {
          const y =
            baseY +
            Math.sin(x * r.freq + t * r.speed + i * 1.4) * r.amp +
            Math.cos(x * r.freq * 0.55 - t * 0.6 + i) * (r.amp * 0.45);
          if (x === 0) ctx.moveTo(x, y);
          else ctx.lineTo(x, y);
        }
        ctx.strokeStyle = r.stroke;
        ctx.lineWidth = 1.25;
        ctx.stroke();
      }
    };

    resize();
    drawFrame(0);

    const observer = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(resize) : null;
    observer?.observe(canvas);

    if (prefersReduced) {
      return () => {
        observer?.disconnect();
      };
    }

    let last = performance.now();
    const tick = (now: number) => {
      if (!document.hidden) {
        const dt = Math.min((now - last) / 1000, 0.05);
        phase += dt;
        drawFrame(phase);
      }
      last = now;
      rafId = window.requestAnimationFrame(tick);
    };
    rafId = window.requestAnimationFrame(tick);

    return () => {
      window.cancelAnimationFrame(rafId);
      observer?.disconnect();
    };
  }, [isLight]);

  return <canvas ref={canvasRef} className="auth-wave-canvas" aria-hidden="true" />;
};

export const AuthEditorialShell: React.FC<AuthEditorialShellProps> = ({
  title,
  subtitle,
  asideBadge,
  asideHeadline,
  asideDescription,
  bottomSlot,
  children,
}) => {
  const { t, i18n } = useTranslation();
  const { settings } = useSettingsStore();
  const { themeMode, toggleTheme } = useThemeStore();

  const isLight = themeMode === 'light';
  const site = settings?.site;
  const siteName = site?.name || 'LAIAI';
  const activeLang = resolveContentLang(i18n.language);
  const enableThemeToggle = site?.enable_theme_toggle !== false;
  const enableMultilingual = site?.enable_multilingual !== false;

  const langItems: MenuProps['items'] = useMemo(
    () =>
      Object.entries(LANG_NAME_MAP).map(([code, label]) => ({
        key: code,
        label,
        onClick: () => {
          persistUserLanguagePreference(code);
          void i18n.changeLanguage(code === 'zh-TW' ? 'zhTW' : code);
        },
      })),
    [i18n],
  );

  const defaultHeadline = t('auth.aside_headline', '企业级多模型 AI API 分发网关');
  const defaultDesc = t(
    'auth.aside_desc',
    '统一接入 OpenAI、Claude、Gemini、DeepSeek 与 Seedance 视频大模型，按量计费、高精度对账与高可用路由调度。',
  );
  const copyrightText = site?.copyright?.trim() || `© 2026 ${siteName}`;

  return (
    <div className="auth-editorial-shell">
      <aside className="auth-editorial-aside">
        <AuthWaveCanvas isLight={isLight} />
        <div className="auth-aside-scrim" aria-hidden="true" />
        <div className="auth-aside-top">
          <span className="auth-aside-pill">
            <span className="auth-aside-dot" />
            {asideBadge || `${siteName} GATEWAY`}
          </span>
        </div>
        <div className="auth-aside-copy">
          <h2 className="auth-aside-headline">{asideHeadline || defaultHeadline}</h2>
          <p className="auth-aside-desc">{asideDescription || defaultDesc}</p>
        </div>
      </aside>

      <div className="auth-editorial-col">
        <header className="auth-topbar">
          <Link to="/home" className="auth-brand-link" aria-label={siteName}>
            {site?.logo ? (
              <img
                src={site.logo}
                alt={siteName}
                style={{ width: 24, height: 24, objectFit: 'contain', borderRadius: 6 }}
              />
            ) : (
              <LaiaiBrandMark size={24} />
            )}
            <span>{siteName}</span>
          </Link>

          <div className="auth-topbar-actions">
            {enableThemeToggle && (
              <button
                type="button"
                className="auth-icon-btn"
                onClick={toggleTheme}
                aria-label={isLight ? t('theme.dark', '切换深色模式') : t('theme.light', '切换浅色模式')}
                title={isLight ? t('theme.dark', '切换深色模式') : t('theme.light', '切换浅色模式')}
              >
                {isLight ? <Moon size={16} /> : <Sun size={16} />}
              </button>
            )}
            {enableMultilingual && (
              <Dropdown
                menu={{ items: langItems, selectable: true, selectedKeys: [activeLang] }}
                placement="bottomRight"
              >
                <button
                  type="button"
                  className="auth-icon-btn"
                  aria-label={t('header.language', '切换语言')}
                  title={LANG_NAME_MAP[activeLang] || '简体中文'}
                >
                  <Globe size={16} />
                </button>
              </Dropdown>
            )}
          </div>
        </header>

        <main className="auth-main">
          <div className="auth-form-wrap">
            <h1 className="auth-heading">{title}</h1>
            <p className="auth-subtitle">{subtitle}</p>

            <ConfigProvider
              theme={{
                algorithm: isLight ? theme.defaultAlgorithm : theme.darkAlgorithm,
                token: {
                  colorPrimary: isLight ? '#C96442' : '#DC7A54',
                  colorTextLightSolid: '#ffffff',
                  colorBgContainer: isLight ? '#FDFCF9' : '#242320',
                  colorBgElevated: isLight ? '#FDFCF9' : '#242320',
                  colorBorder: isLight ? '#DFD8CA' : 'rgba(255, 255, 255, 0.13)',
                  colorText: isLight ? '#141413' : '#F9F8F4',
                  colorTextPlaceholder: isLight ? 'rgba(20, 20, 19, 0.36)' : 'rgba(249, 248, 244, 0.36)',
                  borderRadius: 8,
                  controlHeightLG: 40,
                },
                components: {
                  Button: {
                    primaryColor: '#ffffff',
                    colorTextLightSolid: '#ffffff',
                  },
                },
              }}
            >
              {children}
            </ConfigProvider>

            {bottomSlot && <div className="auth-switch-row">{bottomSlot}</div>}
          </div>
        </main>

        <footer className="auth-footer">
          <span>{copyrightText}</span>
          <div className="auth-footer-links">
            <Link to="/home">{t('menu.portal_home', '首页')}</Link>
            <Link to="/home/models">{t('menu.marketplace', '模型广场')}</Link>
            <Link to="/docs/quickstart/doc0003">{t('menu.docs', '接口文档')}</Link>
          </div>
        </footer>
      </div>
    </div>
  );
};

export default AuthEditorialShell;
