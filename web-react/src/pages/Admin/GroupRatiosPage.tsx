import React, { useEffect, useState } from 'react';
import { Button, Card, Form, Grid, Input, InputNumber, Popconfirm, Space, Table } from 'antd';
import AdminSectionTabs from './AdminSectionTabs';
import { useAdminFormLanguage } from './useAdminFormLanguage';
import { DeleteOutlined, DollarOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { coreApi } from '../../utils/request';

export const GroupRatiosPage: React.FC = () => {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const [groups, setGroups] = useState<any[]>([]);
  const [mgr, setMgr] = useState<any[]>([]);
  const [gForm] = Form.useForm();
  const [mForm] = Form.useForm();
  const [tab, setTab] = useState('g');
  useAdminFormLanguage(gForm, tab === 'g');
  useAdminFormLanguage(mForm, tab === 'm');

  const load = async () => {
    const [g, m]: any[] = await Promise.all([coreApi.get('/admin/group-ratios'), coreApi.get('/admin/model-group-ratios')]);
    setGroups(Array.isArray(g?.groups) ? g.groups : []);
    setMgr(Array.isArray(m?.items) ? m.items : []);
  };
  useEffect(() => { void load(); }, []);

  return (
    <Card className="admin-localized" title={<Space><DollarOutlined />{t('admin.group_ratios', '分组倍率')}</Space>}>
      <AdminSectionTabs label={t('admin.group_ratios')} activeKey={tab} onChange={setTab} items={[
        {
          key: 'g', label: t('admin.group_ratios', '分组倍率'),
          children: (
            <Space direction="vertical" style={{ width: '100%' }}>
              <Form form={gForm} layout={isMobile ? 'vertical' : 'inline'} style={{ width: '100%' }} onFinish={async (v) => {
                await coreApi.post('/admin/group-ratios', { name: v.name.trim(), ratio: String(v.ratio) });
                gForm.resetFields();
                await load();
              }}>
                <Form.Item name="name" rules={[{ required: true, whitespace: true }]} style={isMobile ? { width: '100%', marginBottom: 8 } : undefined}><Input aria-label={t('admin.group_name_ph')} placeholder={t('admin.group_name_ph', '分组名')} /></Form.Item>
                <Form.Item name="ratio" rules={[{ required: true }]} style={isMobile ? { width: '100%', marginBottom: 8 } : undefined}><InputNumber min={0} step={0.01} aria-label={t('admin.ratio_ph')} placeholder={t('admin.ratio_ph', '倍率')} style={{ width: isMobile ? '100%' : undefined }} /></Form.Item>
                <Button type="primary" htmlType="submit" block={isMobile}>{t('admin.save_or_update', '保存 / 更新')}</Button>
              </Form>
              <Table rowKey="name" size="small" pagination={false} dataSource={groups} scroll={{ x: 'max-content' }}
                columns={[
                  { title: t('admin.group', '分组'), dataIndex: 'name' },
                  { title: t('admin.ratio_ph', '倍率'), dataIndex: 'ratio', render: (v: any) => Number(v) },
                  { title: '', width: 80, render: (_: unknown, r: any) => r.name !== 'default' && (
                    <Popconfirm title={t('common.confirm_delete', '确认删除？')} onConfirm={async () => { await coreApi.delete(`/admin/group-ratios/${encodeURIComponent(r.name)}`); await load(); }}>
                      <Button aria-label={t('common.delete')} size="small" danger icon={<DeleteOutlined />} />
                    </Popconfirm>
                  ) },
                ]} />
            </Space>
          ),
        },
        {
          key: 'm', label: t('admin.model_group_ratios', '(分组, 模型) 二层倍率'),
          children: (
            <Space direction="vertical" style={{ width: '100%' }}>
              <Form form={mForm} layout={isMobile ? 'vertical' : 'inline'} style={{ width: '100%' }} onFinish={async (v) => {
                await coreApi.post('/admin/model-group-ratios', { group_name: v.group_name.trim(), model: v.model.trim(), ratio: String(v.ratio) });
                mForm.resetFields();
                await load();
              }}>
                <Form.Item name="group_name" rules={[{ required: true, whitespace: true }]} style={isMobile ? { width: '100%', marginBottom: 8 } : undefined}><Input aria-label={t('admin.group_name_ph')} placeholder={t('admin.group_name_ph', '分组名')} /></Form.Item>
                <Form.Item name="model" rules={[{ required: true, whitespace: true }]} style={isMobile ? { width: '100%', marginBottom: 8 } : undefined}><Input aria-label={t('common.model')} placeholder={t('common.model', '模型')} /></Form.Item>
                <Form.Item name="ratio" rules={[{ required: true }]} style={isMobile ? { width: '100%', marginBottom: 8 } : undefined}><InputNumber min={0} step={0.01} aria-label={t('admin.ratio_ph')} placeholder={t('admin.ratio_ph', '倍率')} style={{ width: isMobile ? '100%' : undefined }} /></Form.Item>
                <Button type="primary" htmlType="submit" block={isMobile}>{t('admin.save_or_update', '保存 / 更新')}</Button>
              </Form>
              <Table rowKey={(r: any) => `${r.group_name}/${r.model}`} size="small" pagination={false} dataSource={mgr} scroll={{ x: 'max-content' }}
                columns={[
                  { title: t('admin.group', '分组'), dataIndex: 'group_name' },
                  { title: t('common.model', '模型'), dataIndex: 'model' },
                  { title: t('admin.ratio_ph', '倍率'), dataIndex: 'ratio', render: (v: any) => Number(v) },
                  { title: '', width: 80, render: (_: unknown, r: any) => (
                    <Popconfirm title={t('common.confirm_delete', '确认删除？')} onConfirm={async () => {
                      await coreApi.delete('/admin/model-group-ratios', { params: { group_name: r.group_name, model: r.model } });
                      await load();
                    }}>
                      <Button aria-label={t('common.delete')} size="small" danger icon={<DeleteOutlined />} />
                    </Popconfirm>
                  ) },
                ]} />
            </Space>
          ),
        },
      ]} />
    </Card>
  );
};

export default GroupRatiosPage;
