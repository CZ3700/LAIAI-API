import { useCallback, useEffect, useRef, useState, type Key } from 'react';
import request from '../utils/request';

export type LogDetailFields = {
  request_content?: string | null;
  response_content?: string | null;
  post_response?: string | null;
  upstream_req_content?: string | null;
  billing_detail?: string | null;
  upstream_request_id?: string | null;
  plugin_tag?: string | null;
};

export type LogDetailKey = string | number;

export type LogDetailLoaderOptions = {
  keyFn?: (record: any) => LogDetailKey;
  urlFn?: (record: any) => string;
};

/** 列表展开详情：缓存/去重；刷新清空后对仍展开行自动重拉 detail。 */
export function useLogDetailLoader(rowIds: LogDetailKey[], detailBasePath = '/logs', options?: LogDetailLoaderOptions) {
  const [detailCache, setDetailCache] = useState<Record<string, LogDetailFields>>({});
  const [detailLoadingIds, setDetailLoadingIds] = useState<Record<string, boolean>>({});
  const [expandedRowKeys, setExpandedRowKeys] = useState<Key[]>([]);

  const keyFnRef = useRef(options?.keyFn);
  keyFnRef.current = options?.keyFn;
  const urlFnRef = useRef(options?.urlFn);
  urlFnRef.current = options?.urlFn;
  const urlMapRef = useRef<Record<string, string>>({});

  const cacheRef = useRef(detailCache);
  cacheRef.current = detailCache;
  const inflightRef = useRef(new Set<string>());
  const generationRef = useRef(0);

  const loadLogDetail = useCallback(async (id: LogDetailKey, overrideUrl?: string): Promise<LogDetailFields | null> => {
    const k = String(id);
    if (cacheRef.current[k]) return cacheRef.current[k];
    if (inflightRef.current.has(k)) return null;
    const generation = generationRef.current;
    inflightRef.current.add(k);
    setDetailLoadingIds((prev) => ({ ...prev, [k]: true }));
    try {
      const targetUrl = overrideUrl || urlMapRef.current[k] || `${detailBasePath}/${id}/detail`;
      const detail = (await request.get(targetUrl)) as LogDetailFields;
      if (generation !== generationRef.current) return null;
      const mapped: LogDetailFields = {
        request_content: detail.request_content ?? null,
        response_content: detail.response_content ?? null,
        post_response: detail.post_response ?? null,
        upstream_req_content: detail.upstream_req_content ?? null,
        billing_detail: detail.billing_detail ?? null,
        upstream_request_id: detail.upstream_request_id ?? null,
        plugin_tag: detail.plugin_tag ?? null,
      };
      cacheRef.current = { ...cacheRef.current, [k]: mapped };
      setDetailCache((prev) => ({ ...prev, [k]: mapped }));
      return mapped;
    } catch (e) {
      console.error(e);
      return null;
    } finally {
      inflightRef.current.delete(k);
      if (generation === generationRef.current) {
        setDetailLoadingIds((prev) => {
          const next = { ...prev };
          delete next[k];
          return next;
        });
      }
    }
  }, [detailBasePath]);

  const resetDetailCache = useCallback(() => {
    generationRef.current += 1;
    cacheRef.current = {};
    inflightRef.current.clear();
    setDetailCache({});
    setDetailLoadingIds({});
  }, []);

  const handleExpand = useCallback(
    (expanded: boolean, record: any) => {
      const rawKey = keyFnRef.current ? keyFnRef.current(record) : record.id;
      const k = String(rawKey);
      const url = urlFnRef.current ? urlFnRef.current(record) : undefined;
      if (url) {
        urlMapRef.current[k] = url;
      }
      setExpandedRowKeys((keys) =>
        expanded
          ? Array.from(new Set([...keys, rawKey]))
          : keys.filter((item) => String(item) !== k),
      );
      if (expanded) void loadLogDetail(rawKey, url);
    },
    [loadLogDetail],
  );

  useEffect(() => {
    const idSet = new Set(rowIds.map(String));
    setExpandedRowKeys((prev) => {
      const next = prev.filter((k) => idSet.has(String(k)));
      return next.length === prev.length ? prev : next;
    });
  }, [rowIds]);

  useEffect(() => {
    const idSet = new Set(rowIds.map(String));
    for (const key of expandedRowKeys) {
      const k = String(key);
      if (!idSet.has(k)) continue;
      if (cacheRef.current[k] || inflightRef.current.has(k)) continue;
      void loadLogDetail(k);
    }
  }, [expandedRowKeys, rowIds, loadLogDetail]);

  return {
    detailCache,
    detailLoadingIds,
    expandedRowKeys,
    loadLogDetail,
    handleExpand,
    resetDetailCache,
  };
}
