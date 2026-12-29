import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { renderToStaticMarkup } from 'react-dom/server';
import { createServer } from 'vite';
import { normalizeLanguage, uiLanguages } from '../utils/language.ts';

test('page and embedded failures have localized, actionable fallbacks without exposing error details', async t => {
  // Load the actual JSX and import.meta.glob dictionaries. No listener, router or component provider.
  const vite = await createServer({
    root: fileURLToPath(new URL('../../', import.meta.url)),
    configFile: false,
    envFile: false,
    server: { middlewareMode: true, hmr: false, watch: null },
    optimizeDeps: { noDiscovery: true },
    appType: 'custom',
  });
  t.after(() => vite.close());
  const { ErrorBoundary } = await vite.ssrLoadModule('/src/components/ErrorBoundary.tsx');
  const { default: i18n } = await vite.ssrLoadModule('/src/i18n.ts');
  for (const lang of uiLanguages) {
    await i18n.changeLanguage(normalizeLanguage(lang));
    const file = new URL('../locales/' + lang + '.json', import.meta.url);
    const { menu, common } = JSON.parse(readFileSync(file, 'utf8'));
    for (const page of [false, true]) {
      for (const chunk of [false, true]) {
        const context = [lang, page ? 'page' : 'panel', chunk ? 'chunk' : 'runtime'].join('/');
        const boundary = new ErrorBoundary({ page });
        const detail = chunk ? 'Failed to fetch dynamically imported module: /private-detail' : 'private-detail';
        boundary.state = ErrorBoundary.getDerivedStateFromError(new Error(detail));
        const html = renderToStaticMarkup(boundary.render());
        const has = text => Boolean(text) && html.includes(renderToStaticMarkup(text));
        assert.doesNotMatch(html, /private-detail/, context);
        assert.equal(html.includes('href="/home"'), page, context);
        assert.ok(has(page ? common.page_error : common.panel_error), context);
        assert.equal(has(common.refresh), page || chunk, context);
        assert.equal((html.match(/<button/g) || []).length, page && !chunk ? 2 : 1, context);
        if (!chunk) assert.ok(has(common.try_again), context);
        if (page) {
          assert.ok(has(menu.portal_home), context);
          assert.ok(has(chunk ? common.reload_page_hint : common.page_retry_hint), context);
        }
      }
    }
  }
});
