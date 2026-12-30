import type { AudioMode } from '../services/mediaPayload';
import type { PGAsset } from '../services/pg2026Api';

export interface HandoffPayload {
  homeMode?: string;
  prompt?: string;
  modelMid?: string;
  videoMode?: string;
  paramValues?: Record<string, any>;
  sourceAsset?: PGAsset;
  firstFrame?: PGAsset;
  lastFrame?: PGAsset;
  referenceAssets?: PGAsset[];
  referenceUrls?: string[];
  audioSubMode?: AudioMode;
  voiceId?: string;
  ratio?: string;
  resolution?: string;
  duration?: number;
  format?: string;
  skillId?: string;
  editImageUrl?: string;
  autoSubmit?: boolean;
  nonce: number;
}

// Keep prompts and media in the current studio session. Only an identifier
// travels in browser history, so going back cannot repeat a charged request.
export function createHandoff() {
  let sequence = 0;
  let pending: { path: string; payload: HandoffPayload } | null = null;
  return {
    prepare(path: string, data: Omit<HandoffPayload, 'nonce'>) {
      const nonce = ++sequence;
      pending = { path, payload: { ...data, nonce } };
      return { studioNonce: nonce };
    },
    consume(location: Pick<Location, 'pathname' | 'search'>, nonce: unknown) {
      // The editor and generator differ only by ?view=edit.
      if (pending?.path !== location.pathname + location.search || pending.payload.nonce !== nonce) return null;
      const { payload } = pending;
      pending = null;
      return payload;
    },
  };
}
