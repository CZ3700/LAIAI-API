import React, { useEffect, useRef, useState } from 'react';
import { Button } from 'antd';
import { useTranslation } from 'react-i18next';
import { Upload } from 'lucide-react';
import request from '../utils/request';
import { kycDocumentLink } from './kycRecord';

export interface KycDocUploadFieldProps {
  value?: string;
  onChange?: (url: string) => void;
  docField: string;
  targetUserId: string;
  onUploading: (field: string, busy: boolean) => void;
  label: string;
  disabled?: boolean;
  id?: string;
}

export const KycDocUploadField: React.FC<KycDocUploadFieldProps> = ({
  id, label, docField, targetUserId, onUploading, value, onChange, disabled,
}) => {
  const { t } = useTranslation();
  const input = useRef<HTMLInputElement>(null);
  const upload = useRef<AbortController | null>(null);
  const [error, setError] = useState('');
  const [uploading, setUploading] = useState(false);
  const link = kycDocumentLink(value);

  useEffect(() => () => {
    if (!upload.current) return;
    upload.current.abort();
    onUploading(docField, false);
  }, [docField, onUploading]);

  async function selectFile(file?: File) {
    if (!file || upload.current || disabled) return;
    if (!file.size || file.size > 12 * 1024 * 1024 ||
        (file.type && !file.type.startsWith('image/') && file.type !== 'application/pdf')) {
      setError('ui_shared.kyc_upload');
      return;
    }
    const controller = new AbortController();
    upload.current = controller;
    setError('');
    setUploading(true);
    onUploading(docField, true);
    try {
      const data = new FormData();
      data.append('file', file);
      data.append('target_user_id', targetUserId);
      data.append('doc_field', docField);
      const result = await request.post<unknown, { file_url?: string }>('/user/kyc/upload', data, {
        signal: controller.signal, handleErrorInline: true,
      });
      if (controller.signal.aborted) return;
      const url = kycDocumentLink(result?.file_url);
      if (url) onChange?.(url);
      else setError('profile.kyc_upload_failed');
    } catch (err: any) {
      if (controller.signal.aborted) return;
      const raw = err?.response?.data?.error;
      const storage = /对象存储|存储设置/.test(String(raw?.message || raw || ''));
      setError(storage ? 'ui_shared.kyc_storage' : 'profile.kyc_upload_failed');
    } finally {
      if (!controller.signal.aborted) {
        upload.current = null;
        onUploading(docField, false);
        setUploading(false);
      }
    }
  }

  return (
    <div className="kyc-attachment">
      <input hidden type="file" ref={input} accept="image/*,.pdf,application/pdf" onChange={(event) => {
        void selectFile(event.target.files?.[0]);
        event.target.value = '';
      }} />
      <Button id={id} icon={<Upload size={15} />} loading={uploading} disabled={disabled}
        aria-label={label + ' · ' + t(value ? 'profile.kyc_reupload_btn' : 'profile.kyc_upload_btn')}
        onClick={() => input.current?.click()}>
        {t(value ? 'profile.kyc_reupload_btn' : 'profile.kyc_upload_btn')}
      </Button>
      {link && <a href={link} target="_blank" rel="noopener noreferrer">{t('ui_shared.kyc_file')}</a>}
      {value && <Button danger type="text" disabled={disabled || uploading}
        onClick={() => { setError(''); onChange?.(''); }}>{t('profile.kyc_remove_file')}</Button>}
      {error && <span role="alert">{t(error)}</span>}
    </div>
  );
};

export default KycDocUploadField;
