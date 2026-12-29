import { useEffect, useLayoutEffect, useRef, useState, type ComponentProps, type CSSProperties } from 'react';
import {
  Alert, Button, Card, Form, Grid, Input, InputNumber, Modal, Popconfirm, Space,
  Switch, Table, Tag, Typography, message,
} from 'antd';
import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons';
import type { AxiosRequestConfig } from 'axios';
import { useTranslation } from 'react-i18next';
import ReactQuill from 'react-quill-new';
import 'react-quill-new/dist/quill.snow.css';
import './Marketing.css';
import { FieldError, marketingError } from './MarketingFeedback';
import request from '../../../utils/request';
import MobileCardList from '../../../components/MobileCardList';
import { listPagination } from '../../../components/ListPagination';
import { SKIP_ERR } from '../../../utils/apiErr';
import type { Announcement } from '../../../types';
import { formatApiDateTime } from '../../../utils/timedisplay';
import { announcementPayload, type AnnouncementForm } from '../adminRuntime';

const quiet = SKIP_ERR as AxiosRequestConfig;

function InlineSortCell({ value, onSave, disabled }: {
  value: number; onSave: (value: number) => void; disabled: boolean;
}) {
  const { t } = useTranslation();
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState<number | null>(value);
  if (!editing) {
    return (
      <Button type="text" size="small" icon={<EditOutlined />}
        disabled={disabled} title={t('ui_marketing.edit_order')} aria-label={t('ui_marketing.edit_order')}
        onClick={() => { setDraft(value); setEditing(true); }}>
        {value}
      </Button>
    );
  }
  return (
    <InputNumber
      aria-label={t('ui_marketing.order')} autoFocus size="small" min={-999999} max={99999999} precision={0}
      value={draft} onChange={setDraft} style={{ width: 86 }}
      onPressEnter={(e) => e.currentTarget.blur()}
      onKeyDown={(e) => { if (e.key === 'Escape') setEditing(false); }}
      onBlur={() => {
        setEditing(false);
        if (draft !== null && draft !== value) onSave(draft);
      }}
    />
  );
}

// Quill creates its own controls. Relabel them in place so changing the
// language keeps the editor instance, draft, selection and undo history.
function NoticeEditor(props: ComponentProps<typeof ReactQuill>) {
  const { t } = useTranslation();
  const host = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const labels: Record<string, string> = {
      '.ql-editor': t('ui_marketing.notice_content'),
      '.ql-header .ql-picker-label': t('ui_marketing.text_style'),
      '.ql-header .ql-picker-item:not([data-value])': t('ui_marketing.normal_text'),
      '.ql-header .ql-picker-item[data-value="1"]': t('ui_marketing.heading', { level: 1 }),
      '.ql-header .ql-picker-item[data-value="2"]': t('ui_marketing.heading', { level: 2 }),
      '.ql-header .ql-picker-item[data-value="3"]': t('ui_marketing.heading', { level: 3 }),
      'button.ql-bold': t('ui_marketing.bold'),
      'button.ql-italic': t('ui_marketing.italic'),
      'button.ql-underline': t('ui_marketing.underline'),
      'button.ql-link': t('ui_marketing.link'),
      'button.ql-list[value="ordered"]': t('ui_marketing.number_list'),
      'button.ql-list[value="bullet"]': t('ui_marketing.bullet_list'),
      'button.ql-clean': t('ui_marketing.clear_formatting'),
      '.ql-tooltip input': t('ui_marketing.enter_link'),
    };
    for (const [selector, label] of Object.entries(labels)) {
      const control = host.current?.querySelector(selector);
      control?.setAttribute('aria-label', label);
      if (control?.tagName === 'BUTTON') control.setAttribute('title', label);
    }
  }, [t]);
  const captions = {
    '--notice-normal': JSON.stringify(t('ui_marketing.normal_text')),
    '--notice-h1': JSON.stringify(t('ui_marketing.heading', { level: 1 })),
    '--notice-h2': JSON.stringify(t('ui_marketing.heading', { level: 2 })),
    '--notice-h3': JSON.stringify(t('ui_marketing.heading', { level: 3 })),
    '--notice-link': JSON.stringify(t('ui_marketing.link')),
    '--notice-link-input': JSON.stringify(t('ui_marketing.enter_link')),
    '--notice-edit': JSON.stringify(t('common.edit')),
    '--notice-remove': JSON.stringify(t('common.remove')),
    '--notice-save': JSON.stringify(t('common.save')),
  } as CSSProperties;
  return <div ref={host} className="marketing-editor" style={captions}><ReactQuill {...props} /></div>;
}

