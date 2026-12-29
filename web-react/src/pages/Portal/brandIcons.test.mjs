import test from 'node:test';
import assert from 'node:assert/strict';
import { existsSync } from 'node:fs';
import { resolveBrandKey, catalogIconSource } from './brandIcons.ts';

test('Brand recognition uses the first named family, never a capability or part of another word', () => {
  for (const [name, key] of [
    ['Google veo3-video', 'gemini'], ['veo3.1-fast', 'gemini'], ['google/veo-3.1-generate', 'gemini'],
    ['Spark-lite', 'spark'], ['Kling Video', 'kling'], ['vidu-video', 'vidu'],
    ['OpenAI Sora Video', 'openai'], ['openai/o3-mini', 'openai'], ['o4-mini', 'openai'],
    ['o1', 'openai'], ['gpt4o', 'openai'], ['ark/seedance', 'doubao'],
    ['Seedance 2.0', 'seedance'], ['豆包', 'doubao'], ['modelark', 'doubao'],
    ['Qwen3-VL', 'qwen'], ['wan3.0-i2v', 'wan'], ['HappyWan-3.0', 'wan'],
    ['海螺视频', 'minimax'], ['MiniMax-tts-1', 'minimax'], ['智譜 GLM', 'glm'],
    ['DeepSeek-V3', 'deepseek'], ['Anthropic Claude', 'claude'], ['Moonshot AI', 'kimi'],
    ['Google Claude', 'gemini'], ['xAI/grok-video', 'grok'],
  ]) assert.equal(resolveBrandKey(name), key, name);
  for (const name of [
    'video', 'custom-video-reader', 'studio-quality', 'swan-song', 'marketplace', 'dark',
    'local-thinking', 'Metadata', 'audio', 'o30', 'foo1', 'foo3', 'o4studio', 'aliens', 'wander', '',
  ]) assert.equal(resolveBrandKey(name), '', name);
});

test('Icon inference uses shipped artwork and does not turn arbitrary model IDs into file paths', () => {
  for (const name of ['veo3.1-fast', 'spark-lite', 'Kling Video', 'Sora Video', 'o3-mini', 'GLM-4',
    'Wan3.0', 'Seedance', 'MiniMax', 'Gemini 2.5 Flash', '通义千问', '字节跳动', '腾讯云', 'Llama', '阿里巴巴']) {
    const src = catalogIconSource('', '', name);
    assert.ok(!src.endsWith('/default-model.svg'), name);
    assert.ok(existsSync(new URL('../../../public' + src, import.meta.url)), src);
  }
  assert.equal(catalogIconSource('', '', 'brand/foo-bar?text=video'), '/assets/icons/lobe/default-model.svg');
});

test('Catalog icon overrides survive a different inferred name, case-sensitive custom slugs and theme variants', () => {
  const version = src => src.endsWith('/SiteLogo.svg') ? src + '?v=9' : src;
  const provider = '/uploads/Brand-2.svg?raw=1';
  for (const src of ['https://assets.example/kling.png', provider, 'data:image/svg+xml,custom']) {
    assert.equal(catalogIconSource(src, 'openai', 'Google'), src);
  }
  assert.equal(catalogIconSource(' ', provider, 'Google'), provider);
  assert.equal(catalogIconSource('SiteLogo.svg', provider, 'Google', version), '/assets/icons/lobe/SiteLogo.svg?v=9');
  assert.equal(catalogIconSource('OpenAI', provider, 'Gemini'), '/assets/icons/lobe/openai.svg');
  assert.equal(catalogIconSource('', 'qwen', 'OpenAI'), '/assets/icons/lobe/qwen.svg');
});
