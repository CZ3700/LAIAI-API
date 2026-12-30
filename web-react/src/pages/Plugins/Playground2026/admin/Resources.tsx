import { useRef, useState } from 'react';
import { Button, Collapse, Input, InputNumber, Modal, Popconfirm, Select, Table, Tooltip } from 'antd';
import { Pencil, Plus, RefreshCw, RotateCcw, Search, Trash2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { pgApi } from '../services/pg2026Api';
import {
  compileScheme, createSchemeDraft, endpoints, positiveInt, validQuota, type Grant, type Scheme,
  type SchemeDraft, type SchemeType, type StudioConfig,
} from './settings';
import type { Panel } from './StudioSettings';
import { useSchemeTitle } from './useSchemeTitle';

const pageSize = 12;

function useAction() {
  const pending = useRef(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [result, setResult] = useState('');
  const { t } = useTranslation('studio');

  const run = async (action: () => Promise<void | string>, isUserLookup = false) => {
    if (pending.current) return;
    pending.current = true;
    setBusy(true);
    setError('');
    setResult('');
    try {
      const text = await action();
      setResult(text || 'admin.saved');
    } catch (reason) {
      const status = (reason as { response?: { status?: number } })?.response?.status;
      setError(isUserLookup && status === 404 ? 'admin.unknownUser' : 'shell.error');
    } finally {
      pending.current = false;
      setBusy(false);
    }
  };
  const issue = error && <div className="studio-settings-error" role="alert">{t(error)}</div>;
  const notice = result && <span className="studio-settings-notice" role="status">{t(result)}</span>;
  return { run, busy, issue, notice, setError };
}

type SchemePanel = Panel & { saved: StudioConfig; refreshCatalog: () => Promise<void> };

export function Schemes({ config, saved, update, refreshCatalog }: SchemePanel) {
  const { t } = useTranslation('studio');
  const { run, busy, issue, notice, setError } = useAction();
  const [editor, setEditor] = useState<{ draft: SchemeDraft; source?: Scheme }>();
  const { draft, source } = editor ?? {};
  const title = useSchemeTitle();
  const [search, setSearch] = useState('');
  const [page, setPage] = useState(1);
  const query = search.trim().toLowerCase();
  const rows = query ? config.schemes.filter(row =>
    [title(row), row.name, row.id, row.endpoint].some(text => text?.toLowerCase().includes(query))) : config.schemes;
  const bound = new Set([...saved.models, ...config.models].map(row => row.scheme_id));
  const resetBlocked = config.schemes.some(item => !item.is_system && bound.has(item.id));

  function open(scheme?: Scheme) {
    setError('');
    setEditor({ draft: createSchemeDraft(scheme), source: scheme });
  }
  function patch(values: Partial<SchemeDraft>) {
    setEditor(current => current && { ...current, draft: { ...current.draft, ...values } });
    setError('');
  }
  function accept(schemes: Scheme[]) {
    if (!Array.isArray(schemes) || !schemes.every(s => s?.id && s.name)) throw new Error();
    update({ schemes });
  }
  function saveScheme() {
    if (!draft) return;
    const parsed = compileScheme(draft, config.schemes, source);
    if (!parsed.scheme) {
      setError('admin.' + parsed.error);
      return;
    }
    void run(async () => {
      const result = source
        ? await pgApi.updateScheme(source.id, parsed.scheme)
        : await pgApi.saveScheme(parsed.scheme);
      if (result.scheme?.id !== parsed.scheme.id) throw new Error();
      accept(result.data);
      const position = result.data.findIndex(s => s.id === parsed.scheme.id);
      if (position >= 0) {
        setSearch('');
        setPage(1 + Math.floor(position / pageSize));
      }
      setEditor(undefined);
    });
  }
  const sync = (reset: boolean) => run(async () => {
    const result = await pgApi.seedOfficialSchemes(reset);
    accept(result.data);
    try {
      await refreshCatalog();
    } catch {
      return 'admin.catalogStale';
    }
    return reset ? 'admin.restored' : 'admin.seeded';
  });

  return (
    <>
      <div className="studio-settings-bar">
        <Input prefix={<Search size={15} />} allowClear placeholder={t('admin.findScheme')} aria-label={t('admin.findScheme')}
          value={search} onChange={event => { setSearch(event.target.value); setPage(1); }} />
        <Button icon={<Plus size={15} />} onClick={() => open()} disabled={busy}>{t('admin.addScheme')}</Button>
        <Popconfirm title={t('admin.syncConfirm')} onConfirm={() => sync(false)}>
          <Button disabled={busy}>{t('admin.sync')}</Button>
        </Popconfirm>
        <Tooltip title={resetBlocked ? t('admin.inUse') : undefined}>
          <span>
            <Popconfirm title={t('admin.resetConfirm')} okButtonProps={{ danger: true }} onConfirm={() => sync(true)}>
              <Button danger type="text" disabled={busy || resetBlocked}>{t('admin.reset')}</Button>
            </Popconfirm>
          </span>
        </Tooltip>
        <Button icon={<RefreshCw size={15} />} aria-label={t('admin.reload')} title={t('admin.reload')} loading={busy}
          onClick={() => run(async () => { accept((await pgApi.listSchemes()).data); await refreshCatalog(); return 'admin.refreshed'; })} />
        {notice}
      </div>
      {!editor && issue}
      <Table<Scheme> size="small" className="studio-admin-table" rowKey="id" dataSource={rows}
        pagination={{ pageSize, current: Math.min(page, Math.ceil(rows.length / pageSize) || 1),
          onChange: setPage, hideOnSinglePage: true, showSizeChanger: false }}
        columns={[
          {
            title: t('admin.scheme'),
            render: (_, row) => <div><strong>{title(row)}</strong><code>{row.id}</code></div>,
          },
          { title: t('admin.type'), render: (_, row) => t('shell.' + row.type), width: '20%' },
          { title: t('admin.endpoint'), render: (_, row) => <code>{row.endpoint}</code>, width: '34%' },
          {
            title: t('admin.actions'), width: 100,
            render: (_, row) => (
              <div className="studio-row-actions">
                <Button type="text" icon={<Pencil size={15} />} disabled={busy}
                  aria-label={t('admin.edit') + ' · ' + row.id} title={t('admin.edit')} onClick={() => open(row)} />
                <Tooltip title={bound.has(row.id) ? t('admin.inUse') : t('shell.delete')}>
                  <span>
                    <Popconfirm title={t('admin.deleteScheme', { name: title(row) })} okButtonProps={{ danger: true }}
                      onConfirm={() => run(async () => { accept((await pgApi.deleteScheme(row.id)).data); })}>
                      <Button type="text" danger icon={<Trash2 size={15} />} aria-label={t('shell.delete') + ' · ' + row.id}
                        disabled={busy || bound.has(row.id) || config.schemes.length < 2} />
                    </Popconfirm>
                  </span>
                </Tooltip>
              </div>
            ),
          },
        ]} />

      {draft && (
        <Modal title={source ? t('admin.editScheme') : t('admin.addScheme')} width={680} open
          okText={t('shell.save')} cancelText={t('shell.cancel')} confirmLoading={busy}
          onOk={saveScheme} onCancel={() => { if (!busy) { setEditor(undefined); setError(''); } }}>
          <div className="studio-settings-grid studio-scheme-editor" inert={busy}>
            <label>ID<Input value={draft.id} disabled={!!source} onChange={e => patch({ id: e.target.value })} /></label>
            <label>{t('admin.name')}<Input value={draft.name} onChange={e => patch({ name: e.target.value })} /></label>
            <label>{t('admin.type')}
              <Select className="studio-full" value={draft.type} aria-label={t('admin.type')}
                options={Object.keys(endpoints).map(type => ({ value: type, label: t('shell.' + type) }))}
                onChange={(type: SchemeType) => patch({
                  type, endpoint: endpoints[type][0], poll: type.startsWith('video') ? '/v1/tasks/{id}' : '',
                })} />
            </label>
            <label>{t('admin.refs')}
              <InputNumber min={0} precision={0} value={draft.refs} className="studio-full"
                onChange={refs => patch({ refs: refs ?? undefined })} />
            </label>
            <label className="studio-form-wide">{t('admin.endpoint')}
              <Select className="studio-full" value={draft.endpoint} aria-label={t('admin.endpoint')}
                options={endpoints[draft.type]?.map(value => ({ value, label: value }))}
                onChange={endpoint => patch({ endpoint })} />
            </label>
            {(draft.type.startsWith('video') || draft.poll) &&
              <label className="studio-form-wide">{t('admin.poll')}
                <Input value={draft.poll} onChange={event => patch({ poll: event.target.value })} />
              </label>}
            <label className="studio-form-wide">{t('admin.description')}
              <Input value={draft.description} onChange={e => patch({ description: e.target.value })} />
            </label>
            <label className="studio-form-wide">{t('admin.params')} · JSON
              <Input.TextArea spellCheck={false} value={draft.params} rows={7} onChange={e => patch({ params: e.target.value })} />
            </label>
            <Collapse className="studio-form-wide" size="small" ghost items={[
              { key: 'image', title: t('admin.imageSettings') }, { key: 'voice', title: t('admin.voiceSettings') },
            ].map(item => ({
              key: item.key, label: item.title + ' · JSON',
              children: <Input.TextArea rows={6} aria-label={item.title} spellCheck={false}
                value={item.key === 'image' ? draft.image : draft.voice}
                onChange={event => patch({ [item.key]: event.target.value })} />,
            }))} />
          </div>
          {issue}
        </Modal>
      )}
    </>
  );
}

export function Grants({ config, update }: Panel) {
  const { t } = useTranslation('studio');
  const { run, busy, issue, notice, setError } = useAction();
  const [form, setForm] = useState<{ user?: number; query: string; quota: number | null; remark: string }>();

  function edit(row?: Grant) {
    setError('');
    setForm({
      user: row?.user_id, query: row?.email || row?.user_uid || String(row?.user_id || ''),
      quota: row?.quota_mb ?? config.default_quota_mb, remark: row?.remark ?? '',
    });
  }
  function accept(grants: Grant[]) {
    if (!Array.isArray(grants) || !grants.every(item => positiveInt(item?.user_id))) throw new Error();
    update({ space_grants: grants });
  }
  function save() {
    if (!form || !form.query.trim() || !validQuota(form.quota)) return;
    const body = {
      ...(form.user ? { user_id: form.user } : { user_query: form.query.trim() }),
      quota_mb: form.quota, remark: form.remark.trim(),
    };
    void run(async () => {
      const result = await pgApi.upsertSpaceGrant(body);
      if (!result.saved) throw new Error();
      accept(result.data);
      setForm(undefined);
    }, true);
  }
  return (
    <>
      <div className="studio-settings-bar">
        <label>{t('admin.baseQuota')}
          <InputNumber min={1} precision={0} suffix="MB" value={config.default_quota_mb || null} onChange={value => {
            update({ default_quota_mb: value ?? 0 });
          }} />
        </label>
        <Button icon={<Plus size={15} />} onClick={() => edit()} disabled={busy}>{t('admin.grant')}</Button>
        <Button icon={<RefreshCw size={15} />} aria-label={t('admin.reload')} title={t('admin.reload')}
          loading={busy} onClick={() => run(async () => {
            accept((await pgApi.listSpaceGrants()).data);
            return 'admin.refreshed';
          })} />
        {notice}
      </div>
      {!form && issue}
      <Table<Grant> className="studio-admin-table" size="small" rowKey="user_id"
        dataSource={config.space_grants} locale={{ emptyText: t('admin.emptyGrant') }}
        pagination={{ pageSize: 15, showSizeChanger: false, hideOnSinglePage: true }}
        columns={[
          { title: t('admin.user'), render: (_, row) => <div>
            <strong>{row.name || row.email || row.user_id}</strong>
            <code>{row.user_uid || row.user_id}{row.name && row.email ? ' · ' + row.email : ''}</code>
          </div> },
          { title: t('admin.quota'), render: (_, row) => row.quota_mb + ' MB', width: '21%' },
          { title: t('admin.note'), dataIndex: 'remark' },
          { title: t('admin.actions'), width: 100, render: (_, row) => (
            <div className="studio-row-actions">
              <Button type="text" icon={<Pencil size={15} />} aria-label={t('admin.edit') + ' · ' + row.user_id}
                title={t('admin.edit')} disabled={busy} onClick={() => edit(row)} />
              <Popconfirm title={t('admin.resetGrant')} onConfirm={() => run(async () => {
                await pgApi.deleteSpaceGrant(row.user_id);
                accept(config.space_grants.filter(other => other.user_id !== row.user_id));
              })}>
                <Button type="text" aria-label={t('admin.resetGrant') + ' · ' + row.user_id} disabled={busy}
                  icon={<RotateCcw size={15} />} title={t('admin.resetGrant')} />
              </Popconfirm>
            </div>
          ) },
        ]} />
      {form && (
        <Modal title={t('admin.grant')} open confirmLoading={busy} onOk={save} okText={t('shell.save')}
          okButtonProps={{ disabled: !form.query.trim() || !validQuota(form.quota) }}
          onCancel={() => { if (!busy) { setForm(undefined); setError(''); } }}>
          <div className="studio-settings-grid" inert={busy}>
            <label>{t('admin.lookup')}
              <Input value={form.query} disabled={!!form.user} onChange={e => setForm({ ...form, query: e.target.value })} />
            </label>
            <label>{t('admin.quota')}
              <InputNumber min={1} precision={0} suffix="MB" value={form.quota} className="studio-full"
                onChange={quota => setForm({ ...form, quota })} />
              {form.quota !== null && !validQuota(form.quota) && <small role="alert">{t('admin.invalidQuota')}</small>}
            </label>
            <label>{t('admin.note')}
              <Input value={form.remark} onChange={event => setForm({ ...form, remark: event.target.value })} />
            </label>
          </div>
          {issue}
        </Modal>
      )}
    </>
  );
}
