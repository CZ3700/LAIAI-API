import React, { useState } from 'react';
import { Button, Image, Space, Typography, Upload, message } from 'antd';
import { DeleteOutlined, FilePdfOutlined, UploadOutlined } from '@ant-design/icons';
import request from '../utils/request';

const { Text } = Typography;

export interface KycDocUploadFieldProps {
  label: string;
  value?: string;
  onChange?: (url?: string) => void;
  docField: string;
  targetUserId?: string;
  disabled?: boolean;
}

const extractUploadError = (err: any): string =>
  err?.response?.data?.error?.message ||
  (typeof err?.response?.data?.error === 'string' ? err.response.data.error : '') ||
  err?.message ||
  '证件上传失败，请稍后重试';

export const KycDocUploadField: React.FC<KycDocUploadFieldProps> = ({
  label,
  value,
  onChange,
  docField,
  targetUserId,
  disabled,
}) => {
  const [uploading, setUploading] = useState(false);
  const isPdf = Boolean(value && /\.pdf($|\?)/i.test(value));

  return (
    <div style={{ marginBottom: 14 }}>
      <div style={{ marginBottom: 6 }}>
        <Text>{label}</Text>
      </div>
      <Space direction="vertical" size={8} style={{ width: '100%' }}>
        {value ? (
          <div style={{ display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
            {isPdf ? (
              <a
                href={value}
                target="_blank"
                rel="noopener noreferrer"
                style={{ display: 'inline-flex', alignItems: 'center', gap: 4, fontSize: 13 }}
              >
                <FilePdfOutlined style={{ color: '#ff4d4f' }} />
                查看 PDF 附件
              </a>
            ) : (
              <Image
                src={value}
                width={120}
                height={76}
                style={{ borderRadius: 6, objectFit: 'cover', border: '1px solid rgba(140, 140, 140, 0.25)' }}
              />
            )}
            {!disabled && (
              <Button
                danger
                type="text"
                size="small"
                icon={<DeleteOutlined />}
                onClick={() => onChange?.(undefined)}
              >
                删除
              </Button>
            )}
          </div>
        ) : null}

        {!disabled && (
          <Upload
            showUploadList={false}
            accept="image/*,.pdf,application/pdf"
            beforeUpload={async (file) => {
              if (file.size > 12 * 1024 * 1024) {
                message.error('证件文件不能超过 12MB');
                return Upload.LIST_IGNORE;
              }
              try {
                setUploading(true);
                const formData = new FormData();
                formData.append('file', file as File);
                formData.append('doc_field', docField);
                if (targetUserId) {
                  formData.append('target_user_id', targetUserId);
                }
                const res = await (request.post('/user/kyc/upload', formData, {
                  skipErrorHandler: true,
                } as any) as unknown as Promise<{ file_url?: string }>);
                if (!res?.file_url) {
                  throw new Error('上传成功，但未返回有效的文件链接');
                }
                onChange?.(res.file_url);
                message.success('证件上传成功');
              } catch (err: any) {
                message.error(extractUploadError(err));
              } finally {
                setUploading(false);
              }
              return Upload.LIST_IGNORE;
            }}
          >
            <Button icon={<UploadOutlined />} loading={uploading}>
              {value ? '重新上传附件' : '上传证件附件（图片 / PDF，≤12MB）'}
            </Button>
          </Upload>
        )}
      </Space>
    </div>
  );
};

export default KycDocUploadField;
