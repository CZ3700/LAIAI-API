import { remoteAudio, type RemoteOutput } from './audioGeneration';
import type { AxiosRequestConfig } from 'axios';
import http from '../../../../utils/request';
import { currentRequestToken } from '../../../../store/auth';
import { isRelayContentUrl, mediaError, playableAsset, streamCompletion, taskArtifacts, wasCanceled, type ChatDelta } from './mediaResults';
import type { PlaygroundModel } from '../../components/scheme/types';
import type { Grant, Scheme, StudioConfig } from '../admin/settings';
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
  catalog_unavailable?: boolean;
  schemes: any[];
  user_nav_modules: UserNavModule[];
  prompt_presets: PGPromptPreset[];
  storage_configured: boolean;
  prompt_optimize_enabled?: boolean;
  error_mappings?: PGErrorMapping[];
  default_quota_mb?: number;
}

export function translatePGError(raw: string, mappings?: PGErrorMapping[]): string {
  return mediaError(raw, '', mappings);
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

function playableList<T extends { data: PGAsset[] }>(result: T): T {
  if (!Array.isArray(result?.data)) throw new Error();
  return { ...result, data: result.data.map(playableAsset) };
}

const PG = '/playground-2026';

// Use the shared API base, in-memory session guard and 401 handling. Each
// studio operation presents its own local error, including transient polling.
const request = {
  get: (url: string, options?: AxiosRequestConfig) => http.get<unknown, any>(url, { handleErrorInline: true, ...options }),
  post: (url: string, data?: unknown, options?: AxiosRequestConfig) => http.post<unknown, any>(url, data, { handleErrorInline: true, ...options }),
  put: (url: string, data?: unknown, options?: AxiosRequestConfig) => http.put<unknown, any>(url, data, { handleErrorInline: true, ...options }),
  patch: (url: string, data?: unknown, options?: AxiosRequestConfig) => http.patch<unknown, any>(url, data, { handleErrorInline: true, ...options }),
  delete: (url: string, options?: AxiosRequestConfig) => http.delete<unknown, any>(url, { handleErrorInline: true, ...options }),
};

function checkSession(token: string | null, signal?: AbortSignal) {
  signal?.throwIfAborted();
  if (currentRequestToken() !== token) throw new DOMException('Session changed', 'AbortError');
}

async function decodeRelayError(error: any): Promise<never> {
  const body = error?.response?.data;
  if (!(body instanceof Blob) && !(body instanceof ReadableStream)) throw error;
  const text = await new Response(body).text().catch(() => '');
  let parsed;
  try { parsed = JSON.parse(text); } catch { parsed = text; }
  throw new Error(mediaError(parsed, ''));
}

export const pgApi = {
  getPublicConfig: (signal?: AbortSignal) => request.get(`${PG}/public-config`, { signal }) as Promise<PGPublicConfig>,

  getPrefs: (signal?: AbortSignal) => request.get(`${PG}/prefs`, { signal }) as Promise<{ prefs: PGUserPrefs }>,
  putPrefs: (prefs: PGUserPrefs, signal?: AbortSignal) => request.put(`${PG}/prefs`, { prefs }, { signal }) as Promise<{ prefs: PGUserPrefs }>,

  getModelConfig: (mid: string, signal?: AbortSignal) =>
    request.get(`${PG}/model-configs/${encodeURIComponent(mid)}`, { signal }) as Promise<{
      model_mid: string;
      param_values: Record<string, any>;
      is_locked: number;
    }>,
  putModelConfig: (mid: string, paramValues: Record<string, any>, isLocked = 1, signal?: AbortSignal) =>
    request.put(`${PG}/model-configs/${encodeURIComponent(mid)}`, {
      param_values: paramValues,
      is_locked: isLocked,
    }, { signal }),
  deleteModelConfig: (mid: string, signal?: AbortSignal) =>
    request.delete(`${PG}/model-configs/${encodeURIComponent(mid)}`, { signal }),

  getStorageStats: (signal?: AbortSignal) => request.get(`${PG}/storage-stats`, { signal }) as Promise<PGStorageStats>,

  listAssets: (params: {
    source?: 'all' | 'work' | 'upload' | 'favorites';
    album_id?: number;
    asset_id?: number;
    status?: PGAssetStatus;
    media_type?: PGMediaType;
    q?: string;
    sort?: 'recent' | 'oldest' | 'name';
    page?: number;
    per_page?: number;
  }, signal?: AbortSignal) =>
    request.get(`${PG}/assets`, { params, signal }).then(playableList) as Promise<{
      data: PGAsset[];
      total: number;
      page: number;
      per_page: number;
    }>,

  createAssetRecord: (payload: Omit<Partial<PGAsset>, 'param_values'> & { param_values?: any }, signal?: AbortSignal) =>
    request.post(`${PG}/assets/records`, payload, { signal }) as Promise<PGAsset>,

  patchAssetRecord: (id: number, payload: Record<string, any>, signal?: AbortSignal) =>
    request.patch(`${PG}/assets/records/${id}`, payload, { signal }) as Promise<PGAsset>,

  resolveImages: (images: { asset_id?: number; url?: string }[], signal: AbortSignal) =>
    request.post(`${PG}/assets/resolve-images`, { images }, { signal }) as Promise<{ data: string[] }>,

  deleteAsset: (id: number) => request.delete(`${PG}/assets/${id}`),
  batchDeleteAssets: (ids: number[]) => request.post(`${PG}/assets/batch-delete`, { ids }) as Promise<{ deleted: number }>,
  toggleFavorite: (id: number) =>
    request.post(`${PG}/assets/${id}/favorite`) as Promise<{ is_favorite: boolean; album_id: number }>,

  persistAsset: (payload: { asset_id?: number; source_url: string; media_type?: PGMediaType; file_name?: string }, signal?: AbortSignal) =>
    request.post(`${PG}/assets/persist`, payload, { signal }) as Promise<{
      persisted: boolean;
      file_url: string;
      object_key?: string;
      file_size?: number;
      reason?: string;
    }>,

  // Only a failed PUT may fall back to multipart. A failed confirmation
  // must not re-upload the file or create a second record.
  uploadFile: async (file: File, mediaType?: PGMediaType, signal?: AbortSignal): Promise<PGAsset> => {
    const token = currentRequestToken();
    const inferred = mediaType || (file.type.startsWith('video/') ? 'video' : file.type.startsWith('audio/') ? 'audio' : 'image');
    const info = {
      file_name: file.name,
      content_type: file.type || 'application/octet-stream',
      file_size: file.size,
      media_type: inferred,
    };
    const presign = await request.post(`${PG}/assets/presign`, info, { signal });
    checkSession(token, signal);
    if (!presign.upload_url || !presign.object_key) throw new Error();
    try {
      const result = await fetch(presign.upload_url, {
        method: 'PUT',
        headers: presign.headers || {},
        body: file,
        signal,
      });
      if (!result.ok) throw new Error();
    } catch (error) {
      checkSession(token, signal);
      if (wasCanceled(error) || file.size > 50 * 1024 * 1024) throw error;
      const data = new FormData();
      data.append('file', file);
      data.append('media_type', inferred);
      return request.post(`${PG}/assets/upload`, data, { signal });
    }
    checkSession(token, signal);
    return request.post(`${PG}/assets/confirm`, { ...info, object_key: presign.object_key }, { signal });
  },

  listAlbums: (signal?: AbortSignal) => request.get(`${PG}/albums`, { signal }) as Promise<{ data: PGAlbum[] }>,
  createAlbum: (name: string) => request.post(`${PG}/albums`, { name }) as Promise<PGAlbum>,
  patchAlbum: (id: number, payload: { name?: string; sort_order?: number }) =>
    request.patch(`${PG}/albums/${id}`, payload) as Promise<PGAlbum>,
  deleteAlbum: (id: number) => request.delete(`${PG}/albums/${id}`),
  addAlbumItems: (id: number, assetIds: number[]) =>
    request.post(`${PG}/albums/${id}/items`, { asset_ids: assetIds }) as Promise<{ added: number }>,
  removeAlbumItem: (id: number, assetId: number) =>
    request.delete(`${PG}/albums/${id}/items/${assetId}`),

  listConversations: (signal?: AbortSignal) => request.get(`${PG}/conversations`, { signal }) as Promise<{ data: PGConversation[] }>,
  createConversation: (payload: { title?: string; model_mid?: string; skill_id?: string }, signal?: AbortSignal) =>
    request.post(`${PG}/conversations`, payload, { signal }) as Promise<PGConversation>,
  getConversation: (id: string, signal?: AbortSignal) =>
    request.get(`${PG}/conversations/${encodeURIComponent(id)}`, { signal }) as Promise<{
      conversation: PGConversation;
      messages: PGMessage[];
    }>,
  patchConversation: (id: string, payload: { title?: string; model_mid?: string; skill_id?: string }, signal?: AbortSignal) =>
    request.patch(`${PG}/conversations/${encodeURIComponent(id)}`, payload, { signal }) as Promise<PGConversation>,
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
    signal?: AbortSignal,
  ) => request.post(`${PG}/conversations/${encodeURIComponent(id)}/messages`, payload, { signal }) as Promise<PGMessage>,

  // M2: Skills & Prompt Optimize
  listSkillCategories: (signal?: AbortSignal) => request.get(`${PG}/skill-categories`, { signal }) as Promise<{ data: PGSkillCategory[] }>,
  listSkills: (params?: { source?: 'all' | 'official' | 'user'; category?: string; q?: string }, signal?: AbortSignal) =>
    request.get(`${PG}/skills`, { params, signal }) as Promise<{ data: PGSkill[] }>,
  createSkill: (payload: { name: string; description?: string; body_md: string; applies_to: string[]; trigger_words?: string[]; enabled?: number }) =>
    request.post(`${PG}/skills`, payload) as Promise<PGSkill>,
  updateSkill: (id: string, payload: Partial<{ name: string; description: string; body_md: string; applies_to: string[]; trigger_words: string[]; enabled: number }>) =>
    request.patch(`${PG}/skills/${encodeURIComponent(id)}`, payload) as Promise<PGSkill>,
  deleteSkill: (id: string) => request.delete(`${PG}/skills/${encodeURIComponent(id)}`),
  optimizePrompt: (payload: { prompt: string; modality: 'image' | 'video' | 'audio'; model_id?: string }, signal?: AbortSignal) =>
    request.post(`${PG}/prompt-optimize`, payload, { signal, timeout: 60000 }) as Promise<{ optimized_prompt: string; model: string }>,

  // M2: Image Editor & AI Super Video Enhance relay endpoints
  enhanceImage: (body: Record<string, any>, signal?: AbortSignal) =>
    request.post(`${PG}/relay/api/v1/tools-sync/enhance-image`, body, { signal, timeout: 180000 }) as Promise<any>,
  removeImageBackground: (body: Record<string, any>, signal?: AbortSignal) =>
    request.post(`${PG}/relay/api/v1/tools-sync/remove-image-background`, body, { signal, timeout: 180000 }) as Promise<any>,
  createVideoEnhanceTask: (body: Record<string, any>, variant: 'default' | 'fast' | 'generative' = 'default', signal?: AbortSignal) => {
    const suffix = variant === 'fast' ? '-fast' : variant === 'generative' ? '-generative' : '';
    return request.post(`${PG}/relay/api/v1/tools/enhance-video${suffix}`, body, { signal, timeout: 120000 }) as Promise<any>;
  },

  // M2: Admin configuration center
  getAdminConfig: () => request.get('/admin/playground-2026/config') as Promise<StudioConfig>,
  saveAdminConfig: (payload: Partial<StudioConfig>) => request.put('/admin/playground-2026/config', payload) as Promise<{ saved: boolean }>,
  listSchemes: () => request.get('/admin/playground-2026/schemes') as Promise<{ data: Scheme[] }>,
  listSpaceGrants: () => request.get('/admin/playground-2026/space-grants') as Promise<{ data: Grant[] }>,
  updateScheme: (id: string, scheme: Scheme) =>
    request.put(`/admin/playground-2026/schemes/${encodeURIComponent(id)}`, scheme) as Promise<{ scheme: Scheme; data: Scheme[] }>,
  seedOfficialSchemes: (reset = false) =>
    request.post('/admin/playground-2026/schemes/seed-official', { reset }) as Promise<{ seeded_count: number; data: Scheme[] }>,
  saveScheme: (scheme: Scheme) =>
    request.post('/admin/playground-2026/schemes', scheme) as Promise<{ scheme: Scheme; data: Scheme[] }>,
  deleteScheme: (id: string) =>
    request.delete(`/admin/playground-2026/schemes/${encodeURIComponent(id)}`) as Promise<{ deleted: boolean; data: Scheme[] }>,
  upsertSpaceGrant: (payload: { user_id?: number; user_query?: string; quota_mb: number; remark?: string }) =>
    request.post('/admin/playground-2026/space-grants', payload) as Promise<{ saved: boolean; data: Grant[] }>,
  deleteSpaceGrant: (userId: number) =>
    request.delete(`/admin/playground-2026/space-grants/${userId}`),

  // M3: Workflows CRUD & linked assets
  listWorkflows: (params?: { q?: string; pinned?: number; page?: number; per_page?: number }, signal?: AbortSignal) =>
    request.get(`${PG}/workflows`, { params, signal }) as Promise<{ data: PGWorkflow[]; total: number; page: number; per_page: number }>,
  createWorkflow: (payload: { name?: string; description?: string; cover_url?: string; canvas_data?: WFCanvasData | string }) =>
    request.post(`${PG}/workflows`, payload) as Promise<PGWorkflow>,
  getWorkflow: (id: number, signal?: AbortSignal) =>
    request.get(`${PG}/workflows/${id}`, { signal }) as Promise<{ workflow: PGWorkflow; assets: PGAsset[] }>,
  updateWorkflow: (
    id: number,
    payload: Partial<{ name: string; description: string; cover_url: string; canvas_data: WFCanvasData | string; is_pinned: number }>,
  ) => request.patch(`${PG}/workflows/${id}`, payload) as Promise<PGWorkflow>,
  duplicateWorkflow: (id: number) =>
    request.post(`${PG}/workflows/${id}/duplicate`) as Promise<PGWorkflow>,
  deleteWorkflow: (id: number) =>
    request.delete(`${PG}/workflows/${id}`) as Promise<{ deleted: boolean; id: number }>,
  listWorkflowAssets: (id: number, signal?: AbortSignal) =>
    request.get(`${PG}/workflows/${id}/assets`, { signal }).then(playableList) as Promise<{ data: PGAsset[] }>,
  attachWorkflowAssets: (id: number, assetIds: number[], signal?: AbortSignal) =>
    request.post(`${PG}/workflows/${id}/assets`, { asset_ids: assetIds }, { signal }) as Promise<{ attached: number }>,
  detachWorkflowAsset: (id: number, assetId: number) =>
    request.delete(`${PG}/workflows/${id}/assets/${assetId}`) as Promise<{ detached: boolean }>,

  // Zero-plaintext session-authenticated relay proxy calls
  generateImages: (body: Record<string, any>, signal?: AbortSignal) =>
    request.post(`${PG}/relay/v1/images/generations`, body, { signal, timeout: 180000 }) as Promise<any>,
  editImages: (formData: FormData | Record<string, unknown>, signal?: AbortSignal) =>
    request.post(`${PG}/relay/v1/images/edits`, formData, {
      signal,
      timeout: 180000,
    }) as Promise<any>,
  createVideoTask: (body: Record<string, any>, signal?: AbortSignal) =>
    request.post(`${PG}/relay/v1/video/generations`, body, { signal, timeout: 120000 }) as Promise<any>,
  getTaskStatus: (taskId: string, signal?: AbortSignal) =>
    request.get(`${PG}/relay/v1/tasks/${encodeURIComponent(taskId)}`, { signal }) as Promise<any>,
  cancelTask: (taskId: string, signal?: AbortSignal) =>
    request.delete(`${PG}/relay/v1/tasks/${encodeURIComponent(taskId)}`, { signal }) as Promise<any>,
  listTaskArtifacts: (taskId: string, signal?: AbortSignal) =>
    request.get(`${PG}/relay/v1/tasks/${encodeURIComponent(taskId)}/artifacts`, { signal }).then(data => taskArtifacts(data, taskId)),
  getMediaBlob: async (url: string, signal?: AbortSignal): Promise<Blob> => {
    if (!isRelayContentUrl(url)) throw new Error();
    return request.get(`${PG}/relay${url}`, { signal, responseType: 'blob' }).catch(decodeRelayError);
  },
  transcribeAudio: (form: FormData, signal?: AbortSignal) =>
    request.post(`${PG}/relay/v1/audio/transcriptions`, form, { signal, timeout: 180000 }) as Promise<{ text: string }>,
  generateAudio: async (
    body: Record<string, any>,
    endpoint: 'speech' | 'generations' = 'speech',
    signal?: AbortSignal,
  ): Promise<Blob | RemoteOutput[]> => {
    const audio: Blob = await request.post(`${PG}/relay/v1/audio/${endpoint}`, body, {
      headers: { Accept: 'audio/*' },
      signal, timeout: endpoint === 'generations' ? 720000 : 180000, responseType: 'blob',
    }).catch(decodeRelayError);
    if (audio.type.includes('json')) {
      // Even with audio/*, requests with multiple outputs return a manifest.
      const body = await audio.text().then(JSON.parse).catch(() => null);
      const outputs = remoteAudio(body);
      if (!body?.error && outputs.length) return outputs;
      throw new Error(mediaError(body, ''));
    }
    if (!audio.size || /^(text|image|video)\//.test(audio.type)) throw new Error();
    return audio;
  },
  streamChat: async (
    body: Record<string, any>,
    signal: AbortSignal,
    onDelta: (delta: ChatDelta) => void,
  ) => {
    const token = currentRequestToken();
    const stream = await request.post(`${PG}/relay/v1/chat/completions`, { ...body, stream: true }, {
      adapter: 'fetch', responseType: 'stream', signal, timeout: 0,
    }).catch(decodeRelayError);
    await streamCompletion(stream, delta => {
      checkSession(token, signal);
      onDelta(delta);
    });
    checkSession(token, signal);
  },
};

export function formatBytesMB(bytes: number): string {
  const mb = Math.max(0, bytes || 0) / (1024 * 1024);
  return mb < 10 ? mb.toFixed(1) : Math.round(mb).toString();
}
