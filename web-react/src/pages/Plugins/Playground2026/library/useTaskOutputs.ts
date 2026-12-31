import { useEffect, useState } from 'react';
import { pgApi, type PGAsset } from '../services/pg2026Api';
import { loadTaskOutputs, type TaskArtifact } from '../services/mediaResults';

// Album and favorite actions still concern the original work. A secondary
// frame or alternate render only changes the preview and download target.
export function useTaskOutputs(asset: PGAsset) {
  const id = asset.status === 'done' && asset.media_type === 'video' && asset.source_type === 'work'
    ? asset.upstream_task_id : '';
  const [outputs, setOutputs] = useState<TaskArtifact[]>([]);
  const [ordinal, select] = useState(1);
  const [failed, setFailed] = useState(false);
  const [attempt, retry] = useState(0);

  useEffect(() => {
    if (!id) return;
    const controller = new AbortController();
    setFailed(false);
    void loadTaskOutputs(pgApi, id, asset.file_url, controller.signal).then(list => {
      if (!controller.signal.aborted) setOutputs(list);
    }).catch(error => {
      // A stored copy can outlive the original task.
      if (!controller.signal.aborted && error?.response?.status !== 404) setFailed(true);
    });
    return () => controller.abort();
  }, [id, asset.file_url, attempt]);

  const item = outputs.find(a => a.ordinal === ordinal);
  const alternate = item && (item.ordinal !== 1 || item.kind !== asset.media_type);
  const current: PGAsset = alternate ? {
    ...asset,
    file_name: 'laiai-' + asset.id + '-' + item.kind + '-' + item.ordinal,
    file_url: item.url, object_key: '',
    media_type: item.kind === 'cover' || item.kind === 'last_frame' ? 'image' : item.kind,
    file_size: item.byte_size || 0,
    duration_seconds: (item.duration_ms || 0) / 1000,
    width: 0, height: 0, aspect_ratio: '', resolution: item.resolution || '',
  } : asset;
  return { current, outputs, ordinal, select, failed, retry: () => retry(n => n + 1) };
}
