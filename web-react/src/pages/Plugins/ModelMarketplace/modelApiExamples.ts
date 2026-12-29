import { modelCategory, modelFeatureKeys } from './modelModalities.ts';
import { mediaArticles } from '../DocsApi/mediaGuides.ts';
import type { Client } from '../../Portal/requests';

export type ApiModel = {
  model_id: string;
  type_name?: string;
  type_name_en?: string;
  feature_keys?: string[];
  feature_attributes?: string | string[];
  provider_name?: string;
  provider_name_en?: string;
};

type ExampleText = { greeting: string; scene: string; input?: string; voice?: string };
type ApiExample = {
  name: string;
  path: string;
  articles: string[];
  payload?: Record<string, unknown>;
  auth?: 'x-api-key' | 'x-goog-api-key';
  audio?: boolean;
  transcription?: boolean;
  poll?: string;
};

// Data-plane routes in core/internal/server/server.go. Classification IDs vary
// by site. Never turn an unknown, edit-only or reference-only model into a chat.
export function apiExamples(item: ApiModel, text: ExampleText): ApiExample[] {
  const model = item.model_id;
  const custom = text.input?.trim() ? text.input : undefined;
  const greeting = custom ?? text.greeting;
  const scene = custom ?? text.scene;
  const types = [item.type_name, item.type_name_en].map(value => value?.trim().toLowerCase());
  const category = modelCategory(item);
  const is = (...labels: string[]) => labels.some(label => types.includes(label));
  const features = modelFeatureKeys(item);
  const has = (...keys: string[]) => keys.some(key => features.includes(key));
  const discover = (articles = ['models', 'site-api-models', 'balance-models', 'endpoints', 'auth-guide', 'auth']): ApiExample[] => [{
    name: 'Models', path: '/v1/models', articles,
  }];
  if (!model?.trim()) return discover();
  if (category === 'image') {
    const articles = mediaArticles('images', model);
    if (features.length && !has('文生图', '文生圖', 'text-to-image', 'create-image', '创建图片', '建立圖片')) return discover(articles);
    return [{
      name: 'Images', path: '/v1/images/generations', articles,
      payload: { model, prompt: scene },
    }];
  }
  if (category === 'video') {
    const articles = mediaArticles('video', model);
    if (features.length && !has('文生视频', '文生影片', '文生視頻', 'text-to-video')) return discover(articles);
    return [{
      name: 'Video', path: '/v1/video/generations', articles,
      payload: { model, prompt: scene }, poll: '/v1/video/generations/{id}',
    }];
  }
  if (category === 'embedding') {
    return [{
      name: 'Embeddings', path: '/v1/embeddings', articles: ['embeddings', 'endpoints'],
      payload: { model, input: scene },
    }];
  }
  if (is('rerank', 'reranking', '排序', '重排', '重排序')) {
    return [{
      name: 'Rerank', path: '/v1/rerank', articles: ['rerank', 'endpoints'],
      payload: { model, query: scene, documents: [text.greeting, text.scene] },
    }];
  }
  const audio: ApiExample[] = [];
  const audioCategory = is('音频', '音頻', '语音', '語音', 'audio', 'speech');
  if (is('tts', 'text-to-speech', '语音合成', '語音合成') ||
    (audioCategory && has('speech', 'tts', 'text-to-speech', 'speech-synthesis', '语音合成', '語音合成', '文本转语音'))) {
    audio.push({
      name: 'Speech', path: '/v1/audio/speech', articles: ['text-to-speech', 'endpoints'], audio: true,
      payload: { model, input: greeting, voice: text.voice?.trim() || '<VOICE_ID>', response_format: 'mp3' },
    });
  }
  const recognition = ['stt', 'asr', 'speech-to-text', 'speech-recognition', '语音识别', '語音識別', '语音转文字', '語音轉文字', '语音转写', '語音轉寫'];
  if (is(...recognition) || (audioCategory && has(...recognition))) {
    audio.push({
      name: 'Transcription', path: '/v1/audio/transcriptions', articles: ['speech-to-text', 'endpoints'],
      payload: { model }, transcription: true,
    });
  }
  if (audio.length) return audio;
  if (category !== 'chat') return discover();

  const messages = [{ role: 'user', content: greeting }];
  const options: ApiExample[] = [{
    name: 'OpenAI', path: '/v1/chat/completions', articles: ['chat-completions', 'chat', 'endpoints'],
    payload: { model, messages },
  }];
  const providers = [item.provider_name_en, item.provider_name].map(name => name?.trim().toLowerCase());
  if (providers.includes('anthropic') || /^claude[-.]/i.test(model)) {
    options.push({
      name: 'Anthropic', path: '/v1/messages', auth: 'x-api-key',
      articles: ['anthropic-claude', 'chat-anthropic', 'endpoints'],
      payload: { model, max_tokens: 1024, messages },
    });
  }
  // Gemini embeds the ID in the URL. Alias IDs containing separators should
  // stay in the JSON body of the OpenAI-compatible example.
  if (/^gemini-[a-z0-9._-]+$/i.test(model)) {
    options.push({
      name: 'Gemini', path: '/v1beta/models/' + model + ':generateContent', auth: 'x-goog-api-key',
      articles: ['google-gemini', 'endpoints'],
      payload: { contents: [{ role: 'user', parts: [{ text: greeting }] }] },
    });
  }
  return options;
}

