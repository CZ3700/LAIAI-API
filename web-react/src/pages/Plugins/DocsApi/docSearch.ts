import { mediaGuides } from './mediaGuides.ts';

type Article = {
  id: number;
  title: string;
  is_dir: boolean;
  slug?: string;
  children?: Article[];
};

// Aliases for the built-in documentation slugs only. A deployment can hide,
// rename or remove articles, so results must always come from its public tree.
const image = 'POST /v1/images/generations';
const edit = 'POST /v1/images/edits';
const video = 'POST /v1/video/generations';
const status = 'GET /v1/video/generations/{id}';
const cancel = 'DELETE /v1/video/generations/{id}';
const routes: Record<string, string[]> = {
  chat: ['POST /v1/chat/completions'],
  'chat-completions': ['POST /v1/chat/completions', 'POST /v1/responses'],
  'chat-anthropic': ['POST /v1/messages'],
  'anthropic-claude': ['POST /v1/messages'],
  'google-gemini': ['POST /v1beta/models/{model}:generateContent'],
  images: [image, edit, 'POST /v1/images/variations'],
  video: [video, status, status + '/content', cancel],
  ...Object.fromEntries(Object.keys(mediaGuides.images).map(slug => [slug, [image]])),
  ...Object.fromEntries(Object.keys(mediaGuides.video).map(slug => [slug, [video]])),
  'gpt-image': [image, edit],
  'kling-image': [image, 'POST /v1/images/omni-image'],
  embeddings: ['POST /v1/embeddings'],
  rerank: ['POST /v1/rerank'],
  'text-to-speech': ['POST /v1/audio/speech'],
  'speech-to-text': ['POST /v1/audio/transcriptions'],
  'balance-models': ['GET /v1/models', 'GET /v1/balance'],
  'site-api-models': ['GET /v1/models', 'GET /v1beta/models', 'GET /api/v3/models'],
  models: ['GET /v1/models'],
  endpoints: [
    'GET /v1/models', 'GET /v1beta/models', 'GET /v1/balance', 'GET /v1/user/balance',
    'POST /v1/embeddings', 'POST /v1/rerank', 'POST /v1/audio/transcriptions', 'POST /v1/audio/speech',
    'POST /v1/chat/completions', 'POST /v1/responses', 'POST /v1/messages',
    'POST /v1beta/models/{model}:generateContent', 'POST /v1beta/models/{model}:streamGenerateContent',
    image, edit, 'POST /v1/images/variations', video, status, cancel,
  ],
};

function queryText(query: string) {
  const text = query.trim().toLowerCase().replace(/\s+/g, ' ')
    .replace(/^(?:(get|post|delete) )?https?:\/\/[^/]+\/(.+)$/, (_, method, path) => (method ? method + ' ' : '') + '/' + path);
  if (!/^(?:(get|post|delete) )?\/?(?:v1(?:beta)?|api\/v3)\//.test(text)) return text;
  return text.replace(/[?#].*$/, '')
    .replace(/(\/?v1\/video\/generations)\/[^/]+/, '$1/{id}')
    .replace(/(\/?v1beta\/models)\/[^/:]+:((?:stream)?generatecontent)/, '$1/{model}:$2');
}

export function searchDocs(tree: Article[], query: string) {
  const value = queryText(query);
  const words = value.split(' ');
  const matches: (Pick<Article, 'id' | 'title' | 'is_dir'> & { route?: string })[] = [];
  const overview: typeof matches = [];
  function visit(nodes: Article[]) {
    for (const { id, title, is_dir, slug, children } of nodes) {
      const paths = slug && !is_dir && Object.hasOwn(routes, slug) ? routes[slug] : [];
      const name = (title + ' ' + (slug ?? '')).toLowerCase();
      const route = value ? paths.find(endpoint => words.every(word => endpoint.toLowerCase().includes(word))) : undefined;
      const byName = words.every(word => name.includes(word));
      if (route || byName) {
        const results = route && !byName && slug === 'endpoints' ? overview : matches;
        results.push({ id, title, is_dir, route: route ?? (slug === 'endpoints' ? undefined : paths[0]) });
      }
      if (children?.length) visit(children);
    }
  }
  visit(tree);
  return matches.concat(overview);
}
