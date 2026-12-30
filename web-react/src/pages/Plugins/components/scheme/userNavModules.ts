const modules = [
  ['home', '首页', 'home'],
  ['image', '图片', 'images'],
  ['video', '视频', 'videos'],
  ['video_enhance', 'AI Super超画质', 'video-enhance'],
  ['audio', '音频', 'audios'],
  ['chat', '文本（LLM）', 'chats'],
  ['image_edit', '图片编辑', 'images?view=edit'],
  ['skills', 'Skills 技能', 'skills'],
  ['workflow', '工作流', 'workflows'],
] as const;

export type UserNavModuleId = (typeof modules)[number][0];

export type UserNavModule = {
  id: UserNavModuleId;
  enabled: boolean;
  title: string;
};

export const USER_NAV_TITLE_MAX = 32;
const USER_NAV_FALLBACK_PATH = '/playground-2026/assets/all';

const NAV_DEFS = modules.map(([id, defaultTitle, slug]) => ({
  id, defaultTitle, defaultEnabled: true, path: '/playground-2026/' + slug,
  i18nKey: 'shell.' + id,
}));

const NAV_DEF_MAP = Object.fromEntries(NAV_DEFS.map((d) => [d.id, d])) as Record<
  UserNavModuleId,
  (typeof NAV_DEFS)[number]
>;

export function defaultUserNavModules(): UserNavModule[] {
  return NAV_DEFS.map((d) => ({
    id: d.id,
    enabled: d.defaultEnabled,
    title: '',
  }));
}

export function userNavModuleDef(id: UserNavModuleId) {
  return NAV_DEF_MAP[id];
}

function sanitizeTitle(raw: unknown): string {
  if (typeof raw !== 'string') return '';
  return Array.from(raw).slice(0, USER_NAV_TITLE_MAX).join('').trim();
}

function isNavId(id: unknown): id is UserNavModuleId {
  return typeof id === 'string' && Object.hasOwn(NAV_DEF_MAP, id);
}

function parseItem(raw: unknown): UserNavModule | null {
  if (!raw || typeof raw !== 'object') return null;
  const rec = raw as { id?: unknown; enabled?: unknown; title?: unknown };
  if (!isNavId(rec.id)) return null;
  const def = NAV_DEF_MAP[rec.id];
  return {
    id: rec.id,
    enabled: typeof rec.enabled === 'boolean' ? rec.enabled : def.defaultEnabled,
    title: sanitizeTitle(rec.title),
  };
}

export function normalizeUserNavModules(
  raw: unknown,
  legacy?: {
    audioEnabled?: boolean | null;
    workflowEnabled?: boolean | null;
    workflowMenuTitle?: string | null;
  },
): UserNavModule[] {
  const seen = new Set<UserNavModuleId>();
  const items: UserNavModule[] = [];
  if (Array.isArray(raw)) {
    for (const row of raw) {
      const item = parseItem(row);
      if (!item || seen.has(item.id)) continue;
      seen.add(item.id);
      items.push(item);
    }
  }
  for (const def of NAV_DEFS) {
    if (!seen.has(def.id)) {
      const item: UserNavModule = {
        id: def.id,
        enabled: def.defaultEnabled,
        title: '',
      };
      if (def.id === 'home') {
        items.unshift(item);
      } else {
        items.push(item);
      }
    }
  }
  const homeIdx = items.findIndex((m) => m.id === 'home');
  if (homeIdx > 0) {
    const [home] = items.splice(homeIdx, 1);
    items.unshift(home);
  }
  if (!Array.isArray(raw) || raw.length === 0) {
    const audio = items.find((m) => m.id === 'audio');
    const workflow = items.find((m) => m.id === 'workflow');
    if (audio && typeof legacy?.audioEnabled === 'boolean') audio.enabled = legacy.audioEnabled;
    if (workflow) {
      if (typeof legacy?.workflowEnabled === 'boolean') workflow.enabled = legacy.workflowEnabled;
      if (typeof legacy?.workflowMenuTitle === 'string') {
        workflow.title = sanitizeTitle(legacy.workflowMenuTitle);
      }
    }
  }
  return items;
}

