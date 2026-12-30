import assert from 'node:assert/strict';
import test from 'node:test';
import * as model from './libraryModel.ts';

test('selection survives tab changes and uploads, obeys single and multiple limits', () => {
  const previous = new Map([[1, { id: 1 }]]);
  const next = model.addSelection(previous, [{id: 2}, {id: 3}], true, 2);
  assert.deepEqual([...next.keys()], [1, 2]);
  assert.deepEqual([...previous.keys()], [1]);
  assert.deepEqual([...model.addSelection(previous, [{id: 4}], false, 9).keys()], [4]);
  assert.equal(model.addSelection(new Map(), [{id:5}], true, 0).size, 0);
});

test('paging merges duplicate ids using fresh server data and server page counts', () => {
  const next = model.mergePage([{id:1}, {id:2, old:true}], {data:[{id:2}, {id:3}], page:2, per_page:2, total:4});
  assert.deepEqual(next.items, [{id:1}, {id:2}, {id:3}]);
  assert.equal(next.hasMore, false);
  assert.equal(model.mergePage([{id:1}], {data:[{id:3}], page:1, per_page:1, total:5}).items[0].id, 3);
  assert.throws(() => model.mergePage([], {data:null}));
});

test('parses Go skill fields, excludes disabled and unrelated skills from chat', () => {
  assert.deepEqual(model.skillValues('["chat",null,4,"image","chat"]'), ['chat','image']);
  assert.deepEqual(model.skillValues('bad json'), []);
  assert.deepEqual(model.triggerWords('雪，雪 , sky、sky  , '), ['雪','sky']);
  const skill = {enabled:1, applies_to:'["chat"]'};
  assert(model.usableSkill(skill));
  assert(!model.usableSkill({...skill, enabled:0}));
  assert(!model.usableSkill({...skill, applies_to:'["video"]'}));
});

test('rejects file type mismatch before contacting the storage API', () => {
  assert.equal(model.uploadType({ type:'video/mp4', size:20 }, 'all'), 'video');
  assert.equal(model.uploadType({ type:'image/png', size:10 }, 'video'), undefined);
  assert.equal(model.uploadType({ type:'image/png', size:0 }, 'image'), undefined);
  assert.equal(model.uploadType({ type:'text/plain', size:1 }, 'all'), undefined);
});
