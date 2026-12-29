import request from '../../../../utils/request';
import type { PlaygroundModel } from '../../components/scheme/types';
import type { UserNavModule } from '../../components/scheme/userNavModules';

export type PGMediaType = 'image' | 'video' | 'audio';
export type PGSourceType = 'work' | 'upload';
export type PGAssetStatus = 'pending' | 'done' | 'error';

export interface PGPromptPreset {
  id: string;
  label: string;
  prompt: string;
  modality: 'image' | 'video' | 'audio' | 'chat';
}

export interface PGErrorMapping {
  pattern: string;
  message: string;
  code?: string;
}

export interface PGSkillCategory {
  id: string;
  name: string;
  name_en: string;
  sort_order: number;
  is_system: number;
}

export interface PGSkill {
  id: string;
  user_id: number | null;
  slug: string;
  name: string;
  description: string;
  body_md: string;
  applies_to: string;
  trigger_words: string;
  source: 'official' | 'user';
  enabled: number;
  created_at: string;
  updated_at: string;
}

export interface PGPublicConfig {
  models: PlaygroundModel[];
  schemes: any[];
  user_nav_modules: UserNavModule[];
  prompt_presets: PGPromptPreset[];
  storage_configured: boolean;
  prompt_optimize_enabled?: boolean;
  error_mappings?: PGErrorMapping[];
  default_quota_mb?: number;
}

export function translatePGError(raw: string, mappings?: PGErrorMapping[]): string {
  const msg = String(raw || '').trim();
  if (!msg) return '请求失败，请稍后重试';
  const lower = msg.toLowerCase();
  for (const m of mappings || []) {
    if (m.pattern && lower.includes(m.pattern.toLowerCase())) {
      return m.message || msg;
    }
  }
  return msg;
}

export interface PGAsset {
  id: number;
  org_id: number;
  user_id: number;
  uid: string;
  source_type: PGSourceType;
  media_type: PGMediaType;
  status: PGAssetStatus;
  file_name: string;
  file_size: number;
  file_url: string;
  object_key: string;
  thumbnail_url: string;
  prompt: string;
  model_mid: string;
  model_name: string;
  param_values: string;
  aspect_ratio: string;
  resolution: string;
  duration_seconds: number;
  width: number;
  height: number;
  upstream_task_id: string;
  sys_log_id: string;
  batch_id: string;
  error_message: string;
  is_favorite: boolean;
  album_ids: number[];
  created_at: string;
  updated_at: string;
}

export interface PGAlbum {
  id: number;
  name: string;
  kind: 'favorites' | 'custom';
  is_system: number;
  sort_order: number;
  item_count: number;
  created_at: string;
}

export interface PGStorageStats {
  used_bytes: number;
  quota_bytes: number;
  file_count: number;
  storage_configured: boolean;
}

export interface PGConversation {
  id: string;
  title: string;
  model_mid: string;
  skill_id: string;
  created_at: string;
  updated_at: string;
}

export interface PGMessage {
  id: string;
  conversation_id: string;
  role: 'system' | 'user' | 'assistant';
  content: string;
  reasoning_content: string;
  parts: string;
  usage_json: string;
  created_at: string;
}

export interface PGUserPrefs {
  favorite_models?: string[];
  favorite_voices?: string[];
  recent_modules?: string[];
  sidebar_collapsed?: boolean;
  zoom?: number;
  view_mode?: 'grid' | 'normal' | 'list';
  [key: string]: any;
}

export type WFPortModality = 'text' | 'image' | 'video' | 'audio' | 'any';
export type WFNodeKind = 'prompt' | 'asset' | 'director' | 'ai_image' | 'ai_video' | 'volc_enhance' | 'preview';

export interface WFNode {
  id: string;
  type: WFNodeKind;
  label?: string;
  x: number;
  y: number;
  data: Record<string, any>;
}

export interface WFEdge {
  id: string;
  source: string;
  sourceHandle: string;
  target: string;
  targetHandle: string;
}

