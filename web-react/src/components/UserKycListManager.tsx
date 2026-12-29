import React, { useCallback, useEffect, useRef, useState } from 'react';
import { Alert, Button, DatePicker, Empty, Form, Grid, Input, Modal, Popconfirm, Select, Spin, Switch, Tag, message } from 'antd';
import { Plus, RotateCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import dayjs from 'dayjs';
import request from '../utils/request';
import KycDocUploadField from './KycDocUploadField';
import { kycChanges, kycDocumentLink, kycExpiry } from './kycRecord';
import './kycRecords.css';

export interface UserKycRecord {
  id: number;
  user_id: number;
  kyc_type: 'personal' | 'enterprise';
  status: 'pending' | 'approved' | 'rejected';
  is_default: number;
  real_name?: string;
  id_doc_type?: string;
  id_doc_number?: string;
  personal_email?: string;
  personal_phone?: string;
  id_doc_front_url?: string;
  id_doc_back_url?: string;
  company_name?: string;
  company_doc_type?: string;
  company_doc_number?: string;
  company_email?: string;
  company_phone?: string;
  business_license_url?: string;
  tax_registration_url?: string;
  legal_notarization_url?: string;
  validity_type: 'long_term' | 'fixed';
  expire_at?: string | null;
  reject_reason?: string;
  admin_remark?: string;
  updated_at?: string;
  created_at?: string;
}

export interface UserKycListManagerProps {
  userId: string | number;
  username?: string;
  onKycCountChange?: (count: number) => void;
}

type Kind = UserKycRecord['kyc_type'];
type Status = UserKycRecord['status'];
type Draft = { kind: Kind; record?: UserKycRecord; status: Status };
const statusLabels: Record<Status, string> = {
  approved: 'assets.approved', pending: 'profile.kyc_status_pending', rejected: 'profile.kyc_status_rejected',
};
const documentLabels = {
  personal: {
    id_card: 'profile.kyc_doc_id_card', passport: 'profile.kyc_doc_passport',
    driver_license: 'profile.kyc_doc_driver_license', other: 'profile.kyc_doc_other',
  },
  enterprise: {
    unified_social_credit_code: 'profile.kyc_company_doc_credit_code', business_license: 'profile.kyc_company_doc_business_license',
    organization_code: 'profile.kyc_company_doc_org_code', other: 'profile.kyc_company_doc_other',
  },
};

function attachments(kind: Kind, type?: string) {
  if (kind === 'enterprise') return [
    ['business_license_url', 'profile.kyc_business_license_upload_label'],
    ['tax_registration_url', 'ui_shared.kyc_tax'],
    ['legal_notarization_url', 'profile.kyc_legal_notarization_upload_label'],
  ] as const;
  return [
    ['id_doc_front_url', type === 'passport' ? 'profile.kyc_passport_page_upload_label' : 'ui_shared.kyc_front'],
    ['id_doc_back_url', 'ui_shared.kyc_back'],
  ] as const;
}

type Mutation = (write: () => Promise<unknown>) => Promise<void>;

function Editor({ draft, userId, first, save, busy, close }: {
  draft: Draft; userId: string; first: boolean; save: Mutation; busy: boolean; close: () => void;
}) {
  const { t } = useTranslation();
  const mobile = !Grid.useBreakpoint().md;
  const [form] = Form.useForm();
  const record = draft.record;
  const kind: Kind = Form.useWatch('kyc_type', form) || draft.kind;
  const doc = Form.useWatch('id_doc_type', form) || record?.id_doc_type;
  const fixed = (Form.useWatch('validity_type', form) ?? record?.validity_type) === 'fixed';
  const rejected = (Form.useWatch('status', form) || draft.status) === 'rejected';
  const enterprise = kind === 'enterprise';
  const [sending, setSending] = useState<string[]>([]);
  const sendingRef = useRef(new Set<string>());
  const onUploading = useCallback((field: string, pending: boolean) => {
    if (pending) sendingRef.current.add(field);
    else sendingRef.current.delete(field);
    setSending([...sendingRef.current]);
  }, []);
  const submitting = busy || sending.length > 0;

  async function submit(values: Record<string, any>) {
    if (sendingRef.current.size) return;
    const date = values.expire_at?.format('YYYY-MM-DD');
    const payload = kycChanges({ ...values, expire_at: date });
    const path = `/users/${userId}/kyc`;
    await save(() => record ? request.put(`${path}/${record.id}`, payload) : request.post(path, payload));
  }

  return (
    <Modal title={t(record ? 'profile.kyc_detail_modal_title' : 'profile.kyc_verify_modal_title')}
      open width={680} centered onCancel={close} onOk={() => form.submit()} okText={t('common.save')}
      okButtonProps={{ disabled: submitting }} confirmLoading={busy} cancelButtonProps={{ disabled: busy }}
      closable={!busy} keyboard={!busy} maskClosable={false}
      styles={{ body: { maxHeight: '67dvh', overflow: 'auto', paddingInline: 3 } }}>
      <Form layout="vertical" form={form} disabled={busy} className="kyc-form"
        scrollToFirstError={{ block: 'center', focus: true }} initialValues={{
          id_doc_type: 'id_card', company_doc_type: 'unified_social_credit_code',
          validity_type: 'long_term', ...record, kyc_type: draft.kind, status: draft.status,
          is_default: first || record?.is_default === 1,
          expire_at: record?.expire_at ? dayjs(kycExpiry(record.expire_at)) : null,
        }} onFinish={submit}>
        <div className="kyc-grid">
          <Form.Item name="kyc_type" label={t('profile.kyc_select_entity_type_label')}>
            <Select disabled={submitting} options={[
              { value: 'personal', label: t('profile.kyc_radio_personal') },
              { value: 'enterprise', label: t('profile.kyc_radio_enterprise') },
            ]} />
          </Form.Item>
          <Form.Item key={kind} name={enterprise ? 'company_name' : 'real_name'}
            label={t(enterprise ? 'profile.kyc_company_name_label' : 'profile.kyc_real_name_label')}
            rules={[{ required: true, whitespace: true, message: t(enterprise ? 'profile.kyc_company_name_required' : 'profile.kyc_real_name_required') }]}>
            <Input maxLength={enterprise ? 255 : 128} autoComplete="off" />
          </Form.Item>
          <Form.Item key={kind + '-type'} name={enterprise ? 'company_doc_type' : 'id_doc_type'}
            label={t(enterprise ? 'profile.kyc_company_doc_type_label' : 'profile.kyc_id_doc_type_label')}>
            <Select options={Object.entries(documentLabels[kind]).map(([value, key]) => ({ value, label: t(key) }))} />
          </Form.Item>
          <Form.Item key={kind + '-id'} name={enterprise ? 'company_doc_number' : 'id_doc_number'}
            label={t('ui_shared.kyc_document')}
            rules={[{ required: true, whitespace: true, message: t('profile.kyc_id_number_placeholder') }]}>
            <Input maxLength={128} autoComplete="off" />
          </Form.Item>
          <Form.Item key={kind + '-mail'} name={enterprise ? 'company_email' : 'personal_email'}
            label={t(enterprise ? 'profile.kyc_company_email_label' : 'profile.kyc_personal_email_label')}
            rules={[{ type: 'email', message: t('profile.kyc_email_invalid') }]}>
            <Input maxLength={255} inputMode="email" autoComplete="off" />
          </Form.Item>
          <Form.Item key={kind + '-phone'} name={enterprise ? 'company_phone' : 'personal_phone'}
            label={t(enterprise ? 'profile.kyc_company_phone_label' : 'profile.kyc_personal_phone_label')}>
            <Input maxLength={64} inputMode="tel" autoComplete="off" />
          </Form.Item>
          <Form.Item name="validity_type" label={t('profile.kyc_validity_divider')}>
            <Select options={[
              { value: 'long_term', label: t('profile.kyc_validity_long_term') },
              { value: 'fixed', label: t('profile.kyc_validity_by_expire_date') },
            ]} />
          </Form.Item>
          {fixed && <Form.Item name="expire_at" label={t('profile.kyc_expire_date_label')}
            rules={[{ required: true, message: t('profile.kyc_expire_date_label') }]}>
            <DatePicker inputReadOnly={mobile} style={{ width: '100%' }} />
          </Form.Item>}
        </div>
        <h4>{t('ui_shared.kyc_upload')}</h4>
        {attachments(kind, doc).map(([name, label]) => (
          <Form.Item key={name} name={name} label={t(label)}>
            <KycDocUploadField docField={name.replace(/_url$/, '')} label={t(label)} targetUserId={userId}
              disabled={busy} onUploading={onUploading} />
          </Form.Item>
        ))}
        <h4>{t('profile.kyc_admin_review_divider')}</h4>
        <div className="kyc-grid">
          <Form.Item name="status" label={t('profile.kyc_status_label')}>
            <Select options={Object.entries(statusLabels).map(([value, key]) => ({ value, label: t(key) }))} />
          </Form.Item>
          <Form.Item name="is_default" valuePropName="checked" label={t('ui_shared.kyc_default')}>
            <Switch disabled={busy || first} />
          </Form.Item>
        </div>
        {rejected && <Form.Item name="reject_reason" label={t('assets.reject_reason')}
          rules={[{ required: true, whitespace: true, message: t('ui_shared.kyc_reason') }]}>
          <Input.TextArea rows={2} />
        </Form.Item>}
        <Form.Item name="admin_remark" label={t('profile.kyc_admin_remark_label')}>
          <Input.TextArea rows={2} />
        </Form.Item>
      </Form>
    </Modal>
  );
}

function Records({ userId, onKycCountChange }: UserKycListManagerProps) {
  const { t } = useTranslation();
  const [records, setRecords] = useState<UserKycRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const [draft, setDraft] = useState<Draft>();
  const [rejecting, setRejecting] = useState<UserKycRecord>();
  const [reasonForm] = Form.useForm<{ reason: string }>();
  const [busy, setBusy] = useState(false);
  const lock = useRef(false);
  const mounted = useRef(false);
  const countChanged = useRef(onKycCountChange);
  const path = `/users/${userId}/kyc`;
  const controller = useRef<AbortController | null>(null);

  useEffect(() => { countChanged.current = onKycCountChange; }, [onKycCountChange]);
  const load = useCallback(async () => {
    controller.current?.abort();
    controller.current = new AbortController();
    const { signal } = controller.current;
    setLoading(true);
    setFailed(false);
    try {
      const rows = await request.get<unknown, UserKycRecord[]>(path, { signal, handleErrorInline: true });
      if (signal.aborted) return;
      if (!Array.isArray(rows)) return setFailed(true);
      setRecords(rows);
      countChanged.current?.(rows.length);
    } catch {
      if (!signal.aborted) setFailed(true);
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }, [path]);

  useEffect(() => {
    mounted.current = true;
    void load();
    return () => {
      mounted.current = false;
      controller.current?.abort();
    };
  }, [load]);

  const save: Mutation = async (write) => {
    if (lock.current) return;
    lock.current = true;
    setBusy(true);
    try {
      await write();
      if (!mounted.current) return;
      setDraft(undefined);
      setRejecting(undefined);
      message.success(t('common.saved'));
      await load();
    } catch {
      // The shared interceptor reports write errors. Keep the form intact.
    } finally {
      lock.current = false;
      if (mounted.current) setBusy(false);
    }
  };

  function renderRecord(item: UserKycRecord) {
    const enterprise = item.kyc_type === 'enterprise';
    const title = enterprise ? item.company_name : item.real_name;
    const docNo = enterprise ? item.company_doc_number : item.id_doc_number;
    const docType = enterprise ? item.company_doc_type : item.id_doc_type;
    const label = Object.entries(documentLabels[item.kyc_type]).find(([key]) => key === docType)?.[1];
    const current = item.is_default === 1;
    const target = path + '/' + item.id;
    return (
      <article className="kyc-record" key={item.id}>
        <header>
          <strong>{title || t(enterprise ? 'profile.kyc_unnamed_company' : 'profile.kyc_unnamed_person')}</strong>
          <span>{t(enterprise ? 'invoices_page.type_enterprise' : 'invoices_page.type_personal')}</span>
          <Tag color={item.status === 'approved' ? 'success' : item.status === 'rejected' ? 'error' : 'default'}>
            {t(statusLabels[item.status])}
          </Tag>
          {current && <span className="kyc-default">{t('ui_shared.kyc_default')}</span>}
        </header>
        <dl>
          <div><dt>{label ? t(label) : t('ui_shared.kyc_document')}</dt><dd>
            {docNo ? '•••• ' + docNo.slice(-4) : '—'}
          </dd></div>
          <div><dt>{t('profile.kyc_validity_divider')}</dt><dd>
            {item.validity_type === 'fixed' ? kycExpiry(item.expire_at) || '—' : t('profile.kyc_validity_long_term')}
          </dd></div>
          {item.status === 'rejected' && item.reject_reason && <div>
            <dt>{t('assets.reject_reason')}</dt><dd>{item.reject_reason}</dd>
          </div>}
          {item.admin_remark && <div>
            <dt>{t('profile.kyc_admin_remark_label')}</dt><dd>{item.admin_remark}</dd>
          </div>}
        </dl>
        <div className="kyc-files">
          {attachments(item.kyc_type, item.id_doc_type).map(([name, key]) => {
            const link = kycDocumentLink(item[name]);
            return link ? <a key={name} href={link} target="_blank" rel="noopener noreferrer">{t(key)}</a> : null;
          })}
        </div>
        <footer>
          <Button disabled={busy} onClick={() => setDraft({ kind: item.kyc_type, record: item, status: item.status })}>
            {t('common.edit')}
          </Button>
          {item.status !== 'approved' && <Button type="primary" disabled={busy}
            onClick={() => void save(() => request.put(target, { status: 'approved', reject_reason: '' }))}>
            {t('ui_shared.kyc_approve')}
          </Button>}
          {item.status !== 'rejected' && <Button disabled={busy}
            onClick={() => setRejecting(item)}>
            {t('ui_shared.kyc_reject')}
          </Button>}
          {!current && <Button disabled={busy} onClick={() => void save(() => request.post(target + '/default'))}>
            {t('storage_set_default')}
          </Button>}
          <Popconfirm title={t('ui_shared.kyc_remove')}
            description={current && records.length > 1 ? t('ui_shared.kyc_delete_default') : undefined}
            okButtonProps={{ danger: true }} okText={t('common.delete')} cancelText={t('common.cancel')}
            styles={{ root: { maxWidth: 'min(320px, 92vw)' } }}
            onConfirm={() => save(() => request.delete(target))}>
            <Button danger type="text" disabled={busy}>{t('common.delete')}</Button>
          </Popconfirm>
        </footer>
      </article>
    );
  }

  return (
    <section className="kyc-records" aria-label={t('profile.kyc_identity_section_title')}>
      <div className="kyc-tools">
        {(['personal', 'enterprise'] as const).map((kind) => (
          <Button key={kind} icon={<Plus size={15} />} disabled={loading || busy || failed}
            onClick={() => setDraft({ kind, status: 'pending' })}>
            {t(kind === 'personal' ? 'profile.kyc_radio_personal' : 'profile.kyc_radio_enterprise')}
          </Button>
        ))}
        <Button icon={<RotateCw size={15} />} aria-label={t('common.refresh')} title={t('common.refresh')}
          loading={loading} disabled={busy} onClick={load} />
      </div>
      {failed ? <Alert type="error" message={t('ui_shared.kyc_load')}
        action={<Button onClick={load}>{t('common.try_again')}</Button>} /> : loading ? <Spin /> :
        records.length ? records.map(renderRecord) : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} />}
      {draft && <Editor draft={draft} userId={String(userId)} first={records.length === 0} save={save}
        busy={busy} close={() => { if (!lock.current) setDraft(undefined); }} />}
      <Modal title={t('ui_shared.kyc_reject')} open={!!rejecting} centered destroyOnHidden
        okText={t('ui_shared.kyc_reject')} cancelText={t('common.cancel')} confirmLoading={busy}
        okButtonProps={{ danger: true }} cancelButtonProps={{ disabled: busy }}
        onCancel={() => { if (!lock.current) setRejecting(undefined); }}
        onOk={() => reasonForm.submit()}>
        <Form form={reasonForm} layout="vertical" clearOnDestroy disabled={busy}
          onFinish={({ reason }) => {
            if (!rejecting) return;
            // Missing documents must not prevent review or overwrite the submitted identity.
            void save(() => request.put(`${path}/${rejecting.id}`, {
              status: 'rejected', reject_reason: reason.trim(),
            }));
          }}>
          <p>{rejecting?.kyc_type === 'enterprise' ? rejecting.company_name : rejecting?.real_name}</p>
          <Form.Item name="reason" label={t('assets.reject_reason')}
            rules={[{ required: true, whitespace: true, message: t('ui_shared.kyc_reason') }]}>
            <Input.TextArea autoSize={{ minRows: 3, maxRows: 6 }} />
          </Form.Item>
        </Form>
      </Modal>
    </section>
  );
}

export const UserKycListManager: React.FC<UserKycListManagerProps> = (props) => (
  <Records key={props.userId} {...props} />
);

export default UserKycListManager;
