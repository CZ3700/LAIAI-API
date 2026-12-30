// Only modules read from the pinned Git tree by run.py. Execute the reference
// decoders and request builders without running a gateway or sending traffic.
import { readFileSync } from 'node:fs';
import { createHash } from 'node:crypto';

const { sources, vectors, png, enabled } = JSON.parse(readFileSync(0, 'utf8'));
// The two long-running operation plugins use the host's UTF-8 base64url
// helper to store the operation resource as a task identifier.
if (enabled) globalThis.utils = Object.freeze({
  base64URL: text => Buffer.from(text).toString('base64url'),
  base64URLDecode: encoded => Buffer.from(encoded, 'base64url').toString(),
});
const modules = {};
for (const [key, source] of Object.entries(sources)) {
  const mod = await import('data:text/javascript;base64,' + Buffer.from(source).toString('base64'));
  if (mod.meta.key !== key) throw new Error(key);
  modules[key] = mod;
}

function reference(v) {
  const { plugin, model, protocol, operation, variant, method } = v;
  const mod = modules[plugin];
  const declared = mod.meta.protocols.map(item => typeof item === 'string' ? { name: item } : item)
    .find(item => item.name === protocol);
  const hook = mod.protocols[protocol];
  if (!declared || !hook || declared.models && !declared.models.includes(model)) throw new Error(v.id);
  const record = { version: mod.meta.version, source: createHash('sha256').update(sources[plugin]).digest('hex') };
  if (protocol === 'openai_responses') {
    const task = { status: 'SUCCESS', progress: '100%', properties: { origin_model_name: model },
      data: plugin === 'sunoapi' ? { text: 'test-marker' } : {} };
    const ctx = { model, upstreamModel: model, artifacts: { video: { url: '/video/control' } } };
    const result = hook.renderFinal(ctx, task);
    const part = result.output[0].content[0];
    const events = hook.renderEvents(ctx, task);
    if (part.type !== 'output_text' || !part.text || !result.metadata.vendor || !events.done ||
        !events.events.some(event => event.type === 'output' && event.data === part.text))
      throw new Error('missing terminal render');
    if (enabled) record.render = result;
    record.vendor = result.metadata.vendor;
    if (part.text.includes('/video/control')) record.output = 'artifact';
    else if (part.text.includes('test-marker')) record.output = 'text';
    else if (part.text.includes('/v1/videos')) record.output = 'native_videos';
    else throw new Error('unknown final form');
  }
  if (protocol === 'openai_image') {
    const url = 'http://127.0.0.1/frame.png';
    const data = plugin === 'alibaba'
      ? { output: { choices: [{ message: { role: 'assistant', content: [{ image: url }] }, finish_reason: 'stop' }] } }
      : { data: [{ url }] };
    const result = hook.render({ model, operation }, { status: 'SUCCESS', data, created_at: 1700000000 });
    if (result.data.length !== 1 || result.data[0].url !== url) throw new Error('wrong image render');
    if (enabled) record.render = result;
    record.output = 'image_url';
  }
  if (method !== 'POST') return record;
  const value = { model, prompt: 'a sunset' };
  if (protocol === 'openai_responses') {
    if (!declared.supports.includes(variant)) throw new Error(v.id);
    value.input = value.prompt;
    delete value.prompt;
    if (variant !== 'sync') value[variant] = true;
  }
  const files = [];
  if (operation === 'edit') {
    if (variant === 'multipart') files.push({ ref: 'upload', field: 'image', filename: 'frame.png', mimeType: 'image/png' });
    else value.image = 'data:image/png;base64,' + png;
  }
  const fields = Object.fromEntries(Object.entries(value).map(([k, val]) => [k, [val]]));
  const body = variant === 'multipart' ? { kind: 'multipart', fields, files } : { kind: 'json', value };
  const intent = hook.decodeRequest({ body, model, upstreamModel: model, operation, stream: variant === 'stream' });
  if (intent.kind !== 'submit' || intent.model !== model || !intent.action) throw new Error(v.id);
  const baseUrl = 'http://127.0.0.1';
  const context = {
    ...intent, files, baseUrl, upstreamModel: model, apiKey: 'synthetic-auth',
    upstream: { kind: plugin === 'jimeng' ? 'new_api' : 'vendor' },
    channelOther: 'us-east5', auth: { projectId: 'lab-vertex' }, authHeader: 'Bearer synthetic-auth',
  };
  const descriptor = mod.buildSubmitRequest(context);
  if (descriptor.method !== 'POST' || !descriptor.url.startsWith(baseUrl + '/')) throw new Error(v.id);
  const wire = typeof descriptor.body === 'string' ? JSON.parse(descriptor.body) : descriptor.body;
  if (!wire || !JSON.stringify(wire).includes('a sunset')) throw new Error(v.id);
  const target = descriptor.url.slice(baseUrl.length);
  if (enabled && protocol !== 'openai_image') {
    const id = 'fixture123';
    let taskId = id;
    if (plugin === 'google' || plugin === 'vertex-ai') {
      const resource = target.replace(/^\/v1(beta)?\//, '').replace(/:predictLongRunning$/, '');
      taskId = utils.base64URL(resource + '/operations/' + id);
    }
    const query = mod.buildQueryRequest({ ...context, action: descriptor.action || intent.action, taskId });
    if (!query.url.startsWith(baseUrl + '/')) throw new Error('wrong query origin');
    record.query = query.method + ' ' + query.url.slice(baseUrl.length).replace(id, '@id');
  }
  return { ...record, action: descriptor.action, target, wire };
}

const result = {};
for (const v of vectors) {
  try { result[v.id] = reference(v); }
  catch (err) { console.error(v.id, err.message); process.exitCode = 1; }
}
process.stdout.write(JSON.stringify(result));