export interface WFViewport {
  x: number;
  y: number;
  zoom: number;
}

export interface WFCanvasData {
  nodes: WFNode[];
  edges: WFEdge[];
  viewport: WFViewport;
}

export interface PGWorkflow {
  id: number;
  org_id: number;
  user_id: number;
  uid: string;
  name: string;
  description: string;
  cover_url: string;
  canvas_data: string;
  is_deleted: number;
  is_pinned: number;
  node_count: number;
  edge_count: number;
  asset_count: number;
  created_at: string;
  updated_at: string;
}

const PG = '/playground-2026';

function readPGAuthToken(): string {
  const direct = sessionStorage.getItem('token') || localStorage.getItem('token');
  if (direct) return direct;
  try {
    const raw = sessionStorage.getItem('laiai_auth') || localStorage.getItem('laiai_auth');
    if (raw) {
      const parsed = JSON.parse(raw) as { token?: string | null };
      if (parsed?.token) return parsed.token;
    }
  } catch {
    // ignore malformed storage
  }
  return '';
}

function extractPGErrorMessage(rawText: string, fallback: string): string {
  const trimmed = (rawText || '').trim();
  if (!trimmed) return fallback;
  try {
    const parsed = JSON.parse(trimmed);
    const extracted = parsed?.error?.message || parsed?.message || parsed?.detail;
    if (typeof extracted === 'string' && extracted.trim()) {
      return extracted.trim();
    }
  } catch {
    // plain-text error body
  }
  return trimmed;
}

