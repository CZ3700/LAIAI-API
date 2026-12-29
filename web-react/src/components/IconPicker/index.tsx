import { useEffect, useState } from 'react';
import { Button, Empty, Input, Modal, Spin } from 'antd';
import { CloseOutlined, SearchOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { preferences } from '../../utils/preferences';
import request from '../../utils/request';
import ListPagination from '../ListPagination';
import { setLobeIconVersions, withLobeIconVersion } from '../SmartSvgIcon';
import './picker.css';

interface SiteIcon {
  id: number;
  name: string;
  title: string;
  file_path: string;
  updated_at?: string;
}
interface IconPickerProps {
  value?: string;
  onChange?: (icon: SiteIcon | null) => void;
  placeholder?: string;
  disabled?: boolean;
  id?: string;
}

const recentKey = 'tokensbyte_recent_icons';
const size = 20;
const iconName = /^[a-zA-Z0-9_-]{1,64}$/;
function recentIcons(): SiteIcon[] {
  try {
    const saved = JSON.parse(preferences.getItem(recentKey) ?? '[]');
    if (!Array.isArray(saved)) return [];
    return saved.filter(item => typeof item?.name === 'string' && iconName.test(item.name)).slice(0, 5);
  } catch { return []; }
}

function IconArt({ name }: { name: string }) {
  const [failed, setFailed] = useState('');
  const src = withLobeIconVersion(`/assets/icons/lobe/${encodeURIComponent(name)}.svg`);
  if (!iconName.test(name) || failed === src) return null;
  return <img width={26} height={26} alt="" src={src} onError={() => setFailed(src)} />;
}

export default function IconPicker({ value, onChange, placeholder, disabled, id }: IconPickerProps) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [recent, setRecent] = useState<SiteIcon[]>([]);
  const [query, setQuery] = useState('');
  const [page, setPage] = useState(1);
  const [reload, setReload] = useState(0);
  const [loading, setLoading] = useState(false);
  const [failed, setFailed] = useState(false);
  const [icons, setIcons] = useState<SiteIcon[]>([]);
  const [total, setTotal] = useState(0);
  const title = placeholder || t('models.select_model_icon');
  const q = query.trim();

  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    const { signal } = controller;
    setLoading(true);
    setFailed(false);
    const timer = setTimeout(async () => {
      try {
        const response = await request.get<unknown, { data: SiteIcon[]; total: number }>(
          '/plugins/site-icons/public', { params: { page, size, q }, signal, handleErrorInline: true },
        );
        if (signal.aborted) return;
        if (!Array.isArray(response.data)) throw new Error('Invalid icon list');
        const versions: Record<string, string> = {};
        for (const item of response.data) if (item.updated_at) versions[item.name] = item.updated_at;
        setLobeIconVersions(versions);
        setIcons(response.data);
        setTotal(response.total);
      } catch {
        if (!signal.aborted) setFailed(true);
      } finally {
        if (!signal.aborted) setLoading(false);
      }
    }, q ? 200 : 0);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [open, q, page, reload]);

  const choose = (icon: SiteIcon) => {
    // The server assigns the same numeric id to different icons across searches.
    const next = [icon, ...recent.filter(item => item.name !== icon.name)].slice(0, 5);
    preferences.setItem(recentKey, JSON.stringify(next));
    onChange?.(icon);
    setOpen(false);
  };
  const cell = (item: SiteIcon) => (
    <button type="button" key={item.name} className="icon-choice" title={item.title || item.name}
      aria-pressed={item.name === value} onClick={() => choose(item)}>
      <IconArt name={item.name} />
      <span>{item.name}</span>
    </button>
  );
  return (
    <>
      <div className="icon-field">
        <button type="button" id={id} disabled={disabled} aria-haspopup="dialog" onClick={() => {
          setPage(1);
          setQuery('');
          setRecent(recentIcons());
          setOpen(true);
        }}>
          {value && <IconArt name={value} />}
          <span>{value || title}</span>
        </button>
        {value && <button type="button" disabled={disabled} aria-label={t('common.clear')} onClick={() => onChange?.(null)}>
          <CloseOutlined />
        </button>}
      </div>
      <Modal title={title} width={590} centered open={open} onCancel={() => setOpen(false)} footer={null} destroyOnHidden>
        <div className="icon-picker">
          <Input prefix={<SearchOutlined />} placeholder={t('ui_shared.icon_search')} aria-label={t('ui_shared.icon_search')}
            allowClear value={query} onChange={event => { setQuery(event.target.value); setPage(1); }} />
          {!q && recent.length > 0 && page === 1 && <section>
            <h4>{t('ui_shared.icon_recent')}</h4>
            <div className="icon-options">{recent.map(cell)}</div>
          </section>}
          {loading ? <div className="icon-pending"><Spin /></div> : failed ? (
            <div role="alert">{t('common.request_failed')} <Button onClick={() => setReload(n => n + 1)}>{t('common.refresh')}</Button></div>
          ) : icons.length ? (
            <>
              <div className="icon-options">{icons.map(cell)}</div>
              <ListPagination simple hideOnSinglePage current={page} pageSize={size}
                total={total} showSizeChanger={false} showTotal={undefined} showQuickJumper={false} onChange={setPage} />
            </>
          ) : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('ui_shared.icon_empty')} />}
        </div>
      </Modal>
    </>
  );
}
