import { useEffect, useState } from 'react';
import { Button, Form, Grid, Input, InputNumber, Modal, Popconfirm, Space, Switch, Table } from 'antd';
import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons';
import { isAxiosError } from 'axios';
import { useTranslation } from 'react-i18next';
import { localizeClassificationName, toDisplayLocale } from '../../utils/language';
import request from '../../utils/request';
import type { ChannelCategory } from '../../types';

interface ChannelCategoryManagerProps {
  visible: boolean;
  onClose: () => void;
  onUpdate: () => void;
  mode?: 'category' | 'provider';
}

type Fields = Pick<ChannelCategory, 'name' | 'description' | 'sort_order' | 'is_active'>;

export default function ChannelCategoryManager({
  visible, onClose, onUpdate, mode = 'category',
}: ChannelCategoryManagerProps) {
  const { t, i18n } = useTranslation();
  const compact = !Grid.useBreakpoint().sm;
  const provider = mode === 'provider';
  const path = provider ? '/channel-configs/providers' : '/channel-categories';
  const [items, setItems] = useState<ChannelCategory[]>([]);
  const [loading, setLoading] = useState(false);
  const [revision, setRevision] = useState(0);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [editor, setEditor] = useState<ChannelCategory | 'new' | null>(null);
  const [form] = Form.useForm<Fields>();
  const existing = editor === 'new' ? null : editor;
  const display = (row: ChannelCategory) => localizeClassificationName(row, i18n.language, t);

  useEffect(() => {
    if (!visible) return;
    const controller = new AbortController();
    const { signal } = controller;
    setLoading(true);
    setError('');
    request.get<unknown, ChannelCategory[]>(path, { signal, handleErrorInline: true })
      .then(rows => {
        if (!Array.isArray(rows)) throw new Error('Invalid category list');
        if (!signal.aborted) setItems(rows);
      })
      .catch(() => {
        if (!signal.aborted) {
          setError('common.request_failed');
          setItems([]);
        }
      })
      .finally(() => { if (!signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [visible, path, revision]);

  const openEditor = (row?: ChannelCategory) => {
    setError('');
    setEditor(row ?? 'new');
  };

  const closeEditor = () => {
    setEditor(null);
    setError('');
  };

  const submit = async (remove?: ChannelCategory, values?: Fields) => {
    if (saving) return;
    setSaving(true);
    setError('');
    const options = { handleErrorInline: true };
    try {
      if (remove) {
        await request.delete(`${path}/${remove.id}`, options);
      } else if (values) {
        const payload = {
          name: values.name.trim(),
          sort_order: values.sort_order ?? 0,
          is_active: values.is_active ? 1 : 0,
          ...(!provider && { description: values.description?.trim() ?? '' }),
        };
        if (existing) await request.put(`${path}/${existing.id}`, payload, options);
        else await request.post(path, payload, options);
      }
      setEditor(null);
      setRevision(n => n + 1);
      onUpdate();
    } catch (cause) {
      if (isAxiosError(cause) && cause.response?.status === 409) {
        const reason = cause.response.data?.error;
        if (remove && !provider) setError('ui_shared.category_used');
        else if (remove || (reason?.message ?? reason) === 'provider is in use') setError('ui_shared.provider_used');
        else setError('ui_shared.provider_exists');
      } else setError('common.request_failed');
    } finally {
      setSaving(false);
    }
  };

  const failure = error && <div role="alert" style={{ color: 'var(--ui-error)', marginBlock: 12 }}>{t(error)}</div>;
  const status = (active: Fields['is_active']) => t(active ? 'common.enabled' : 'common.disabled');
  const title = t(provider ? 'ui_channels.manage_providers' : 'ui_channels.manage_categories');
  const extraColumns = compact ? [] : [
    {
      title: t('models.sort_order'), dataIndex: 'sort_order', width: 96,
      sorter: (a: ChannelCategory, b: ChannelCategory) => a.sort_order - b.sort_order,
    },
    {
      title: t('common.status'), dataIndex: 'is_active', width: 112,
      sorter: (a: ChannelCategory, b: ChannelCategory) => Number(a.is_active) - Number(b.is_active),
      render: status,
    },
  ];

  return (
    <Modal
      title={editor ? `${t(existing ? 'common.edit' : 'common.add')} · ${title}` : title}
      open={visible} width={600} centered destroyOnHidden
      closable={!saving} keyboard={!saving} maskClosable={!saving && !editor}
      onCancel={editor ? closeEditor : onClose} cancelButtonProps={{ disabled: saving }}
      onOk={() => form.submit()} okText={t('common.save')} confirmLoading={saving}
      footer={editor ? undefined : <Button disabled={saving} onClick={onClose}>{t('common.close')}</Button>}
    >
      {editor ? (
        <Form form={form} layout="vertical" onFinish={values => submit(undefined, values)}
          disabled={saving} clearOnDestroy initialValues={{
            name: existing?.name ?? '',
            description: existing?.description ?? '',
            sort_order: existing?.sort_order ?? 0,
            is_active: existing ? !!existing.is_active : true,
          }}>
            <Form.Item name="name" label={t('common.name')} rules={[{ required: true, whitespace: true }]}>
              <Input maxLength={provider ? 64 : 128} disabled={!provider && existing?.is_system === 1} />
            </Form.Item>
            {!provider && <Form.Item name="description" label={t('models.forward_description')}>
              <Input.TextArea autoSize={{ minRows: 2, maxRows: 5 }} />
            </Form.Item>}
            <Form.Item name="sort_order" label={t('models.sort_order')}>
              <InputNumber style={{ width: '100%' }} precision={0} min={-2147483648} max={2147483647} />
            </Form.Item>
            <Form.Item name="is_active" label={t('common.status')} valuePropName="checked"><Switch /></Form.Item>
            {failure}
        </Form>
      ) : (
        <>
          <Space wrap style={{ marginBlock: 12 }}>
            <Button type="primary" disabled={loading || saving} icon={<PlusOutlined />} onClick={() => openEditor()}>
              {t('common.add')}
            </Button>
            {error && <Button onClick={() => setRevision(n => n + 1)}>{t('common.refresh')}</Button>}
          </Space>
          {failure}
          <Table<ChannelCategory>
            dataSource={items} rowKey="id" loading={loading} pagination={false} size="small" tableLayout="fixed"
            columns={[
              {
                title: t('common.name'), dataIndex: 'name',
                sorter: (a, b) => display(a).localeCompare(display(b), toDisplayLocale(i18n.language)),
                render: (_, row) => (
                  <div style={{ overflowWrap: 'anywhere' }}>
                    <strong>{display(row)}</strong>
                    {row.description && <div style={{ color: 'var(--ui-muted)' }}>{row.description}</div>}
                    {compact && <div style={{ fontSize: 12, color: 'var(--ui-muted)' }}>
                      {status(row.is_active)} · {t('models.sort_order')} {row.sort_order}
                    </div>}
                  </div>
                ),
              },
              ...extraColumns,
              {
                title: t('common.actions'), key: 'actions', width: 104,
                render: (_, row) => {
                  const locked = saving || (!provider && row.is_system === 1);
                  return <Space size={4}>
                    <Button type="text" disabled={saving} icon={<EditOutlined />}
                      aria-label={`${t('common.edit')} · ${display(row)}`} onClick={() => openEditor(row)} />
                    <Popconfirm title={t('common.confirm_delete')} description={display(row)}
                      onConfirm={() => submit(row)} disabled={locked}>
                      <Button type="text" danger disabled={locked} icon={<DeleteOutlined />}
                        aria-label={`${t('common.delete')} · ${display(row)}`} />
                    </Popconfirm>
                  </Space>;
                },
              },
            ]}
          />
        </>
      )}
    </Modal>
  );
}
