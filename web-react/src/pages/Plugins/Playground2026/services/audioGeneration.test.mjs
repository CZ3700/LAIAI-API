import { test } from 'node:test';
import assert from 'node:assert/strict';
import { audioRequest, audioFiles, remoteAudio, seedAudioMode } from './audioGeneration.ts';

test('generation knobs use relay units, while speech and other providers keep their own parameters', () => {
  const params = ['speed', 'volume', 'pitch', 'sample_rate'].map(key => ({ key, type: 'number' }));
  const model = { scheme_id: 'doubao_audio_1', model_id: 'seed-audio-1-5', endpoint: '/v1/audio/generations', params };
  const values = { speed: -20, volume: 0, pitch: 3, sample_rate: 44100 };
  const reference = { media_type: 'audio', file_url: 'https://example.test/intro' };
  assert.deepEqual(audioRequest(model, values, 'Tide', 'voice', [reference]), {
    model: model.model_id, input: 'Tide', speech_rate: -20, loudness_rate: 0, pitch_rate: 3, sample_rate: 44100,
    voice: 'voice', references: [{ audio_url: reference.file_url }],
  });
  assert.equal(seedAudioMode({ ...model, model_id: 'doubao-seed-audio-1-0-261001' }), 'legacy');
  const speech = { ...model, scheme_id: 'doubao_tts_2', endpoint: '/v1/audio/speech' };
  assert.equal(audioRequest(speech, values, 'hello').speed, -20);
  assert.equal(audioRequest({ ...model, scheme_id: 'qwen_audio_gen', model_id: 'qwen-audio-gen' }, values, 'hello').pitch, 3);
});

test('multiple generated files are kept in provider order, excluding duplicates and unsupported links', () => {
  const url = 'https://media.example.test/sample.wav';
  const video_url = 'https://media.example.test/clip.mp4';
  const audios = [{ url }, { url }, { url: 'javascript:play()' }, { url: 'blob:https://media.example.test/id' }];
  assert.deepEqual(remoteAudio({ content: { audios, video_url } }), [{ type: 'audio', url }, { type: 'video', url: video_url }]);
  assert.deepEqual(remoteAudio({ url }), [{ type: 'audio', url }]);
  assert.deepEqual(remoteAudio({ error: { message: 'invalid' } }), []);
});

test('PCM download remains byte exact, playback uses a lossless, rate-aware WAV header', async () => {
  const pcm = new Blob([new Uint8Array([1,2,3,4,5,6,7,8])], { type: 'audio/pcm' });
  const { file, preview } = audioFiles(pcm, { response_format: 'pcm', sample_rate: 48000, channels: 2 });
  assert.equal(file.size, 8);
  assert.equal(preview.type, 'audio/wav');
  const bytes = new DataView(await preview.arrayBuffer());
  assert.equal(bytes.getUint32(4, true), 44);
  assert.equal(bytes.getUint16(22, true), 2);
  assert.equal(bytes.getUint32(24, true), 48000);
  assert.equal(bytes.getUint32(28, true), 192000);
  assert.equal(bytes.getUint32(40, true), 8);
  assert.deepEqual(await preview.slice(44).arrayBuffer(), await pcm.arrayBuffer());
  const wav = audioFiles(new Blob(['example'], { type: 'audio/wav' }), { response_format: 'wav' });
  assert.equal(wav.file, wav.preview);
});
