import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Button, Drawer, Input, Popconfirm, Popover, Select, Spin } from 'antd';
import {
  CheckOutlined, CloseOutlined, DeleteOutlined, DownloadOutlined, EditOutlined,
  HistoryOutlined, PaperClipOutlined, PlusOutlined, StopOutlined,
} from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate } from 'react-router-dom';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAsset, type PGConversation, type PGMessage } from '../services/pg2026Api';
import { mediaError, wasCanceled, isRelayContentUrl } from '../services/mediaResults';
import { schemeValues } from '../services/mediaPayload';
import { useResource } from '../media/useResource';
import { useIncoming } from '../media/useStudioModel';
import AssetPickerModal from '../components/AssetPickerModal';
import { ModelSettingsPanel, ProviderMark } from '../components/StudioPopovers';
import { DynamicSchemeParams } from '../components/DynamicSchemeParams';
import '../media/media.css';

const base = '/playground-2026/chats';
type Part = { type: string; url: string; name: string; asset_id?: number };
function parts(message: PGMessage): Part[] {
  try {
    const items = JSON.parse(message.parts || '[]');
    return Array.isArray(items) ? items.filter(p => p?.type === 'image' && p.url) : [];
  } catch { return []; }
}

function asPrompt(message: PGMessage) {
  const images = parts(message);
  if (message.role !== 'user' || !images.length) return { role: message.role, content: message.content };
  return {
    role: 'user', content: [
      ...(message.content ? [{ type: 'text', text: message.content }] : []),
      ...images.map(p => ({ type: 'image_url', image_url: { url: p.url } })),
    ]
  };
}

type Draft = { content: string; reasoning_content: string; usage?: unknown };