export const pgApi = {
  getPublicConfig: () => request.get(`${PG}/public-config`) as Promise<PGPublicConfig>,

  getPrefs: () => request.get(`${PG}/prefs`) as Promise<{ prefs: PGUserPrefs }>,
  putPrefs: (prefs: PGUserPrefs) => request.put(`${PG}/prefs`, { prefs }) as Promise<{ prefs: PGUserPrefs }>,

  getModelConfig: (mid: string) =>
    request.get(`${PG}/model-configs/${encodeURIComponent(mid)}`) as Promise<{
      model_mid: string;
      param_values: Record<string, any>;
      is_locked: number;
    }>,
  putModelConfig: (mid: string, paramValues: Record<string, any>, isLocked = 1) =>
    request.put(`${PG}/model-configs/${encodeURIComponent(mid)}`, {
      param_values: paramValues,
      is_locked: isLocked,
    }),
  deleteModelConfig: (mid: string) =>
    request.delete(`${PG}/model-configs/${encodeURIComponent(mid)}`),

  getStorageStats: () => request.get(`${PG}/storage-stats`) as Promise<PGStorageStats>,

  listAssets: (params: {
    source?: 'all' | 'work' | 'upload' | 'favorites';
    album_id?: number;
    media_type?: PGMediaType;
    q?: string;
    sort?: 'recent' | 'oldest' | 'name';
    page?: number;
    per_page?: number;
  }) =>
    request.get(`${PG}/assets`, { params }) as Promise<{
      data: PGAsset[];
      total: number;
      page: number;
      per_page: number;
    }>,

  createAssetRecord: (payload: Omit<Partial<PGAsset>, 'param_values'> & { param_values?: any }) =>
    request.post(`${PG}/assets/records`, payload) as Promise<PGAsset>,

  patchAssetRecord: (id: number, payload: Record<string, any>) =>
    request.patch(`${PG}/assets/records/${id}`, payload) as Promise<PGAsset>,

  deleteAsset: (id: number) => request.delete(`${PG}/assets/${id}`),
  batchDeleteAssets: (ids: number[]) => request.post(`${PG}/assets/batch-delete`, { ids }),
  toggleFavorite: (id: number) =>
    request.post(`${PG}/assets/${id}/favorite`) as Promise<{ is_favorite: boolean; album_id: number }>,

  persistAsset: (payload: { asset_id?: number; source_url: string; media_type?: PGMediaType; file_name?: string }) =>
    request.post(`${PG}/assets/persist`, payload) as Promise<{
      persisted: boolean;
      file_url: string;
      object_key?: string;
      file_size?: number;
      reason?: string;
    }>,

  /** Upload via presigned direct PUT (TOS/COS), automatically falling back to server multipart upload. */
  uploadFile: async (file: File, mediaType?: PGMediaType): Promise<PGAsset> => {
    const inferred: PGMediaType =
      mediaType ||
      (file.type.startsWith('video/') ? 'video' : file.type.startsWith('audio/') ? 'audio' : 'image');
    try {
      const presign = (await request.post(`${PG}/assets/presign`, {
        file_name: file.name,
        content_type: file.type || 'application/octet-stream',
        file_size: file.size,
        media_type: inferred,
      })) as {
        upload_url: string;
        file_url: string;
        object_key: string;
        headers?: Record<string, string>;
      };
      const putResp = await fetch(presign.upload_url, {
        method: 'PUT',
        headers: presign.headers || {},
        body: file,
      });
      if (!putResp.ok) {
        throw new Error(`Direct PUT failed: ${putResp.status}`);
      }
      return (await request.post(`${PG}/assets/confirm`, {
        object_key: presign.object_key,
        file_name: file.name,
        file_size: file.size,
        content_type: file.type || 'application/octet-stream',
        media_type: inferred,
      })) as PGAsset;
    } catch {
      const fd = new FormData();
      fd.append('file', file);
      fd.append('media_type', inferred);
      return (await request.post(`${PG}/assets/upload`, fd, {
        headers: { 'Content-Type': 'multipart/form-data' },
      })) as PGAsset;
    }
  },

  listAlbums: () => request.get(`${PG}/albums`) as Promise<{ data: PGAlbum[] }>,
  createAlbum: (name: string) => request.post(`${PG}/albums`, { name }) as Promise<PGAlbum>,
  patchAlbum: (id: number, payload: { name?: string; sort_order?: number }) =>
    request.patch(`${PG}/albums/${id}`, payload) as Promise<PGAlbum>,
  deleteAlbum: (id: number) => request.delete(`${PG}/albums/${id}`),
  addAlbumItems: (id: number, assetIds: number[]) =>
    request.post(`${PG}/albums/${id}/items`, { asset_ids: assetIds }),
  removeAlbumItem: (id: number, assetId: number) =>
    request.delete(`${PG}/albums/${id}/items/${assetId}`),

  listConversations: () => request.get(`${PG}/conversations`) as Promise<{ data: PGConversation[] }>,
  createConversation: (payload: { title?: string; model_mid?: string; skill_id?: string }) =>
    request.post(`${PG}/conversations`, payload) as Promise<PGConversation>,
  getConversation: (id: string) =>
    request.get(`${PG}/conversations/${encodeURIComponent(id)}`) as Promise<{
      conversation: PGConversation;
      messages: PGMessage[];
    }>,
  patchConversation: (id: string, payload: { title?: string; model_mid?: string }) =>
    request.patch(`${PG}/conversations/${encodeURIComponent(id)}`, payload) as Promise<PGConversation>,
  deleteConversation: (id: string) =>
    request.delete(`${PG}/conversations/${encodeURIComponent(id)}`),
  appendMessage: (
    id: string,
    payload: {
      role: 'user' | 'assistant' | 'system';
      content: string;
      reasoning_content?: string;
      parts?: any[];
      usage?: any;
    },
  ) => request.post(`${PG}/conversations/${encodeURIComponent(id)}/messages`, payload) as Promise<PGMessage>,

  // M2: Skills & Prompt Optimize
  listSkillCategories: () => request.get(`${PG}/skill-categories`) as Promise<{ data: PGSkillCategory[] }>,
  listSkills: (params?: { source?: 'all' | 'official' | 'user'; category?: string; q?: string }) =>
    request.get(`${PG}/skills`, { params }) as Promise<{ data: PGSkill[] }>,
  createSkill: (payload: { name: string; description?: string; body_md: string; applies_to: string[]; trigger_words?: string[]; enabled?: number }) =>
    request.post(`${PG}/skills`, payload) as Promise<PGSkill>,
  updateSkill: (id: string, payload: Partial<{ name: string; description: string; body_md: string; applies_to: string[]; trigger_words: string[]; enabled: number }>) =>
    request.patch(`${PG}/skills/${encodeURIComponent(id)}`, payload) as Promise<PGSkill>,
  deleteSkill: (id: string) => request.delete(`${PG}/skills/${encodeURIComponent(id)}`),
  optimizePrompt: (payload: { prompt: string; modality: 'image' | 'video' | 'audio'; model_id?: string }) =>
    request.post(`${PG}/prompt-optimize`, payload, { timeout: 60000 }) as Promise<{ optimized_prompt: string; model: string }>,

  // M2: Image Editor & AI Super Video Enhance relay endpoints
  enhanceImage: (body: Record<string, any>) =>
    request.post(`${PG}/relay/api/v1/tools-sync/enhance-image`, body, { timeout: 180000 }) as Promise<any>,
  removeImageBackground: (body: Record<string, any>) =>
    request.post(`${PG}/relay/api/v1/tools-sync/remove-image-background`, body, { timeout: 180000 }) as Promise<any>,
  createVideoEnhanceTask: (body: Record<string, any>, variant: 'default' | 'fast' | 'generative' = 'default') => {
    const suffix = variant === 'fast' ? '-fast' : variant === 'generative' ? '-generative' : '';
    return request.post(`${PG}/relay/api/v1/tools/enhance-video${suffix}`, body, { timeout: 120000 }) as Promise<any>;
  },

  // M2: Admin configuration center
  getAdminConfig: () => request.get('/admin/playground-2026/config') as Promise<any>,
  saveAdminConfig: (payload: Record<string, any>) => request.put('/admin/playground-2026/config', payload),
  seedOfficialSchemes: (reset = false) =>
    request.post('/admin/playground-2026/schemes/seed-official', { reset }) as Promise<{ seeded_count: number; data: any[] }>,
  saveScheme: (scheme: Record<string, any>) =>
    request.post('/admin/playground-2026/schemes', scheme) as Promise<{ scheme: any; data: any[] }>,
  deleteScheme: (id: string) =>
    request.delete(`/admin/playground-2026/schemes/${encodeURIComponent(id)}`) as Promise<{ deleted: boolean; data: any[] }>,
  upsertSpaceGrant: (payload: { user_id?: number; user_query?: string; quota_mb: number; remark?: string }) =>
    request.post('/admin/playground-2026/space-grants', payload) as Promise<{ saved: boolean; data: any[] }>,
  deleteSpaceGrant: (userId: number) =>
    request.delete(`/admin/playground-2026/space-grants/${userId}`),

  // M3: Workflows CRUD & linked assets
  listWorkflows: (params?: { q?: string; pinned?: number; page?: number; per_page?: number }) =>
    request.get(`${PG}/workflows`, { params }) as Promise<{ data: PGWorkflow[]; total: number; page: number; per_page: number }>,
  createWorkflow: (payload: { name?: string; description?: string; cover_url?: string; canvas_data?: WFCanvasData | string }) =>
    request.post(`${PG}/workflows`, payload) as Promise<PGWorkflow>,
  getWorkflow: (id: number) =>
    request.get(`${PG}/workflows/${id}`) as Promise<{ workflow: PGWorkflow; assets: PGAsset[] }>,
  updateWorkflow: (
    id: number,
    payload: Partial<{ name: string; description: string; cover_url: string; canvas_data: WFCanvasData | string; is_pinned: number }>,
  ) => request.patch(`${PG}/workflows/${id}`, payload) as Promise<PGWorkflow>,
  duplicateWorkflow: (id: number) =>
    request.post(`${PG}/workflows/${id}/duplicate`) as Promise<PGWorkflow>,
  deleteWorkflow: (id: number) =>
    request.delete(`${PG}/workflows/${id}`) as Promise<{ deleted: boolean; id: number }>,
  listWorkflowAssets: (id: number) =>
    request.get(`${PG}/workflows/${id}/assets`) as Promise<{ data: PGAsset[] }>,
  attachWorkflowAssets: (id: number, assetIds: number[]) =>
    request.post(`${PG}/workflows/${id}/assets`, { asset_ids: assetIds }) as Promise<{ attached: number }>,
  detachWorkflowAsset: (id: number, assetId: number) =>
    request.delete(`${PG}/workflows/${id}/assets/${assetId}`) as Promise<{ detached: boolean }>,

  // Zero-plaintext session-authenticated relay proxy calls
  generateImages: (body: Record<string, any>) =>
    request.post(`${PG}/relay/v1/images/generations`, body, { timeout: 180000 }) as Promise<any>,
  editImages: (formData: FormData) =>
    request.post(`${PG}/relay/v1/images/edits`, formData, {
      headers: { 'Content-Type': 'multipart/form-data' },
      timeout: 180000,
    }) as Promise<any>,
  createVideoTask: (body: Record<string, any>) =>
    request.post(`${PG}/relay/v1/video/generations`, body, { timeout: 120000 }) as Promise<any>,
  getTaskStatus: (taskId: string) =>
    request.get(`${PG}/relay/v1/tasks/${encodeURIComponent(taskId)}`) as Promise<any>,
  cancelTask: (taskId: string) =>
    request.delete(`${PG}/relay/v1/tasks/${encodeURIComponent(taskId)}`) as Promise<any>,
  generateAudioBlob: async (body: Record<string, any>, endpoint: 'speech' | 'generations' = 'speech'): Promise<Blob> => {
    const token = readPGAuthToken();
    const resp = await fetch(`/api/v1${PG}/relay/v1/audio/${endpoint}`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
      },
      body: JSON.stringify(body),
    });
    if (!resp.ok) {
      const text = await resp.text().catch(() => '');
      throw new Error(extractPGErrorMessage(text, `音频生成失败 (${resp.status})`));
    }
    return resp.blob();
  },
  streamChat: async (
    body: Record<string, any>,
    signal: AbortSignal,
    onDelta: (delta: { content?: string; reasoning?: string; usage?: any }) => void,
  ) => {
    const token = readPGAuthToken();
    const resp = await fetch(`/api/v1${PG}/relay/v1/chat/completions`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
      },
      body: JSON.stringify({ ...body, stream: true }),
      signal,
    });
    if (!resp.ok) {
      const errText = await resp.text().catch(() => '');
      throw new Error(extractPGErrorMessage(errText, `对话请求失败 (${resp.status})`));
    }
    const reader = resp.body?.getReader();
    if (!reader) return;
    const decoder = new TextDecoder();
    let buffer = '';
    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      const lines = buffer.split(/\r?\n/);
      buffer = lines.pop() || '';
      for (const rawLine of lines) {
        const line = rawLine.trim();
        if (!line.startsWith('data:')) continue;
        const payload = line.slice(5).trim();
        if (!payload || payload === '[DONE]') continue;
        try {
          const parsed = JSON.parse(payload);
          const choice = parsed?.choices?.[0];
          const delta = choice?.delta || {};
          const reasoning = delta.reasoning_content || delta.reasoning || '';
          const content = delta.content || '';
          const usage = parsed?.usage;
          if (content || reasoning || usage) {
            onDelta({ content, reasoning, usage });
          }
        } catch {
          // ignore malformed SSE chunk
        }
      }
    }
  },
};

export function formatBytesMB(bytes: number): string {
  const mb = Math.max(0, bytes || 0) / (1024 * 1024);
  return mb < 10 ? mb.toFixed(1) : Math.round(mb).toString();
}
