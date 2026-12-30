import { useEffect, useState } from 'react';
import { pgApi } from '../services/pg2026Api';
import { isRelayContentUrl, safeMediaUrl } from '../services/mediaResults';

// Protected files are fetched once a preview is opened. Abort stale transfers
// and release the previous object URL on selection changes and unmount.
export function useMediaSource(url = '') {
  const [attempt, setAttempt] = useState(0);
  const [source, setSource] = useState({ url: '', attempt: 0, value: '' });
  const relay = isRelayContentUrl(url);
  useEffect(() => {
    if (!relay) return;
    const controller = new AbortController();
    let value = '';
    setSource({ url: '', attempt, value });
    void pgApi.getMediaBlob(url, controller.signal).then(blob => {
      if (controller.signal.aborted) return;
      value = URL.createObjectURL(blob);
      setSource({ url, attempt, value });
    }).catch(() => {
      if (!controller.signal.aborted) setSource({ url, attempt, value: '' });
    });
    return () => {
      controller.abort();
      if (value) URL.revokeObjectURL(value);
    };
  }, [relay, url, attempt]);
  const pending = relay && (source.url !== url || source.attempt !== attempt);
  const src = relay ? pending ? '' : source.value : safeMediaUrl(url);
  return { src, pending, failed: relay && !pending && !src, retry: () => setAttempt(n => n + 1) };
}

export function useMediaUrl(url = ''): string {
  return useMediaSource(url).src;
}
