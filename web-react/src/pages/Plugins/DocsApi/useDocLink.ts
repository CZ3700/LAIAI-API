import { useEffect, useState, type RefObject } from 'react';
import request from '../../../utils/request';
import { coalesceAsync } from '../../../utils/coalesceAsync';
import { buildDocHref, type DocsTreeNode } from '../../../utils/docsContentVars';

// Article IDs are site-specific. Only link to leaves in the current public tree.
export function useDocLink(lang: string, slugs: string[], section?: RefObject<HTMLElement | null>) {
  const [published, setPublished] = useState<{ lang: string; tree: DocsTreeNode[] }>();
  useEffect(() => {
    let active = true;
    const load = () => {
      const path = '/plugins/docs-api/public/tree';
      const options = { params: { lang }, skipErrorHandler: true };
      coalesceAsync(path + ':' + lang,
        () => request.get<unknown, { tree: DocsTreeNode[] }>(path, options), { recentMs: 15000 })
        .then(({ tree }) => { if (active && Array.isArray(tree)) setPublished({ lang, tree }); })
        .catch(() => { if (active) setPublished(undefined); });
    };
    // On the home page keep the docs request out of the first viewport.
    let observer: IntersectionObserver | undefined;
    if (section?.current && typeof IntersectionObserver !== 'undefined') {
      observer = new IntersectionObserver(([entry]) => {
        if (!entry.isIntersecting) return;
        observer?.disconnect();
        load();
      }, { rootMargin: '600px' });
      observer.observe(section.current);
    } else {
      load();
    }
    return () => { active = false; observer?.disconnect(); };
  }, [lang, section]);

  if (published?.lang === lang) {
    for (const slug of slugs) {
      const href = buildDocHref(published.tree, slug, '/docs');
      if (href !== '#') return href;
    }
  }
  return '/docs';
}