// 自定义标题仅用于简体中文。服务端的内置标题始终用当前语言呈现。
export function resolveNavTitle(
  mod: UserNavModule,
  t: (key: string, fallback: string) => string,
  language: string,
): string {
  const def = NAV_DEF_MAP[mod.id];
  const title = mod.title?.trim();
  const builtin = title === def.defaultTitle || (mod.id === 'chat' && title === '聊天');
  if (language === 'zh' && title && !builtin) return title;
  return t(def.i18nKey, def.defaultTitle);
}

export function enabledUserNavModules(items: UserNavModule[]): UserNavModule[] {
  return items.filter((m) => m.enabled);
}

export function firstEnabledNavPath(items: UserNavModule[]): string {
  const first = items.find((m) => m.enabled);
  return first ? NAV_DEF_MAP[first.id].path : USER_NAV_FALLBACK_PATH;
}

const aliases = new Map([
  ['', 'home'],
  ['images/generate', 'images'], ['generate-image', 'images'],
  ['videos/generate', 'videos'], ['generate-video', 'videos'],
  ['audio', 'audios'], ['audios/generate', 'audios'],
  ['assets/uploads', 'assets/all'], ['resources/uploads', 'assets/all'],
  ['resources/works', 'assets/works'], ['works', 'assets/works'],
  ['resources/favorites', 'assets/favorites'], ['works/favorites', 'assets/favorites'],
]);

export function canonicalStudioPath(pathname: string): string {
  const base = '/playground-2026';
  const path = pathname.replace(/\/+$/, '');
  if (path !== base && !path.startsWith(base + '/')) return path;
  const slug = path.slice(base.length + 1);
  return aliases.has(slug) ? base + '/' + aliases.get(slug) : path;
}

export function navIdFromPath(path: string): UserNavModuleId | null {
  const [pathname, search] = path.split('?');
  const canonical = canonicalStudioPath(pathname);
  if (canonical === '/playground-2026/images' && new URLSearchParams(search).get('view') === 'edit') {
    return 'image_edit';
  }
  if (/^\/playground-2026\/workflows\/[1-9]\d*$/.test(canonical)) return 'workflow';
  if (/^\/playground-2026\/chats\/[^/]+$/.test(canonical)) return 'chat';
  if (/^\/playground-2026\/skills\/[^/]+$/.test(canonical)) return 'skills';
  return NAV_DEFS.find(def => canonical === def.path)?.id ?? null;
}

// Resolve aliases and availability before mounting a tool. A hidden tool must
// never consume a pending draft or start a request during the redirect.
export function studioDestination(pathname: string, search: string, modules: UserNavModule[]) {
  const path = canonicalStudioPath(pathname);
  const id = navIdFromPath(path + search);
  const album = path.match(/^\/playground-2026\/assets\/albums\/([1-9]\d*)$/);
  const workflow = path.match(/^\/playground-2026\/workflows\/([1-9]\d*)$/);
  const albumId = album ? Number(album[1]) : undefined;
  const workflowId = workflow ? Number(workflow[1]) : undefined;
  const library = /^\/playground-2026\/assets\/(all|works|favorites)$/.test(path)
    || Number.isSafeInteger(albumId);
  const available = (library || modules.some(item => item.id === id && item.enabled))
    && (!workflow || Number.isSafeInteger(workflowId));
  const redirect = !available ? firstEnabledNavPath(modules) : path === pathname ? undefined : path + search;
  const key = id ? NAV_DEF_MAP[id].path : path;
  return { id, key, path, albumId, workflowId, redirect };
}

export function patchUserNavModule(
  items: UserNavModule[],
  id: UserNavModuleId,
  patch: Partial<Pick<UserNavModule, 'enabled' | 'title'>>,
): UserNavModule[] {
  return items.map((m) => (m.id === id ? { ...m, ...patch } : m));
}

export function moveUserNavModule(items: UserNavModule[], index: number, direction: 'up' | 'down'): UserNavModule[] {
  const target = direction === 'up' ? index - 1 : index + 1;
  if (target < 0 || target >= items.length) return items;
  if (items[index]?.id === 'home' || items[target]?.id === 'home') return items;
  const next = items.slice();
  const tmp = next[index];
  next[index] = next[target];
  next[target] = tmp;
  return next;
}
