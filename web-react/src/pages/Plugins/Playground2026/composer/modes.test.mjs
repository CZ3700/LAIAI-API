import assert from 'node:assert/strict';
import test from 'node:test';
import { availableTools, filterModelsForHomeMode, prepareCreation, setSlotAssets } from './modes.ts';

const catalog = [
  ['image','gpt-image-1','/v1/images/generations'], ['image','edits','/v1/images/edits'],
  ['image','upscale','/api/v1/tools-sync/enhance-image'], ['audio','read','/v1/audio/speech'],
  ['audio','scribe','/v1/audio/transcriptions'], ['video','generic','/v1/video/generations'],
  ['video','seedance-2','/v1/video/generations'], ['audio','music','/v1/audio/generations'],
].map(([scheme_type, model_id, endpoint])=>({scheme_type, model_id, mid:model_id,endpoint}));
const image = { id:1, media_type:'image', file_url:'https://media.example.test/1.jpg' };
const last = { ...image, id:2 };
const movie = { id:3, media_type:'video', file_url:'https://media.example.test/source' };

test('home uses enabled tools and the correct endpoint for each operation',()=>{
  const ids = mode => filterModelsForHomeMode(catalog,mode).map(m=>m.mid);
  assert.deepEqual(ids('tts'),['read']);
  assert.deepEqual(ids('audio_gen'),['music']);
  assert.deepEqual(ids('image'),['gpt-image-1']);
  assert.deepEqual(ids('edit_image'),['gpt-image-1','edits']);
  assert.deepEqual(ids('video_extend'),['seedance-2']);
  assert.deepEqual(filterModelsForHomeMode([catalog[4]],'tts'),[]);
  assert.deepEqual(availableTools(catalog,[{id:'audio',enabled:false},{id:'image',enabled:true}]),
    [{id:'image',modes:['image']}]);
});

test('reference and frame modes are mutually exclusive and reject an orphan final frame',()=>{
  const first = setSlotAssets({refs:[image]},'first_frame',[image]);
  assert.deepEqual(first,{first_frame:[image]});
  assert.deepEqual(setSlotAssets(first,'refs',[last]),{refs:[last]});
  assert.deepEqual(setSlotAssets(first,'last_frame',[last]),{...first,last_frame:[last]});
  assert.equal(prepareCreation('video',catalog[6],'rain',{last_frame:[last]},{}).error,'frameRequired');
});

test('preserves model, settings and source through the selected one-shot handoff',()=>{
  const params = {duration:7,ratio:'16:9'};
  const result=prepareCreation('video',catalog[6],' rain ',{first_frame:[image],last_frame:[last]},params);
  assert.equal(result.view,'videos');
  assert.equal(result.payload.videoMode,'first_last_frame');
  assert.equal(result.payload.modelMid,'seedance-2');
  assert.equal(result.payload.prompt,'rain');
  assert.deepEqual(result.payload.paramValues,params);
  assert.equal(result.payload.autoSubmit,true);
  assert.equal(prepareCreation('edit_video',catalog[6],'rain',{},{}).error,'sourceRequired');
  assert.equal(prepareCreation('video_extend',catalog[6],'',{source_video:[movie]},params).payload.sourceAsset,movie);
  assert.equal(prepareCreation('audio_gen',catalog[7],'rain',{},{}).payload.audioSubMode,'generate');
  assert.equal(prepareCreation('tts',catalog[3],'rain',{},{} ,'voice').payload.voiceId,'voice');
  assert.equal(prepareCreation('image',catalog[0],'   ',{},{}).error,'needPrompt');
  assert.deepEqual(prepareCreation('edit_image',catalog[1],'blue',{source_image:[image]},{}).payload.referenceUrls,[image.file_url]);
  assert.equal(prepareCreation('image',catalog[0],'rain',{refs:[movie]},{}).error,'invalidReference');
});
