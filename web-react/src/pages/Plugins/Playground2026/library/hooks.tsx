import { App, Button, Empty, Spin } from 'antd';
import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAsset, type PGMediaType } from '../services/pg2026Api';
import { mediaError } from '../services/mediaResults';
import { mergePage, uploadType, type LibraryPage } from './libraryModel';
import './library.css';

export function useAction() {
  const { t } = useTranslation('studio');
  const { message } = App.useApp();
  const { errorMappings } = usePlayground2026();
  const lock = useRef(false);
  const [busy, setBusy] = useState(false);
  const run = async (action: () => Promise<void>) => {
    if (lock.current) return;
    lock.current = true;
    setBusy(true);
    try {
      await action();
    } catch (error) {
      message.error(mediaError(error, t('library.actionFailed'), errorMappings));
    } finally {
      lock.current = false;
      setBusy(false);
    }
  };
  return { busy, run };
}

export function useLibraryPage<T extends { id: number }>(
  loader: (page: number, signal: AbortSignal) => Promise<LibraryPage<T>>,
  active = true,
) {
  const [rows, setRows] = useState({ items: [] as T[], hasMore: false, total: 0 });
  const [page, setPage] = useState(1);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const pending = useRef<AbortController | null>(null);
  const previous = useRef<T[]>([]);
  const load = useCallback(async (requested: number) => {
    pending.current?.abort();
    const controller = new AbortController();
    pending.current = controller;
    setLoading(true);
    setFailed(false);
    setPage(requested);
    if (requested === 1) {
      previous.current = [];
      setRows({ items: [], hasMore: false, total: 0 });
    }
    try {
      const result = await loader(requested, controller.signal);
      if (controller.signal.aborted) return;
      const next = mergePage(previous.current, result);
      previous.current = next.items;
      setRows(next);
    } catch {
      if (!controller.signal.aborted) setFailed(true);
    } finally {
      if (!controller.signal.aborted) setLoading(false);
    }
  }, [loader]);

  useEffect(() => {
    if (!active) return;
    setRows({ items: [], hasMore: false, total: 0 });
    setLoading(true);
    setFailed(false);
    const timer = window.setTimeout(() => void load(1), 160);
    return () => {
      window.clearTimeout(timer);
      pending.current?.abort();
    };
  }, [load, active]);

  return {
    ...rows, loading, failed,
    reload: () => load(1),
    next: useCallback(() => {
      if (!loading && (failed || rows.hasMore)) void load(failed ? page : page + 1);
    }, [rows.hasMore, page, load, loading, failed]),
  };
}

interface PageEndProps {
  loading: boolean;
  failed: boolean;
  hasMore: boolean;
  empty: boolean;
  next: () => void;
}

export function PageEnd({ loading, failed, hasMore, empty, next }: PageEndProps) {
  const { t } = useTranslation('studio');
  const anchor = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!anchor.current || !hasMore || loading || failed || !window.IntersectionObserver) return;
    const observer = new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) next();
    }, { rootMargin: '140px' });
    observer.observe(anchor.current);
    return () => observer.disconnect();
  }, [hasMore, loading, failed, next]);
  if (!(loading || failed || empty || hasMore)) return null;
  return (
    <div className="pg26-lib-end" ref={anchor} role="status">
      {loading ? <Spin /> : failed ? (
        <>
          <span>{t('library.loadFailed')}</span>
          <Button onClick={next}>{t('library.retry')}</Button>
        </>
      ) : hasMore ? <Button onClick={next}>{t('library.loadMore')}</Button>
        : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('library.noResults')} />}
    </div>
  );
}

export function useUploads(
  filter: PGMediaType | 'all',
  onDone: (assets: PGAsset[]) => void,
  remaining?: number,
) {
  const { t } = useTranslation('studio');
  const { message } = App.useApp();
  const { storageConfigured, errorMappings, refreshStorageStats, bumpAssetsVersion } = usePlayground2026();
  const inFlight = useRef<AbortController | null>(null);
  const [progress, setProgress] = useState('');
  useEffect(() => () => inFlight.current?.abort(), []);

  const upload = async (files: File[]) => {
    if (!storageConfigured || inFlight.current) return;
    if (remaining !== undefined && files.length > remaining) {
      message.warning(t('library.maxUpload', { number: remaining }));
      return;
    }
    if (files.some(f => !uploadType(f, filter))) {
      message.warning(t('library.invalidFile'));
      return;
    }
    const controller = new AbortController();
    inFlight.current = controller;
    const created: PGAsset[] = [];
    // Serial uploads keep quota checks current, and maintain the user's frame order.
    try {
      for (const file of files) {
        setProgress(`${created.length + 1} / ${files.length}`);
        const item = await pgApi.uploadFile(file, uploadType(file, filter), controller.signal);
        if (!item?.id || !item.file_url || item.status !== 'done') throw new Error(t('library.uploadFailed'));
        created.push(item);
      }
    } catch (error) {
      if (!controller.signal.aborted) message.error(mediaError(error, t('library.uploadFailed'), errorMappings));
    } finally {
      inFlight.current = null;
      setProgress('');
      if (created.length) {
        void refreshStorageStats();
        bumpAssetsVersion();
        if (!controller.signal.aborted) onDone(created);
      }
    }
  };

  return {
    progress,
    storageConfigured,
    uploadProps: {
      disabled: !!progress || !storageConfigured,
      accept: filter === 'all' ? 'image/*,video/*,audio/*' : filter + '/*',
      showUploadList: false,
      beforeUpload: (file: File, files: File[]) => {
        if (file === files[0]) void upload(files);
        return false;
      },
    },
  };
}
