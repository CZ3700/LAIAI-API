import assert from 'node:assert/strict';
import test from 'node:test';
import { modelModalities } from './modelModalities.ts';
import { featureKindFromTypeName } from '../components/scheme/modelFeatures.ts';

const check = (model, inputs, outputs) => assert.deepEqual(modelModalities(model), { inputs, outputs });

test('Defaults are directional only for known categories', () => {
  for (const type_name of ['聊天', 'Chat', 'LLM', '文本', 'テキスト', 'Văn bản']) {
    check({ type_name }, ['text'], ['text']);
    assert.equal(featureKindFromTypeName(type_name), 'chat');
  }
  check({ type_name: '自定义', type_name_en: 'Embedding' }, ['text'], ['vector']);
  check({ type_name: '图像生成' }, ['text'], ['image']);
  check({ type_name_en: 'Video' }, [], ['video']);
  check({ type_name: '音频', type_name_en: 'Audio' }, [], []);
  check({ type_name: '封装', billing: { billing_rule: 'per_second' } }, [], []);
  check({ type_name: '其他', billing: { billing_type: 'tokens', billing_rule: 'standard' } }, [], []);
});

test('Chat understanding extends text input, without inventing media output', () => {
  const model = Object.freeze({
    type_name: '对话',
    feature_keys: Object.freeze(['understand-file', 'understand-audio', '理解图片']),
    feature_attributes: '["理解视频","理解文件","图片理解","输出-文字输出"]',
  });
  check(model, ['text', 'image', 'video', 'audio', 'file'], ['text']);
  check({ type_name: '视频', feature_keys: ['understand-video'] }, ['text', 'video'], ['text']);
  check({ type_name: '聊天', feature_keys: ['输入-语音输入', '输出-文字输出'] }, ['audio'], ['text']);
  check({ type_name: '对话', feature_attributes: ['多模态', '深度思考'] }, ['text'], ['text']);
});

test('Concrete image operations override generic text-to-image and unrelated pricing', () => {
  check({ type_name: '图片', feature_keys: ['upscale-image'] }, ['image'], ['image']);
  check({ feature_attributes: '图文生图, 蒙版, 坐标框' }, ['text', 'image'], ['image']);
  check({ feature_keys: ['create-image', 'edit-image'] }, ['text', 'image'], ['image']);
  check({ type_name: '封装', feature_attributes: ['图像背景移除'], billing: { billing_rule: 'video_resolution' } }, ['image'], ['image']);
});

test('Video references do not identify an input port without additional evidence', () => {
  check({ type_name: '视频', feature_keys: ['reference-i2v'] }, [], ['video']);
  check({ feature_attributes: '["全能参考生视频","有声视频"]' }, [], ['video']);
  check({ type_name: '视频', feature_keys: ['starting-frame', 'image-to-video'] }, ['image'], ['video']);
  check({ feature_attributes: ['视频参考', '图生视频', '文生视频', '编辑视频'] }, ['text', 'image', 'video'], ['video']);
  check({ type_name: '视频', feature_keys: ['extend'] }, ['video'], ['video']);
  check({ type_name: '封装', feature_attributes: '视频字幕擦除' }, ['video'], ['video']);
});

test('Speech recognition, speech generation and vector extraction differ', () => {
  check({ type_name: '语音', feature_keys: ['speech'] }, ['text'], ['audio']);
  check({ type_name: '语音识别', billing: { billing_rule: 'characters' } }, ['audio'], ['text']);
  check({ type_name: '音频', feature_attributes: ['语音识别', '语音合成'] }, ['text', 'audio'], ['text', 'audio']);
  check({ type_name_en: 'Speech', feature_keys: ['audio-gen'] }, [], ['audio']);
  check({ type_name_en: 'Speech', feature_keys: ['input_text', 'audio-gen'] }, ['text'], ['audio']);
  check({ type_name: '向量', feature_keys: ['input_image', '多模态向量'] }, ['image'], ['vector']);
  check({ type_name: '排序', feature_attributes: ['文本重排'] }, ['text'], []);
});

test('Pricing fills only the supported directions, never the reference inputs', () => {
  check({ billing: { billing_rule: 'characters' } }, ['text'], ['audio']);
  check({ billing: { billing_rule: 'per_image' } }, ['text'], ['image']);
  check({ billing: { billing_rule: 'seedance2.0' } }, [], ['video']);
  check({ billing: { billing_rule: 'video_seconds_ref' } }, [], ['video']);
  check({ billing: { billing_rule: 'volc_audio_gen' } }, [], ['audio']);
  check({ type_name: '聊天', billing: { billing_rule: 'video_resolution' } }, ['text'], ['text']);
});

test('Malformed metadata, unrelated names and sibling variants cannot add modalities', () => {
  check({ feature_attributes: '["图生视频", bad', billing: null }, [], []);
  check({ feature_attributes: '[false, null, {}, " 文生图 "]' }, ['text'], ['image']);
  check({ type_name: '视频理解测试', feature_keys: ['not-a-text-to-video', 'multimodal'] }, [], []);
  check({ variants: [{ feature_keys: ['speech'] }] }, [], []);
});
