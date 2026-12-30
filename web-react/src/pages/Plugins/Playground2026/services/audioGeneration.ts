import type { PlaygroundModel } from '../../components/scheme/types';
import type { PGAsset } from './pg2026Api';
import { audioMode, schemeValues } from './mediaPayload.ts';
import { safeMediaUrl } from './mediaResults.ts';

type Params = Record<string, any>;

export function seedAudioMode(model?: PlaygroundModel) {
  if (!model || audioMode(model) !== 'generate') return undefined;
  if (model.scheme_id !== 'doubao_audio_1' && !/doubao.*audio|seed-audio/i.test(model.model_id)) return undefined;
  // The 1.0 and 1.5 families share a scheme. Only 1.5 accepts references.
  return /audio[-_.]?1[.-]0(?:\D|$)/i.test(model.model_id) ? 'legacy' : 'reference';
}

export function audioRequest(
  model: PlaygroundModel, values: Params, prompt: string, voice?: string, refs: PGAsset[] = [],
) {
  const body: Params = { ...schemeValues(model, values), model: model.model_id, input: prompt };
  const seed = seedAudioMode(model);
  if (seed) {
    // These sliders are signed adjustments. The compatible "speed" field
    // instead denotes a multiplier and would silently drop negative values.
    for (const [from, to] of [['speed', 'speech_rate'], ['volume', 'loudness_rate'], ['pitch', 'pitch_rate']]) {
      if (body[from] !== undefined) {
        body[to] = body[from];
        delete body[from];
      }
    }
  }
  if (voice && seed !== 'legacy') body.voice = voice;
  if (audioMode(model) === 'generate' && refs.length && seed !== 'legacy') {
    body.references = refs.map(a => ({ [a.media_type + '_url']: a.file_url }));
  }
  return body;
}

export interface RemoteOutput {
  type: 'audio' | 'video';
  url: string;
}

export function remoteAudio(response: unknown) {
  const body = response as { url?: unknown; content?: { audios?: { url?: unknown }[]; video_url?: unknown } } | null;
  const outputs: RemoteOutput[] = [];
  const add = (type: RemoteOutput['type'], raw: unknown) => {
    const url = safeMediaUrl(raw);
    if (/^https:\/\//i.test(url) && !outputs.some(item => item.url === url)) outputs.push({ type, url });
  };
  if (Array.isArray(body?.content?.audios)) {
    for (const item of body.content.audios) add('audio', item?.url);
  }
  add('video', body?.content?.video_url);
  if (!outputs.length) add('audio', body?.url);
  return outputs;
}

export function audioFiles(result: Blob, payload: Params) {
  const format = payload.response_format || 'mp3';
  const base = 'audio-' + Date.now();
  const file = new File([result], base + '.' + (format === 'ogg_opus' ? 'ogg' : format), {
    type: result.type || 'audio/' + format,
  });
  if (format !== 'pcm') return { file, preview: file };

  // Browsers require a header to decode the relay's signed 16-bit PCM.
  // Keep the raw download and wrap the same bytes for playback and storage.
  const rate = Number(payload.sample_rate) || 24000;
  const channels = Number(payload.channels) === 2 ? 2 : 1;
  const header = new Uint8Array(44);
  const view = new DataView(header.buffer);
  header.set(new TextEncoder().encode('RIFF....WAVEfmt '));
  view.setUint32(4, 36 + result.size, true);
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true);
  view.setUint16(22, channels, true);
  view.setUint32(24, rate, true);
  view.setUint32(28, rate * channels * 2, true);
  view.setUint16(32, channels * 2, true);
  view.setUint16(34, 16, true);
  header.set(new TextEncoder().encode('data'), 36);
  view.setUint32(40, result.size, true);
  return { file, preview: new File([header, result], base + '.wav', { type: 'audio/wav' }) };
}
