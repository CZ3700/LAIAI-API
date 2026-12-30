import React, { useState } from 'react';
import { useLocation, useNavigate } from 'react-router-dom';
import { Button, Drawer, Form, Input, Modal, Popconfirm, Select, Switch } from 'antd';
import { DeleteOutlined, EditOutlined, MessageOutlined, PlusOutlined, SearchOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGSkill } from '../services/pg2026Api';
import { skillValues, triggerWords, usableSkill } from '../library/libraryModel';
import { PageEnd, useAction } from '../library/hooks';

const base = '/playground-2026/skills';
const systemCategories = ['chat', 'image', 'video', 'audio'];

interface SkillForm {
  name: string;
  description: string;
  applies_to: string[];
  trigger_words: string;
  body_md: string;
  enabled: boolean;
}

const SkillsView: React.FC = () => {
  const { t, i18n } = useTranslation('studio');
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const { skills, skillsState, skillCategories, refreshSkills, openTool, navModules } = usePlayground2026();
  const { busy, run } = useAction();
  const [source, setSource] = useState('all');
  const [category, setCategory] = useState('all');
  const [search, setSearch] = useState('');
  const [editing, setEditing] = useState<PGSkill | 'new' | null>(null);
  const [form] = Form.useForm<SkillForm>();

  const current = pathname.match(/\/skills\/([^/]+)/)?.[1];
  const preview = current && skills.find(skill => encodeURIComponent(skill.id) === current);
  const categories = skillCategories.length ? skillCategories.map(c => c.id) : systemCategories;
  const chatEnabled = navModules.some(m => m.id === 'chat' && m.enabled);
  const categoryName = (id: string) => {
    if (systemCategories.includes(id)) return t('library.' + (id === 'chat' ? 'text' : id));
    const item = skillCategories.find(c => c.id === id);
    return (i18n.language.startsWith('zh') ? item?.name : item?.name_en) || item?.name || id;
  };
  const labels = (skill: PGSkill) => skillValues(skill.applies_to).map(categoryName).join(' · ');

  const keyword = search.trim().toLowerCase();
  const visible = skills.filter(skill =>
    (source === 'all' || source === skill.source)
    && (category === 'all' || skillValues(skill.applies_to).includes(category))
    && (!keyword || [skill.name, skill.description, skill.slug, ...skillValues(skill.trigger_words)]
      .some(s => s?.toLowerCase().includes(keyword))));

  function edit(skill?: PGSkill) {
    setEditing(skill ?? 'new');
    form.resetFields();
    form.setFieldsValue({
      name: skill?.name || '', description: skill?.description || '',
      applies_to: skill ? skillValues(skill.applies_to) : ['chat'],
      trigger_words: skill ? skillValues(skill.trigger_words).join(', ') : '',
      body_md: skill?.body_md || '', enabled: !skill || skill.enabled === 1,
    });
  }

  const save = (values: SkillForm) => run(async () => {
    if (!editing) return;
    const payload = {
      name: values.name.trim(), description: values.description.trim(),
      applies_to: values.applies_to, trigger_words: triggerWords(values.trigger_words),
      body_md: values.body_md.trim(), enabled: values.enabled ? 1 : 0,
    };
    if (editing === 'new') {
      await pgApi.createSkill(payload);
      setSearch('');
      setCategory('all');
      setSource('user');
    } else {
      await pgApi.updateSkill(editing.id, payload);
    }
    setEditing(null);
    await refreshSkills();
  });

  const toggleSkill = (skill: PGSkill) => run(async () => {
    await pgApi.updateSkill(skill.id, { enabled: skill.enabled ? 0 : 1 });
    await refreshSkills();
  });

  const deleteSkill = (skill: PGSkill) => run(async () => {
    await pgApi.deleteSkill(skill.id);
    if (preview && preview.id === skill.id) navigate(base, { replace: true });
    await refreshSkills();
  });

  const actions = (skill: PGSkill) => (
    <div className="pg26-lib-actions">
      {chatEnabled && usableSkill(skill) && (
        <Button icon={<MessageOutlined />} disabled={busy}
          onClick={() => openTool('/playground-2026/chats', { skillId: skill.id })}>
          {t('library.useSkill')}
        </Button>
      )}
      {skill.source === 'user' && (
        <>
          <Button type="text" aria-label={t('library.edit')} icon={<EditOutlined />} disabled={busy} onClick={() => edit(skill)} />
          <Popconfirm title={t('library.deleteSkill', { name: skill.name })} onConfirm={() => deleteSkill(skill)}
            okButtonProps={{ danger: true }} okText={t('library.delete')} cancelText={t('library.cancel')}>
            <Button type="text" danger aria-label={t('library.delete')} disabled={busy} icon={<DeleteOutlined />} />
          </Popconfirm>
        </>
      )}
    </div>
  );

  return (
    <section className="pg26-lib">
      <header className="pg26-lib-head">
        <h2>{t('library.skills')} <small>{visible.length}</small></h2>
        <Button type="primary" icon={<PlusOutlined />} onClick={() => edit()}
          disabled={busy || skillsState !== 'ready'}>{t('library.newSkill')}</Button>
      </header>
      <div className="pg26-lib-tools">
        <div className="pg26-lib-filters">
          {['all', 'official', 'user'].map(key => (
            <button key={key} type="button" aria-pressed={source === key} onClick={() => setSource(key)}>
              {t('library.' + key)}
            </button>
          ))}
        </div>
        <Select className="pg26-lib-source" value={category} onChange={setCategory} aria-label={t('library.modules')}
          options={[{ value: 'all', label: t('library.allModules') }, ...categories.map(id => ({ value: id, label: categoryName(id) }))]} />
        <Input prefix={<SearchOutlined />} placeholder={t('library.search')} value={search}
          onChange={e => setSearch(e.target.value)} allowClear />
      </div>
      <div className="pg26-lib-scroll">
        <div className="pg26-lib-grid">
          {visible.map(skill => (
            <article className="pg26-lib-card" key={skill.id}>
              <button type="button" className="pg26-lib-copy" onClick={() => navigate(base + '/' + encodeURIComponent(skill.id))}>
                <small className="pg26-lib-note">{t('library.' + skill.source)} · {labels(skill)}</small>
                <strong>{skill.name}</strong>
                <span>{skill.description || skill.body_md}</span>
              </button>
              <footer>
                {skill.source === 'user' && (
                  <Switch checked={skill.enabled === 1} aria-label={t('library.enabled')}
                    onChange={() => void toggleSkill(skill)} disabled={busy} />
                )}
                {actions(skill)}
              </footer>
            </article>
          ))}
        </div>
        <PageEnd loading={skillsState === 'loading'} failed={skillsState === 'error'} hasMore={false}
          next={refreshSkills} empty={!visible.length} />
      </div>
      <Drawer rootClassName="pg26-theme-scope" title={preview ? preview.name : t('library.skills')} open={!!current} onClose={() => navigate(base, { replace: true })}
        styles={{ wrapper: { width: 'min(480px, 100vw)' } }}>
        {preview ? (
          <div className="pg26-lib-detail">
            <small>{labels(preview)}</small>
            <p>{preview.description}</p>
            {skillValues(preview.trigger_words).length > 0 && <p>{t('library.triggers')} · {skillValues(preview.trigger_words).join(', ')}</p>}
            <strong>{t('library.instructions')}</strong>
            <pre>{preview.body_md}</pre>
            {actions(preview)}
          </div>
        ) : <PageEnd loading={skillsState === 'loading'} failed={skillsState === 'error'} hasMore={false} next={refreshSkills} empty />}
      </Drawer>
      <Modal rootClassName="pg26-theme-scope" open={!!editing} forceRender title={t(editing === 'new' ? 'library.newSkill' : 'library.editSkill')}
        okText={t('library.save')} cancelText={t('library.cancel')} confirmLoading={busy}
        onCancel={() => { if (!busy) setEditing(null); }} onOk={() => form.submit()} width={620}>
        <Form form={form} layout="vertical" onFinish={save} disabled={busy}>
          <Form.Item name="name" label={t('library.name')} rules={[{ required: true, whitespace: true, message: t('library.required') }]}>
            <Input maxLength={128} />
          </Form.Item>
          <Form.Item name="description" label={t('library.description')}><Input /></Form.Item>
          <Form.Item name="applies_to" label={t('library.modules')} rules={[{ required: true, type: 'array', min: 1, message: t('library.required') }]}>
            <Select mode="multiple" options={categories.map(id => ({ value: id, label: categoryName(id) }))} />
          </Form.Item>
          <Form.Item name="trigger_words" label={t('library.triggerHint')}><Input /></Form.Item>
          <Form.Item name="body_md" label={t('library.instructions')} rules={[{ required: true, whitespace: true, message: t('library.required') }]}>
            <Input.TextArea rows={6} />
          </Form.Item>
          <Form.Item name="enabled" valuePropName="checked" label={t('library.enabled')}><Switch /></Form.Item>
        </Form>
      </Modal>
    </section>
  );
};

export default SkillsView;