export default function ChatsView() {
  const { t, i18n } = useTranslation('studio');
  const { modelsByType, favoriteModelMids, toggleFavoriteModel, skills, skillsState, errorMappings, navModules } = usePlayground2026();
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const id = pathname.match(/\/chats\/([^/]+)/)?.[1] || '';
  const models = useMemo(() => modelsByType('chat'), [modelsByType]);
  const [mid, setMid] = useState('');
  const [modelOpen, setModelOpen] = useState(false);
  const [params, setParams] = useState<Record<string, any>>({});
  const [thinking, setThinking] = useState('off');
  const [skill, setSkill] = useState<string>();
  const [conversation, setConversation] = useState<PGConversation | null>(null);
  const [messages, setMessages] = useState<PGMessage[]>([]);
  const [loading, setLoading] = useState(!!id);
  const [attempt, setAttempt] = useState(0);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [renaming, setRenaming] = useState('');
  const [name, setName] = useState('');
  const [changing, setChanging] = useState(false);
  const [historyError, setHistoryError] = useState('');
  const [input, setInput] = useState('');
  const [attachments, setAttachments] = useState<PGAsset[]>([]);
  const [picker, setPicker] = useState(false);
  const [stage, setStage] = useState<'idle' | 'sending' | 'saving'>('idle');
  const [answer, setAnswer] = useState<Draft | null>(null);
  const [error, setError] = useState('');
  const [unsaved, setUnsaved] = useState(false);
  const busy = stage !== 'idle';
  const current = useRef('');
  const controller = useRef<AbortController | null>(null);
  const pane = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  const model = models.find(m => m.mid === mid) || models[0];
  const skillEnabled = navModules.some(m => m.id === 'skills' && m.enabled);
  const choices = skills.filter(s => s.enabled !== 0 && (!s.applies_to || s.applies_to === '[]' || s.applies_to.includes('chat')));
  const activeSkill = skillEnabled ? choices.find(s => s.id === skill) : undefined;
  const missingSkill = skillEnabled && !!skill && !activeSkill;
  const load = useCallback(async (signal: AbortSignal) => {
    const result = await pgApi.listConversations(signal);
    if (!Array.isArray(result.data)) throw new Error();
    return result.data;
  }, []);
  const history = useResource<PGConversation[]>(load, []);
  const retryable = !!id && !conversation && !loading;

  const reset = useCallback(() => {
    controller.current?.abort();
    controller.current = null;
    current.current = '';
    setMessages([]);
    setConversation(null);
    setError('');
    setAnswer(null);
    setUnsaved(false);
    setInput('');
    setAttachments([]);
    setStage('idle');
    setLoading(false);
    setHistoryOpen(false);
    setSkill(undefined);
    follow.current = true;
  }, []);
  useEffect(() => () => controller.current?.abort(), []);
  useEffect(() => {
    if (id && current.current === id) return;
    reset();
    if (!id) return;
    const request = new AbortController();
    controller.current = request;
    setLoading(true);
    void pgApi.getConversation(id, request.signal).then(result => {
      if (request.signal.aborted) return;
      if (!result.conversation?.id) throw new Error();
      current.current = id;
      setConversation(result.conversation);
      setMessages(result.messages || []);
      setMid(result.conversation.model_mid || '');
      setSkill(result.conversation.skill_id || undefined);
      setParams({});
    }).catch(e => {
      if (!request.signal.aborted && !wasCanceled(e)) setError(mediaError(e, ''));
    }).finally(() => {
      if (request.signal.aborted) return;
      if (controller.current === request) controller.current = null;
      setLoading(false);
    });
    return () => request.abort();
  }, [id, attempt, reset]);
  useIncoming(h => {
    if (h.skillId) {
      reset();
      setSkill(h.skillId);
    }
    if (h.modelMid) { setMid(h.modelMid); setParams({}); }
    if (h.prompt) setInput(h.prompt);
  });
  useEffect(() => {
    if (follow.current && pane.current) pane.current.scrollTop = pane.current.scrollHeight;
  }, [messages, answer]);

  const manage = async (item: PGConversation, remove = false) => {
    if (changing || (!remove && !name.trim())) return;
    setChanging(true);
    setHistoryError('');
    try {
      if (remove) {
        await pgApi.deleteConversation(item.id);
        if (item.id === current.current) { reset(); navigate(base, { replace: true }); }
      } else {
        const updated = await pgApi.patchConversation(item.id, { title: name.trim() });
        if (item.id === current.current) setConversation(updated);
      }
      setRenaming('');
      await history.refresh();
    } catch (e) {
      if (!wasCanceled(e)) setHistoryError(mediaError(e, t('media.actionFailed'), errorMappings));
    } finally { setChanging(false); }
  };

  const download = () => {
    const md = messages.map(m => [
      '### ' + t('media.' + m.role),
      m.reasoning_content ? '> ' + t('media.reasoning') + '\n> ' + m.reasoning_content.replace(/\n/g, '\n> ') : '',
      m.content, ...parts(m).map(p => p.name),
    ].filter(Boolean).join('\n\n')).join('\n\n---\n\n');
    const url = URL.createObjectURL(new Blob([md], { type: 'text/markdown;charset=utf-8' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = 'chat-' + id + '.md';
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };
  const saveAnswer = async (chatId: string, reply: Draft, request: AbortController) => {
    setStage('saving');
    setError('');
    try {
      const saved = await pgApi.appendMessage(chatId, { role: 'assistant', ...reply }, request.signal);
      if (request.signal.aborted) return;
      setMessages(prev => [...prev, saved]);
      setAnswer(null);
      setUnsaved(false);
      void history.refresh();
    } catch (e) {
      if (request.signal.aborted || wasCanceled(e)) return;
      setError(t('media.unsavedAnswer'));
      setUnsaved(true);
    } finally {
      if (controller.current === request) {
        setStage('idle');
        controller.current = null;
      }
    }
  };

  const send = async () => {
    const text = input.trim();
    if ((!text && !attachments.length) || !model || (mid && model.mid !== mid) || controller.current || busy || loading || unsaved || missingSkill) return;
    const request = new AbortController();
    controller.current = request;
    const signal = request.signal;
    follow.current = true;
    setError('');
    setAnswer(null);
    setStage('sending');
    let chat = conversation;
    try {
      if (!chat) {
        chat = await pgApi.createConversation({
          title: Array.from(text).slice(0, 28).join('') || t('media.newChat'), model_mid: model.mid, skill_id: activeSkill?.id,
        }, signal);
        signal.throwIfAborted();
        current.current = chat.id;
        setConversation(chat);
        navigate(base + '/' + encodeURIComponent(chat.id), { replace: true });
      } else if (chat.model_mid !== model.mid || (chat.skill_id || '') !== (activeSkill?.id || '')) {
        chat = await pgApi.patchConversation(chat.id, { model_mid: model.mid, skill_id: activeSkill?.id || '' }, signal);
        signal.throwIfAborted();
        setConversation(chat);
      }
      const saved = await pgApi.appendMessage(chat.id, {
        role: 'user', content: text,
        parts: attachments.map(a => ({ type: 'image', url: a.file_url, name: a.file_name, asset_id: a.id })),
      }, signal);
      signal.throwIfAborted();
      const next = [...messages, saved];
      setMessages(next);
      setInput('');
      setAttachments([]);
      void history.refresh();
      const payload = {
        ...schemeValues(model, params),
        ...(thinking !== 'off' ? { reasoning_effort: thinking } : {}),
        model: model.model_id,
        messages: [...(activeSkill?.body_md ? [{ role: 'system', content: activeSkill.body_md }] : []), ...next.map(asPrompt)],
      };
      const draft: Draft = { content: '', reasoning_content: '' };
      await pgApi.streamChat(payload, signal, delta => {
        draft.content += delta.content || '';
        draft.reasoning_content += delta.reasoning || '';
        if (delta.usage) draft.usage = delta.usage;
        setAnswer({ ...draft });
      });
      signal.throwIfAborted();
      await saveAnswer(chat.id, draft, request);
    } catch (e) {
      if (controller.current === request) {
        setError(wasCanceled(e) ? t('media.stopped') : mediaError(e, t('media.streamFailed'), errorMappings));
        setStage('idle');
        controller.current = null;
      }
    }
  };
  const retrySave = () => {
    if (!answer || !conversation || controller.current) return;
    const request = new AbortController();
    controller.current = request;
    void saveAnswer(conversation.id, answer, request);
  };
  const downloadTitle = t('media.export');
  const canSend = !!model && !retryable && !busy && !loading && !unsaved && !missingSkill && (!mid || model.mid === mid);

  return <div className="pgm-chat pgm-layout">
    <header className="pgm-stage-bar">
      <h2>{conversation?.title || t('media.newChat')}</h2>
      <div className="pgm-actions">
        <Button icon={<PlusOutlined />} onClick={() => { reset(); navigate(base); }}>{t('media.newChat')}</Button>
        <Button type="text" icon={<HistoryOutlined />} onClick={() => setHistoryOpen(true)}>{t('media.history')}</Button>
        <Button type="text" icon={<DownloadOutlined />} aria-label={downloadTitle} title={downloadTitle} disabled={!messages.length} onClick={download} />
      </div>
    </header>
    <div className="pgm-scroll" ref={pane} onScroll={e => {
      const el = e.currentTarget;
      follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 64;
    }}>
      {loading ? <Spin /> : retryable ?
        <div className="pgm-empty"><h3>{t('media.loadFailed')}</h3><Button onClick={() => setAttempt(n => n + 1)}>{t('media.retry')}</Button></div>
        : !messages.length && <div className="pgm-empty">
          <h3>{t('media.beginChat')}</h3><span>{t('media.chatHint')}</span>
        </div>}
      {messages.map(m => <article key={m.id} className="pgm-message" data-role={m.role}>
        {parts(m).map((p, i) => <span key={i} className="pgm-chip">{p.name || t('media.imageRefs')}</span>)}
        {m.reasoning_content && <details><summary>{t('media.reasoning')}</summary>{m.reasoning_content}</details>}
        {m.role === 'assistant' ? <ReactMarkdown remarkPlugins={[remarkGfm]}>{m.content}</ReactMarkdown> : m.content}
      </article>)}
      {answer && <article className="pgm-message" aria-live="polite">
        {answer.reasoning_content && <details><summary>{t('media.reasoning')}</summary>{answer.reasoning_content}</details>}
        <ReactMarkdown remarkPlugins={[remarkGfm]}>{answer.content}</ReactMarkdown>
      </article>}
    </div>
    <div className="pgm-chat-foot">
      {error && <div className="pgm-warning" role="alert">{error}
        {unsaved && <Button type="link" onClick={retrySave} loading={busy}>{t('media.retrySave')}</Button>}
      </div>}
      {missingSkill && skillsState === 'ready' && <p role="alert" className="pgm-warning">{t('media.skillUnavailable')}</p>}
      {mid && model?.mid !== mid && <p role="alert" className="pgm-warning">{t('media.modelUnavailable')}</p>}
      <div className="pgm-chips">{attachments.map(asset => <button key={asset.id} type="button"
        className="pgm-chip" disabled={busy} onClick={() => setAttachments(prev => prev.filter(a => a.id !== asset.id))}>
        {asset.file_name}<CloseOutlined />
      </button>)}</div>
      <textarea className="pgm-input" rows={2} value={input} disabled={busy || loading || retryable} aria-label={t('media.message')}
        placeholder={t('media.messageHint')} onChange={e => setInput(e.target.value)}
        onKeyDown={e => {
          if (canSend && e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing && !window.matchMedia('(pointer:coarse)').matches) {
            e.preventDefault();
            void send();
          }
        }} />
      <div className="pgm-row">
        <div className="pgm-actions">
          <Button type="text" aria-label={t('media.attach')} title={t('media.attach')} icon={<PaperClipOutlined />}
            disabled={busy || attachments.length >= 8} onClick={() => setPicker(true)} />
          <Popover open={modelOpen} onOpenChange={setModelOpen} trigger="click" placement="topLeft" arrow={false}
            classNames={{ root: 'pg26-pop-reset' }}
            content={<ModelSettingsPanel title={t('media.selectModel')} models={models} activeModel={model}
              favoriteMids={favoriteModelMids} onToggleFavorite={toggleFavoriteModel} onClose={() => setModelOpen(false)}
              onSelectModel={value => { setMid(value); setParams({}); }} onReset={() => setParams({})}
              renderParams={() => <DynamicSchemeParams model={model} effectiveParams={model?.params || []}
                values={model ? schemeValues(model, params) : {}} onChange={patch => setParams(prev => ({ ...prev, ...patch }))} />} />}>
            <button type="button" className="pgm-model" disabled={busy} aria-expanded={modelOpen}>
              <ProviderMark name={model?.provider_name} modelId={model?.model_id} size={16} />
              <span>{model?.name || t('media.noModel')}</span>
            </button>
          </Popover>
          {skillEnabled && <Select allowClear value={skill} disabled={busy} loading={skillsState === 'loading'} onChange={setSkill}
            aria-label={t('media.skill')} placeholder={t('media.skill')} options={choices.map(s => ({ label: s.name, value: s.id }))} />}
          <Select value={thinking} disabled={busy} onChange={setThinking} aria-label={t('media.reasoning')}
            options={['off', 'low', 'medium', 'high'].map(value => ({ value, label: t('media.' + value) }))} />
        </div>
        {busy ? <Button danger icon={<StopOutlined />} disabled={stage === 'saving'} onClick={() => controller.current?.abort()}>{t('media.stop')}</Button>
          : <Button type="primary" disabled={!canSend || !input.trim() && !attachments.length} onClick={send}>{t('media.send')}</Button>}
      </div>
    </div>
    <Drawer title={t('media.history')} open={historyOpen} onClose={() => setHistoryOpen(false)} size={340}>
      {historyError && <p role="alert" className="pgm-warning">{historyError}</p>}
      {history.state === 'error' && <div className="pgm-warning">{t('media.loadFailed')} <Button onClick={history.refresh}>{t('media.retry')}</Button></div>}
      {history.state === 'loading' && <Spin />}
      {history.state === 'ready' && !history.data.length && <p>{t('media.noItems')}</p>}
      {history.data.map(item => <div key={item.id} className="pgm-history">
        {renaming === item.id ? <>
          <Input value={name} onChange={e => setName(e.target.value)} aria-label={t('media.rename')} maxLength={100}
            onPressEnter={e => { if (!e.nativeEvent.isComposing) void manage(item); }} />
          <Button type="text" aria-label={t('media.save')} icon={<CheckOutlined />} loading={changing} onClick={() => manage(item)} />
          <Button type="text" aria-label={t('media.keep')} icon={<CloseOutlined />} onClick={() => setRenaming('')} />
        </> : <>
          <button className="pgm-history-name" type="button" aria-current={id === item.id ? 'page' : undefined}
            onClick={() => { setHistoryOpen(false); navigate(base + '/' + encodeURIComponent(item.id)); }}>
            <strong>{item.title}</strong><small>{new Date(item.updated_at).toLocaleDateString(i18n.language)}</small>
          </button>
          <Button type="text" aria-label={t('media.rename')} icon={<EditOutlined />} disabled={changing} onClick={() => { setRenaming(item.id); setName(item.title); }} />
          <Popconfirm title={t('media.deleteChat')} okText={t('media.delete')} cancelText={t('media.keep')} onConfirm={() => manage(item, true)}>
            <Button type="text" aria-label={t('media.delete')} icon={<DeleteOutlined />} disabled={changing || busy && item.id === id} />
          </Popconfirm>
        </>}
      </div>)}
    </Drawer>
    <AssetPickerModal open={picker} onClose={() => setPicker(false)} multiple maxSelect={8 - attachments.length} mediaFilter="image"
      onConfirm={selected => {
        if (selected.some(a => isRelayContentUrl(a.file_url))) setError(t('media.privateReference'));
        else setAttachments(prev => [...prev, ...selected.filter(a => !prev.some(b => b.id === a.id))]);
        setPicker(false);
      }} />
  </div>;
}
