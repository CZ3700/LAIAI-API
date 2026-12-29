import React from 'react';
import { Button, Spin, Empty, Typography } from 'antd';
import { ChevronsLeft } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import type { PaginationProps } from 'antd';
import ListPagination, { useListPager } from './ListPagination';

const { Text } = Typography;

interface MobileCardListProps<T> {
  dataSource: T[];
  loading?: boolean;
  renderCard: (item: T, index: number) => React.ReactNode;
  rowKey: string | ((item: T) => string | number);
  pagination?: false | PaginationProps;
  /** A controlled pager may receive a complete list or a server page. */
  paginationMode?: 'local' | 'remote';
  compact?: boolean;
  gap?: number;
}

function MobileCardList<T extends Record<string, any>>({
  dataSource,
  loading,
  renderCard,
  rowKey,
  pagination,
  paginationMode,
  compact,
  gap
}: MobileCardListProps<T>) {
  const { t } = useTranslation();
  const pager = pagination === false ? undefined : pagination;
  const controlled = pager?.current != null;
  const local = useListPager(pager?.pageSize);
  const requested = controlled ? pager.current! : local.page;
  const size = controlled ? (pager.pageSize ?? local.pageSize) : local.pageSize;
  const sliceLocally = pagination !== false && (paginationMode ? paginationMode === 'local' : !controlled);
  const current = sliceLocally ? Math.min(requested, Math.max(1, Math.ceil(dataSource.length / size))) : requested;

  const getKey = (item: T, index: number): string | number => {
    if (typeof rowKey === 'function') return rowKey(item);
    return item[rowKey] ?? index;
  };

  React.useEffect(() => {
    if (!sliceLocally || requested === current || loading) return;
    if (controlled) pager?.onChange?.(current, size);
    else local.setPage(current);
  }, [controlled, sliceLocally, loading, requested, current, size, pager?.onChange, local.setPage]);

  const displayData = sliceLocally
    ? dataSource.slice((current - 1) * size, current * size)
    : dataSource;

  const list = React.useRef<HTMLDivElement>(null);
  const requestedPage = React.useRef<number | null>(null);
  React.useLayoutEffect(() => {
    if (loading || requestedPage.current !== current) return;
    requestedPage.current = null;
    const element = list.current;
    if (!element || !element.getClientRects().length) return;
    // Only a user-initiated page change can move the viewport. Background
    // refreshes and filter changes should leave the current control in place.
    if (element.getBoundingClientRect().top < 64) {
      element.scrollIntoView({ block: 'start', behavior: 'instant' });
    }
    if (document.activeElement === document.body || element.contains(document.activeElement)) {
      element.focus({ preventScroll: true });
    }
  }, [current, loading]);

  const handlePageChange = (page: number, pageSize: number) => {
    if (page !== current) requestedPage.current = page;
    if (!controlled) local.onChange(page, pageSize);
    pager?.onChange?.(page, pageSize);
  };

  if (loading) {
    return (
      <div className="mobile-list-loading" aria-busy="true" style={{ minHeight: dataSource.length ? '75dvh' : undefined }}>
        <Spin size="large" />
      </div>
    );
  }

  if (!dataSource || dataSource.length === 0) {
    return (
      <Empty image={Empty.PRESENTED_IMAGE_SIMPLE}>
        {controlled && current > 1 && pager.onChange && (
          <Button disabled={pager.disabled} icon={<ChevronsLeft size={16} />} onClick={() => handlePageChange(1, size)}>
            {t('common.back')} · 1
          </Button>
        )}
      </Empty>
    );
  }

  return (
    <div className="mobile-list-results" ref={list} tabIndex={-1}>
      <div style={{ display: 'flex', flexDirection: 'column', gap: gap !== undefined ? gap : (compact ? 6 : 10) }}>
        {displayData.map((item, index) => (
          <div key={getKey(item, index)}>
            {renderCard(item, index)}
          </div>
        ))}
      </div>
      {pagination !== false && dataSource.length > 0 && (
        <div className="mobile-list-pager">
          <ListPagination
            size="small"
            showLessItems
            showQuickJumper={false}
            showSizeChanger={false}
            {...pager}
            current={current}
            pageSize={size}
            total={pager?.total ?? dataSource.length}
            onChange={handlePageChange}
          />
        </div>
      )}
    </div>
  );
}

// ---- Reusable building blocks for card content ----

export const CardRow: React.FC<{ label: string; children: React.ReactNode; style?: React.CSSProperties; compact?: boolean }> = ({ label, children, style, compact }) => (
  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'baseline', padding: compact ? '3px 0' : '5px 0', ...style }}>
    <Text type="secondary" style={{ fontSize: compact ? 12 : 13, flexShrink: 0, maxWidth: '44%', overflowWrap: 'anywhere', marginInlineEnd: 12 }}>{label}</Text>
    <div style={{ textAlign: 'end', fontVariantNumeric: 'tabular-nums', minWidth: 0, overflowWrap: 'anywhere', fontSize: compact ? 12 : 13 }}>{children}</div>
  </div>
);

export const CardActions: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  return (
    <div className="mobile-card-actions" style={{
      borderTop: '1px solid var(--ui-line)',
      flexWrap: 'wrap',
      marginTop: 8,
      paddingTop: 8,
      display: 'flex',
      justifyContent: 'flex-end',
      gap: 8
    }}>
      {children}
    </div>
  );
};

export const MobileCard: React.FC<{
  title: React.ReactNode;
  extra?: React.ReactNode;
  children: React.ReactNode;
  compact?: boolean;
  style?: React.CSSProperties;
}> = ({ title, extra, children, compact, style }) => {
  return (
    <div style={{
      background: 'var(--ui-panel)',
      overflowWrap: 'anywhere',
      border: '1px solid var(--ui-line)',
      borderRadius: compact ? 8 : 12,
      padding: compact ? '10px 12px' : '14px 16px',
      ...style
    }}>
      <div className="mobile-list-heading" style={{ paddingBottom: compact ? 6 : 10 }}>
        <div style={{ fontWeight: 600, fontSize: compact ? 14 : 15, color: 'var(--ui-ink)', flex: '1 1 8rem', minWidth: 0 }}>{title}</div>
        {extra && <div style={{ maxWidth: '100%' }}>{extra}</div>}
      </div>
      {children}
    </div>
  );
};

export default MobileCardList;