async function updateAnnouncement(id: number, changes: Partial<Announcement>) {
  const result = await request.put<unknown, { updated: number }>('/announcements/' + id, changes, quiet);
  if (result?.updated !== id) throw new Error('Missing update confirmation');
}

export default function Announcements() {
  const { t } = useTranslation();
  const [rows, setRows] = useState<Announcement[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [version, setVersion] = useState(0);
  const [busy, setBusy] = useState(false);
  const [editing, setEditing] = useState<Announcement | null | undefined>(undefined);
  const [form] = Form.useForm<AnnouncementForm>();
  const refresh = () => setVersion((value) => value + 1);
  const orderLabel = t('ui_marketing.order');

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setLoading(true);
    setLoadFailed(false);
    request.get<unknown, { data: Announcement[] }>('/announcements', { ...quiet, signal })
      .then((result) => {
        if (signal.aborted) return;
        if (!Array.isArray(result?.data)) throw new Error('Invalid list');
        setRows([...result.data].sort((a, b) => b.is_pinned - a.is_pinned ||
          (b.sort_order ?? 0) - (a.sort_order ?? 0) || b.id - a.id));
      })
      .catch(() => { if (!signal.aborted) setLoadFailed(true); })
      .finally(() => { if (!signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [version]);

  const applyChange = async (
    action: () => Promise<void>,
    successKey = 'ui_marketing.notice_saved',
    errorKey = 'ui_marketing.notice_save_failed',
  ) => {
    setBusy(true);
    try {
      await action();
      message.success(t(successKey));
      setEditing(undefined);
      refresh();
    } catch (error) {
      message.error(marketingError(error, t, t(errorKey)));
    } finally {
      setBusy(false);
    }
  };

  const save = (values: AnnouncementForm) => {
    let payload;
    try {
      payload = announcementPayload(values);
    } catch {
      message.error(t('ui_marketing.notice_invalid'));
      return;
    }
    void applyChange(async () => {
      if (editing) {
        await updateAnnouncement(editing.id, payload);
      } else {
        const result = await request.post<unknown, { announcement: Announcement }>('/announcements', payload, quiet);
        if (!result?.announcement?.id) throw new Error('Missing creation confirmation');
      }
    });
  };

  const disabled = busy || loading || loadFailed;
  const mobile = !Grid.useBreakpoint().md;
  const liveControl = (row: Announcement) => (
    <Switch checked={row.is_active === 1} disabled={disabled}
      aria-label={t('ui_marketing.notice_live') + ' · ' + row.title} onChange={(checked) =>
        void applyChange(() => updateAnnouncement(row.id, { is_active: Number(checked) }))} />
  );
  const orderControl = (row: Announcement) => (
    <InlineSortCell value={row.sort_order ?? 0} disabled={disabled} onSave={(sort_order) =>
      void applyChange(() => updateAnnouncement(row.id, { sort_order }))} />
  );
  const actions = (row: Announcement) => (
    <Space size={mobile ? 8 : 2} wrap>
      <Button type={mobile ? 'default' : 'text'} size={mobile ? 'middle' : 'small'}
        icon={mobile ? undefined : <EditOutlined />} disabled={disabled}
        aria-label={t('common.edit')} onClick={() => setEditing(row)}>{mobile ? t('common.edit') : null}</Button>
      <Popconfirm classNames={{ root: 'marketing-confirmation' }} title={t('ui_marketing.notice_delete')}
        okText={t('common.delete')} cancelText={t('common.cancel')}
        onConfirm={() => applyChange(async () => {
          const result = await request.delete<unknown, { deleted: number }>('/announcements/' + row.id, quiet);
          if (result?.deleted !== row.id) throw new Error('Missing deletion confirmation');
        }, 'ui_marketing.notice_removed', 'ui_marketing.notice_delete_failed')}>
        <Button type="text" danger size={mobile ? 'middle' : 'small'} icon={mobile ? undefined : <DeleteOutlined />}
          disabled={disabled} aria-label={t('common.delete')}>{mobile ? t('common.delete') : null}</Button>
      </Popconfirm>
    </Space>
  );
  const title = (row: Announcement) => (
    <span style={{ overflowWrap: 'anywhere' }}>
      {row.is_pinned === 1 && <Tag>{t('common.pinned')}</Tag>}
      {row.is_popup === 1 && <Tag>{t('ui_marketing.notice_popup')}</Tag>}
      {row.title}
    </span>
  );
  return (
    <Card
      className="marketing-notices"
      title={t('ui_marketing.notices')}
      extra={<Button type="primary" icon={<PlusOutlined />} disabled={disabled}
        onClick={() => setEditing(null)}>{t('ui_marketing.add_notice')}</Button>}>
      {loadFailed && <Alert type="error" title={t('ui_marketing.notice_load_failed')}
        action={<Button onClick={refresh}>{t('common.refresh')}</Button>} />}
      {mobile ? <MobileCardList<Announcement> rowKey="id" dataSource={rows} loading={loading}
        pagination={listPagination()} renderCard={(row) => (
          <article className="notice-row">
            <header><small>#{row.id}</small><strong>{title(row)}</strong></header>
            <div className="notice-controls">
              <div>{t('ui_marketing.notice_live')} {liveControl(row)}</div>
              <div>{orderLabel} {orderControl(row)}</div>
            </div>
            <div className="notice-dates">
              <span>{t('ui_marketing.notice_dates')}</span>
              <time>{formatApiDateTime(row.created_at, 'YYYY-MM-DD HH:mm')}</time>
              {row.updated_at !== row.created_at && <time>{formatApiDateTime(row.updated_at, 'YYYY-MM-DD HH:mm')}</time>}
            </div>
            {actions(row)}
          </article>
        )} /> : <Table<Announcement> rowKey="id" dataSource={rows} loading={loading}
        pagination={listPagination()} scroll={{ x: 720 }}
        columns={[
          { title: 'ID', dataIndex: 'id', width: 66 },
          {
            title: t('ui_marketing.notice_title'), dataIndex: 'title',
            render: (_, row) => title(row),
          },
          {
            title: orderLabel, dataIndex: 'sort_order', width: 106,
            sorter: (a, b) => (a.sort_order ?? 0) - (b.sort_order ?? 0),
            render: (_, row) => orderControl(row),
          },
          {
            title: t('ui_marketing.notice_live'), width: 82,
            render: (_, row) => liveControl(row),
          },
          {
            title: t('ui_marketing.notice_dates'), width: 180,
            render: (_, row) => (
              <Space vertical size={0}>
                {formatApiDateTime(row.created_at, 'YYYY-MM-DD HH:mm')}
                <Typography.Text type="secondary">{formatApiDateTime(row.updated_at, 'YYYY-MM-DD HH:mm')}</Typography.Text>
              </Space>
            ),
          },
          {
            title: t('common.actions'), width: 94, fixed: 'right',
            render: (_, row) => actions(row),
          },
        ]} />}
      <Modal centered maskClosable={false}
        className="marketing-notice-form"
        title={editing ? t('ui_marketing.edit_notice') : t('ui_marketing.add_notice')}
        okText={t('common.save')} cancelText={t('common.cancel')}
        open={editing !== undefined} onOk={() => form.submit()} confirmLoading={busy}
        onCancel={() => { if (!busy) setEditing(undefined); }} width={780} destroyOnHidden>
        <Form form={form} scrollToFirstError={{ block: 'center', focus: true }} layout="vertical" onFinish={save} disabled={busy} preserve={false}
          initialValues={{
            title: editing?.title ?? '', content: editing?.content ?? '',
            is_active: editing ? editing.is_active === 1 : true,
            is_pinned: editing?.is_pinned === 1, is_popup: editing?.is_popup === 1,
            sort_order: editing?.sort_order ?? 0,
          }}>
          <Form.Item name="title" label={t('ui_marketing.notice_title')} rules={[{ required: true, whitespace: true, message: <FieldError /> }]}>
            <Input />
          </Form.Item>
          <Space wrap align="start">
            <Form.Item name="sort_order" label={orderLabel} rules={[{ required: true, type: 'integer', message: <FieldError token="order_integer" /> }]}>
              <InputNumber min={-999999} max={99999999} precision={0} />
            </Form.Item>
            <Form.Item name="is_pinned" label={t('common.pinned')} valuePropName="checked"><Switch /></Form.Item>
            <Form.Item name="is_active" label={t('ui_marketing.notice_live')} valuePropName="checked"><Switch /></Form.Item>
            <Form.Item name="is_popup" label={t('ui_marketing.notice_popup')} valuePropName="checked"
              extra={t('ui_marketing.notice_location')}>
              <Switch />
            </Form.Item>
          </Space>
          <Form.Item name="content" label={t('ui_marketing.notice_content')} rules={[{ required: true, message: <FieldError /> }]}>
            <NoticeEditor theme="snow" readOnly={busy} />
          </Form.Item>
        </Form>
      </Modal>
    </Card>
  );
}
