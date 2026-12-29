import { test } from 'node:test';
import assert from 'node:assert/strict';
import { applyProtocol, forwardPayload, nextRuleName, routingIssue, updateRewrite, rewriteList } from './forwardConfig.ts';

const flat = { name:'  Test A ',rule_type:' openai ',category:'聊天',is_active: false,sort_order:0, extra:'ui-only' };

test('raw configuration pasted after opening the editor keeps its routing fields', () => {
  const raw = { fast_response:true, poll_path:'/v1/tasks/${task_id}', path_accept:['/v1/custom'], image_options:true, step:32 };
  const result = forwardPayload(flat, raw);
  assert.deepEqual(JSON.parse(result.config_json), raw);
  assert.deepEqual(Object.keys(result).sort(), ['name','rule_type','category','is_active','sort_order','description','config_json'].sort());
  assert.equal(result.name, 'Test A');
  assert.equal(result.rule_type, 'openai');
  assert.equal(result.is_active, 0);
  assert.equal(result.description, '');
});
test('a duplicate gets the next free name with the localized suffix', () => {
  assert.equal(nextRuleName('A (Copy 2)', ['A','A (Copy)','A (Copy 2)'], 'Copy'), 'A (Copy 3)');
  assert.equal(nextRuleName('T (v1)', ['T (v1)'], '副本'), 'T (v1) (副本)');
});
test('visual path edits preserve extensions and remove only the requested mapping', () => {
  const config = { path_rewrite: { old:'/a', new:'/b', note:'v1' }, step:18, poll_path:'/status/{task_id}' };
  const next = updateRewrite(config, 0, { new:'/a2' });
  assert.deepEqual(rewriteList(next), [{ old:'/a', new:'/a2', note:'v1' }]);
  assert.equal(config.path_rewrite.new, '/b');
  const extra = updateRewrite(next, 1, { old:'/c', new:'/d' });
  assert.deepEqual(rewriteList(extra), [{ old:'/a', new:'/a2', note:'v1' }, { old:'/c', new:'/d' }]);
  assert.equal(extra.path_rewrite, undefined);
  assert.deepEqual(updateRewrite(updateRewrite(extra, 0), 0), {step:18, poll_path:'/status/{task_id}'});
});

test('a speech protocol preset replaces protocol data without deleting extension fields', () => {
  const next = applyProtocol({ target_type:'x', poll_path:'/poll', path_rewrite:{old:'/a',new:'/b'},
    path_passthrough:['/b'], custom:1 }, {path_rewrites:[{old:'/speech',new:'/tts'}],auth_type:'bearer'});
  assert.deepEqual(next, {path_rewrites:[{old:'/speech',new:'/tts'}],auth_type:'bearer',poll_path:'/poll',custom:1});
});

test('invalid field errors identify the JSON parameter', () => {
  assert.equal(routingIssue({poll_path:'/job/{task_id}', path_accept:['/v1/test'],auth_type:'Volcengine_TTS'}), undefined);
  assert.equal(routingIssue({poll_path:'https://example.com/poll'}), 'poll_path');
  assert.equal(routingIssue({path_rewrites:[{old:'/x', new:'https://example.com/tasks'}]}),'path_rewrites');
  assert.equal(routingIssue({path_accept:'/a'}),'path_accept');
  assert.equal(routingIssue({path_rewrite: {old:'', new:''}}),'path_rewrite');
  assert.equal(routingIssue({auth_type:'unknown'}),'auth_type');
});
