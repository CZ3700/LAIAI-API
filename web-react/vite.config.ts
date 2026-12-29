import { defineConfig, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';

const apiTarget = process.env.VITE_API_TARGET || 'http://127.0.0.1:8080';
const frontendPort = Number(process.env.FRONTEND_PORT || process.env.VITE_PORT || 5174) || 5174;

/**
 * Rewrites RegExp lookbehind patterns (unsupported on iOS Safari / WeChat WKWebView < 16.4)
 * inside third-party markdown dependencies so the app parses and runs cleanly on iOS 16.2.
 */
function ios162CompatPlugin(): Plugin {
  return {
    name: 'laiai-ios162-compat',
    enforce: 'pre',
    transform(code, id) {
      const normalized = id.replace(/\\/g, '/');

      if (normalized.endsWith('/mdast-util-gfm-autolink-literal/lib/index.js')) {
        let next = code;
        const replacements: Array<[string, string, string]> = [
          [
            '/(?<![\\da-z])(https?:\\/\\/|www(?=\\.))([\\w-]*\\.[\\w\\-.]*)([^\\t\\n\\r ]*)/gi',
            '/(https?:\\/\\/|www(?=\\.))([\\w-]*\\.[\\w\\-.]*)([^\\t\\n\\r ]*)/gi',
            'autolink url lookbehind',
          ],
          [
            '/(?<![\\w+\\-.@])xmpp:',
            '/xmpp:',
            'autolink xmpp lookbehind',
          ],
          [
            '/(?<![\\w+\\-.@])mailto:',
            '/mailto:',
            'autolink mailto lookbehind',
          ],
          [
            '/(?<![\\w+\\-.]|(?:^|[^\\d@A-Za-z])(?:mailto|xmpp):)',
            '/',
            'autolink email lookbehind',
          ],
        ];

        for (const [needle, replacement, label] of replacements) {
          if (!next.includes(needle)) {
            throw new Error(`[laiai-ios162-compat] failed to match ${label} in ${normalized}`);
          }
          next = next.replace(needle, replacement);
        }

        const mailtoSig = 'function findMailto(_, atext, label) {';
        if (!next.includes(mailtoSig)) {
          throw new Error('[laiai-ios162-compat] failed to match findMailto signature');
        }
        next = next.replace(
          mailtoSig,
          'function findMailto(_, atext, label, match) {\n  if (match && match.index > 0 && /[\\w+\\-.@]/.test(match.input.charAt(match.index - 1))) {\n    return false\n  }',
        );

        const emailSig = 'function findEmail(_, atext, label) {';
        if (!next.includes(emailSig)) {
          throw new Error('[laiai-ios162-compat] failed to match findEmail signature');
        }
        next = next.replace(
          emailSig,
          'function findEmail(_, atext, label, match) {\n  if (match && match.index > 0) {\n    const before = match.input.slice(0, match.index)\n    if (/[\\w+\\-.]$/.test(before) || /(?:^|[^\\d@A-Za-z])(?:mailto|xmpp):$/.test(before)) {\n      return false\n    }\n  }',
        );

        const xmppGuard = 'if (\n    /[\\d\\-_]$/.test(label) ||';
        if (!next.includes(xmppGuard)) {
          throw new Error('[laiai-ios162-compat] failed to match findXmpp guard');
        }
        next = next.replace(
          xmppGuard,
          'if (\n    (match && match.index > 0 && /[\\w+\\-.@]/.test(match.input.charAt(match.index - 1))) ||\n    /[\\d\\-_]$/.test(label) ||',
        );

        return { code: next, map: null };
      }

      if (normalized.endsWith('/md-editor-rt/lib/es/chunks/Editor.mjs')) {
        const needle = 'new RegExp(`(?<=!\\\\[.*\\\\]\\\\()([^)\\\\s]+)(?=\\\\s?["\']?.*["\']?\\\\))`, "g")';
        if (!code.includes(needle)) {
          throw new Error('[laiai-ios162-compat] failed to match Editor.mjs image paste lookbehind');
        }
        const next = code.replace(
          'const h = s.match(\n          ' + needle + '\n        );',
          'const _laiaiMatches = Array.from(s.matchAll(/!\\[.*\\]\\(([^)\\s]+)(?=\\s?["\']?.*["\']?\\))/g), (m) => m[1]);\n        const h = _laiaiMatches.length ? _laiaiMatches : null;',
        );
        if (next === code) {
          throw new Error('[laiai-ios162-compat] failed to replace Editor.mjs image paste block');
        }
        return { code: next, map: null };
      }

      return null;
    },
  };
}

export default defineConfig({
  plugins: [ios162CompatPlugin(), react(), tailwindcss()],
  resolve: {
    dedupe: ['react', 'react-dom', 'react-is'],
  },
  server: {
    host: '::',
    port: frontendPort,
    proxy: {
      '^/api(/|$)': { target: apiTarget, changeOrigin: true },
      '^/v1(/|$)': { target: apiTarget, changeOrigin: true },
      '^/v1beta(/|$)': { target: apiTarget, changeOrigin: true },
      '^/anthropic(/|$)': { target: apiTarget, changeOrigin: true },
      '^/mj(/|$)': { target: apiTarget, changeOrigin: true },
      '^/assets/icons/lobe/': { target: apiTarget, changeOrigin: true },
      '^/healthz$': { target: apiTarget, changeOrigin: true },
    },
  },
  build: {
    target: ['es2020', 'safari15'],
    assetsDir: 'assets',
    chunkSizeWarningLimit: 1500,
    rollupOptions: {
      output: {
        manualChunks(id) {
          // Keep each language's app and plugin dictionaries together without
          // pulling the on-demand languages into the initial page load.
          const locale = id.match(/\/locales\/([^/]+)\.json$/);
          if (locale) {
            const consoleOnly = id.includes('/src/pages/') && !id.includes('/src/pages/Plugins/');
            return (consoleOnly ? 'console-locales-' : 'locales-') + locale[1];
          }
        },
      },
    },
  },
});