function shellQuote(value: string) {
  return "'" + value.replaceAll("'", "'\"'\"'") + "'";
}

// Let the client set the multipart boundary, including for model IDs with punctuation.
function transcriptionCode(client: Client, url: string, model: string) {
  const json = JSON.stringify;
  if (client === 'Python') {
    return [
      'import os',
      'import requests',
      '',
      'key = os.environ["LAIAI_API_KEY"]',
      'with open("audio.mp3", "rb") as audio:',
      '  response = requests.post(',
      '    ' + json(url) + ',',
      '    headers={"Authorization": f"Bearer {key}"},',
      '    data={"model": ' + json(model) + '},',
      '    files={"file": ("audio.mp3", audio, "audio/mpeg")},',
      '    timeout=120,',
      '  )',
      'response.raise_for_status()',
      'print(response.json())',
    ].join('\n');
  }
  if (client === 'JavaScript') {
    return [
      'import { readFile } from "node:fs/promises";',
      '',
      'const key = process.env.LAIAI_API_KEY;',
      'const form = new FormData();',
      'form.append("model", ' + json(model) + ');',
      'const file = new Blob([await readFile("audio.mp3")], { type: "audio/mpeg" });',
      'form.append("file", file, "audio.mp3");',
      'const response = await fetch(' + json(url) + ', {',
      '  method: "POST",',
      '  headers: { Authorization: "Bearer " + key },',
      '  body: form,',
      '});',
      'if (!response.ok) throw new Error(await response.text());',
      'console.log(await response.json());',
    ].join('\n');
  }
  return [
    'curl -fsS -X POST ' + shellQuote(url),
    '  -H "Authorization: Bearer $LAIAI_API_KEY"',
    '  --form-string ' + shellQuote('model=' + model),
    "  -F 'file=@audio.mp3'",
  ].join(' ' + String.fromCharCode(92) + '\n');
}

export function formatApiCode(client: Client, origin: string, example: ApiExample) {
  const { payload, auth, audio } = example;
  const url = origin + example.path;
  if (example.transcription && payload) return transcriptionCode(client, url, String(payload.model));
  const header = auth ?? 'Authorization';
  const prefix = auth ? '' : 'Bearer ';
  const method = payload ? 'POST' : 'GET';
  const json = JSON.stringify;
  const headers: Record<string, string> = {};
  if (auth === 'x-api-key') headers['anthropic-version'] = '2023-06-01';
  if (payload) headers['Content-Type'] = 'application/json';
  const extra = Object.entries(headers);
  // These examples only use JSON strings, arrays, objects and integers, which
  // are valid literals both in Python and in JavaScript.
  const fields = Object.entries(payload ?? {}).map(([key, value]) => '    ' + json(key) + ': ' + json(value));
  if (client === 'Python') {
    return [
      'import os',
      'import requests',
      ...(audio ? ['from pathlib import Path'] : []),
      '',
      'key = os.environ["LAIAI_API_KEY"]',
      'response = requests.' + method.toLowerCase() + '(',
      '  ' + json(url) + ',',
      '  headers={',
      '    "' + header + '": f"' + prefix + '{key}",',
      ...extra.map(([key, value]) => '    ' + json(key) + ': ' + json(value) + ','),
      '  },',
      ...(payload ? ['  json={', fields.join(',\n'), '  },'] : []),
      '  timeout=120,',
      ')',
      'response.raise_for_status()',
      audio ? 'Path("speech.mp3").write_bytes(response.content)' : 'print(response.json())',
    ].join('\n');
  }
  if (client === 'JavaScript') {
    return [
      ...(audio ? ['import { writeFile } from "node:fs/promises";', ''] : []),
      'const key = process.env.LAIAI_API_KEY;',
      'const response = await fetch(' + json(url) + ', {',
      '  method: "' + method + '",',
      '  headers: {',
      '    "' + header + '": ' + (prefix ? json(prefix) + ' + ' : '') + 'key,',
      ...extra.map(([key, value]) => '    ' + json(key) + ': ' + json(value) + ','),
      '  },',
      ...(payload ? ['  body: JSON.stringify({', fields.join(',\n'), '  }),'] : []),
      '});',
      'if (!response.ok) throw new Error(await response.text());',
      audio
        ? 'await writeFile("speech.mp3", new Uint8Array(await response.arrayBuffer()));'
        : 'console.log(await response.json());',
    ].join('\n');
  }
  return [
    'curl -fsS -X ' + method + ' ' + shellQuote(url),
    '  -H "' + header + ': ' + prefix + '$LAIAI_API_KEY"',
    ...extra.map(([key, value]) => '  -H "' + key + ': ' + value + '"'),
    ...(audio ? ['  -o speech.mp3'] : []),
    ...(payload ? ['  -d ' + shellQuote('{\n' + fields.join(',\n') + '\n  }')] : []),
  ].join(' ' + String.fromCharCode(92) + '\n');
}
