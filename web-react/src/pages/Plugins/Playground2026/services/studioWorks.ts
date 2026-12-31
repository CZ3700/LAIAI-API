import { pgApi, type PGAsset } from './pg2026Api';
import { persistOutput, submitVideoTask, type PendingVideo } from './taskSettlement';
import { inlineImageBlob } from './mediaResults';

type RecordInput = Parameters<typeof pgApi.createAssetRecord>[0];

export async function storeGeneratedFile(file: File, metadata: RecordInput, signal: AbortSignal) {
  signal.throwIfAborted();
  const asset = await pgApi.uploadFile(file, metadata.media_type, signal);
  return pgApi.patchAssetRecord(asset.id, { ...metadata, source_type: 'work', status: 'done' }, signal);
}

export async function storeImage(url: string, metadata: RecordInput, storage: boolean, signal: AbortSignal) {
  if (url.startsWith('data:')) {
    if (!storage) return null;
    // A base64 image can exceed the control plane body limit. Send it as
    // binary through the same storage and quota flow as an upload.
    signal.throwIfAborted();
    const blob = inlineImageBlob(url);
    return storeGeneratedFile(new File([blob], metadata.file_name || 'image.png', { type: blob.type }), metadata, signal);
  }
  return storeRemoteMedia(url, { ...metadata, media_type: 'image' }, storage, signal);
}

export async function storeRemoteMedia(
  url: string, metadata: RecordInput & { media_type: PGAsset['media_type'] }, storage: boolean, signal: AbortSignal,
) {
  const asset = await pgApi.createAssetRecord({ ...metadata, source_type: 'work', file_url: url, status: 'done' }, signal);
  if (!storage) return asset;
  return (await persistOutput(pgApi, asset, url, signal)).asset ?? asset;
}

export async function submitVideo(
  request: () => Promise<unknown>,
  metadata: RecordInput,
  signal: AbortSignal,
  register: (asset: PendingVideo) => void,
  fallback: string,
  storageConfigured = false,
) {
  return submitVideoTask(pgApi, request, metadata, signal, register, fallback, storageConfigured);
}
