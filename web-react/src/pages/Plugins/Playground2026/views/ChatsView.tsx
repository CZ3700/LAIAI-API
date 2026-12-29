import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { App, Button, Drawer, Empty, Popover, Select, Slider, Space } from 'antd';
import {
  ArrowUpOutlined,
  DeleteOutlined,
  DownloadOutlined,
  DownOutlined,
  HistoryOutlined,
  PlusOutlined,
  StopOutlined,
} from '@ant-design/icons';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, translatePGError, type PGAsset, type PGConversation, type PGMessage } from '../services/pg2026Api';
import AssetPickerModal from '../components/AssetPickerModal';
import { ModelSettingsPanel, ProviderMark, QuickChoicePopover } from '../components/StudioPopovers';

const ChatsView: React.FC = () => {
  const { message } = App.useApp();
  const { modelsByType, favoriteModelMids, toggleFavoriteModel, skills, consumeHandoff, errorMappings } = usePlayground2026();
  const chatModels = useMemo(() => modelsByType('chat'), [modelsByType]);

  const [modelMid, setModelMid] = useState('');
  const [modelPopOpen, setModelPopOpen] = useState(false);
  const [thinkPopOpen, setThinkPopOpen] = useState(false);
  const [skillId, setSkillId] = useState<string | undefined>(undefined);
  const [conversations, setConversations] = useState<PGConversation[]>([]);
  const [activeConvId, setActiveConvId] = useState<string | null>(null);
  const [messages, setMessages] = useState<PGMessage[]>([]);
  const [historyOpen, setHistoryOpen] = useState(false);

  const [input, setInput] = useState('');
  const [attachments, setAttachments] = useState<PGAsset[]>([]);
  const [pickerOpen, setPickerOpen] = useState(false);

  const [temperature, setTemperature] = useState(1.0);
  const [maxTokens, setMaxTokens] = useState(4096);
  const [topP, setTopP] = useState(0.95);
  const [thinking, setThinking] = useState<'high' | 'medium' | 'low' | 'off'>('medium');

  const [streaming, setStreaming] = useState(false);
  const [streamContent, setStreamContent] = useState('');
  const [streamReasoning, setStreamReasoning] = useState('');
  const [lastError, setLastError] = useState('');
  const abortRef = useRef<AbortController | null>(null);
  const scrollRef = useRef<HTMLDivElement>(null);

  const activeModel = useMemo(
    () => chatModels.find((m) => m.mid === modelMid) || chatModels[0],
    [chatModels, modelMid],
  );

  useEffect(() => {
    if (!modelMid && chatModels.length > 0) setModelMid(chatModels[0].mid);
  }, [chatModels, modelMid]);

  useEffect(() => {
    const h = consumeHandoff();
    if (!h) return;
    if (h.skillId) setSkillId(h.skillId);
    if (h.modelMid) setModelMid(h.modelMid);
    if (h.prompt) setInput(h.prompt);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const activeSkill = useMemo(
    () => skills.find((s) => s.id === skillId),
    [skills, skillId],
  );

  const loadConversations = useCallback(async () => {
    try {
      const res = await pgApi.listConversations();
      setConversations(Array.isArray(res?.data) ? res.data : []);
    } catch {
      setConversations([]);
    }
  }, []);

  useEffect(() => {
    void loadConversations();
  }, [loadConversations]);

  const openConversation = async (id: string) => {
    try {
      const res = await pgApi.getConversation(id);
      setActiveConvId(id);
      setMessages(Array.isArray(res?.messages) ? res.messages : []);
      if (res?.conversation?.model_mid) setModelMid(res.conversation.model_mid);
      setSkillId(res?.conversation?.skill_id || undefined);
      setLastError('');
      setHistoryOpen(false);
    } catch {
      message.error('加载会话失败');
    }
  };

  const handleNewChat = () => {
    abortRef.current?.abort();
    setStreaming(false);
    setStreamContent('');
    setStreamReasoning('');
    setLastError('');
    setActiveConvId(null);
    setMessages([]);
    setAttachments([]);
  };

  const handleExport = () => {
    if (messages.length === 0) return;
    const md = messages
      .map((m) => `### ${m.role === 'user' ? '用户' : '助手'}\n\n${m.reasoning_content ? `> 思考过程：\n> ${m.reasoning_content.replace(/\n/g, '\n> ')}\n\n` : ''}${m.content}`)
      .join('\n\n---\n\n');
    const blob = new Blob([md], { type: 'text/markdown;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `chat-${activeConvId || 'new'}.md`;
    a.click();
    URL.revokeObjectURL(url);
  };

  const scrollToBottom = () => {
    window.requestAnimationFrame(() => {
      if (scrollRef.current) {
        scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
      }
    });
  };

  const handleSend = async () => {
    const text = input.trim();
    if ((!text && attachments.length === 0) || streaming) return;
    if (!activeModel) {
      message.warning('当前暂无可用聊天模型');
      return;
    }

    let convId = activeConvId;
    if (!convId) {
      try {
        const created = await pgApi.createConversation({
          title: text.slice(0, 28) || '新对话',
          model_mid: activeModel.mid,
          skill_id: skillId,
        });
        convId = created.id;
        setActiveConvId(convId);
        void loadConversations();
      } catch (e: any) {
        message.error(translatePGError(e?.response?.data?.error?.message || e?.message || '创建会话失败', errorMappings));
        return;
      }
    }

    const parts = attachments.map((a) => ({ type: a.media_type, url: a.file_url, name: a.file_name }));
    const savedUser = await pgApi
      .appendMessage(convId, { role: 'user', content: text, parts })
      .catch(() => null);
    const localUserMsg: PGMessage = savedUser || {
      id: `local-${Date.now()}`,
      conversation_id: convId,
      role: 'user',
      content: text,
      reasoning_content: '',
      parts: JSON.stringify(parts),
      usage_json: '{}',
      created_at: new Date().toISOString(),
    };
    const nextHistory = [...messages, localUserMsg];
    setMessages(nextHistory);
    setInput('');
    setAttachments([]);
    setStreamContent('');
    setStreamReasoning('');
    setLastError('');
    setStreaming(true);
    scrollToBottom();

    const apiMessages: any[] = nextHistory.map((m) => {
      let parsedParts: any[] = [];
      try {
        parsedParts = JSON.parse(m.parts || '[]');
      } catch {
        parsedParts = [];
      }
      if (m.role === 'user' && Array.isArray(parsedParts) && parsedParts.some((p) => p.type === 'image' && p.url)) {
        const contentArr: any[] = [];
        if (m.content) contentArr.push({ type: 'text', text: m.content });
        for (const p of parsedParts) {
          if (p.type === 'image' && p.url) {
            contentArr.push({ type: 'image_url', image_url: { url: p.url } });
          }
        }
        return { role: 'user', content: contentArr };
      }
      return { role: m.role, content: m.content };
    });
    if (activeSkill?.body_md) {
      apiMessages.unshift({ role: 'system', content: activeSkill.body_md });
    }

    const controller = new AbortController();
    abortRef.current = controller;
    let accContent = '';
    let accReasoning = '';
    let accUsage: any = null;

    try {
      const payload: Record<string, any> = {
        model: activeModel.model_id,
        messages: apiMessages,
        temperature,
        max_tokens: maxTokens,
        top_p: topP,
      };
      if (thinking !== 'off') {
        payload.reasoning_effort = thinking;
      }
      await pgApi.streamChat(payload, controller.signal, (delta) => {
        if (delta.reasoning) {
          accReasoning += delta.reasoning;
          setStreamReasoning(accReasoning);
        }
        if (delta.content) {
          accContent += delta.content;
          setStreamContent(accContent);
        }
        if (delta.usage) accUsage = delta.usage;
        scrollToBottom();
      });
    } catch (e: any) {
      if (e?.name !== 'AbortError') {
        const errMsg = translatePGError(e?.response?.data?.error?.message || e?.message || '流式对话失败', errorMappings);
        setLastError(errMsg);
        message.error(errMsg);
      }
    } finally {
      setStreaming(false);
      abortRef.current = null;
      if (accContent || accReasoning) {
        const savedAsst = await pgApi
          .appendMessage(convId, {
            role: 'assistant',
            content: accContent,
            reasoning_content: accReasoning,
            usage: accUsage || undefined,
          })
          .catch(() => null);
        setMessages((prev) => [
          ...prev,
          savedAsst || {
            id: `asst-${Date.now()}`,
            conversation_id: convId!,
            role: 'assistant',
            content: accContent,
            reasoning_content: accReasoning,
            parts: '[]',
            usage_json: JSON.stringify(accUsage || {}),
            created_at: new Date().toISOString(),
          },
        ]);
      }
      setStreamContent('');
      setStreamReasoning('');
      void loadConversations();
      scrollToBottom();
    }
  };

  const renderChatParams = () => (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div style={{ fontSize: 12.5, fontWeight: 600, color: 'var(--pg-text-secondary)' }}>更多选项</div>
      <div>
        <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12.5, marginBottom: 4 }}>
          <span>创意度 (temperature)</span>
          <strong style={{ fontVariantNumeric: 'tabular-nums' }}>{temperature.toFixed(2)}</strong>
        </div>
        <Slider min={0} max={2} step={0.05} value={temperature} onChange={setTemperature} />
      </div>
      <div>
        <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12.5, marginBottom: 6 }}>
          <span>最大回复长度</span>
          <strong style={{ fontVariantNumeric: 'tabular-nums' }}>{maxTokens} tokens</strong>
        </div>
        <Select
          size="small"
          style={{ width: '100%' }}
          value={maxTokens}
          onChange={setMaxTokens}
          options={[1024, 2048, 4096, 8192, 16384, 32768].map((n) => ({ label: `${n} tokens`, value: n }))}
        />
      </div>
      <div>
        <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12.5, marginBottom: 4 }}>
          <span>核采样 (top_p)</span>
          <strong style={{ fontVariantNumeric: 'tabular-nums' }}>{topP.toFixed(2)}</strong>
        </div>
        <Slider min={0.01} max={1} step={0.01} value={topP} onChange={setTopP} />
      </div>
    </div>
  );

  const thinkingLabelMap: Record<typeof thinking, string> = {
    high: '高',
    medium: '中',
    low: '低',
    off: '关闭思考',
  };

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
      {/* Top Sub-Header */}
      <div style={{ height: 56, padding: '0 18px', borderBottom: '1px solid var(--pg-border)', display: 'grid', gridTemplateColumns: '1fr auto 1fr', alignItems: 'center', gap: 8, flexShrink: 0 }}>
        <Space size={6}>
          <Button size="small" type="primary" icon={<PlusOutlined />} onClick={handleNewChat}>新对话</Button>
          <Button size="small" icon={<HistoryOutlined />} onClick={() => setHistoryOpen(true)}>历史</Button>
          <Button size="small" icon={<DownloadOutlined />} disabled={messages.length === 0} onClick={handleExport}>下载</Button>
        </Space>
        <strong style={{ fontSize: 14, textAlign: 'center', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', maxWidth: 320 }}>
          {activeConvId ? conversations.find((c) => c.id === activeConvId)?.title || '对话' : '新对话'}
        </strong>
        <div />
      </div>

      {/* Messages */}
      <div className="pg26-chat-scroll" ref={scrollRef}>
        {messages.length === 0 && !streaming ? (
          <Empty
            description={
              <span>
                开始新对话<br />
                <span style={{ opacity: 0.65, fontSize: 12.5 }}>输入消息后才会保存会话</span>
              </span>
            }
            style={{ marginTop: 110 }}
          />
        ) : (
          <div className="pg26-chat-inner">
            {messages.map((m) => (
              <div key={m.id} className={m.role === 'user' ? 'pg26-msg-user' : 'pg26-msg-assistant'}>
                {m.role === 'assistant' && m.reasoning_content && (
                  <details style={{ marginBottom: 8 }}>
                    <summary style={{ cursor: 'pointer', fontSize: 12.5, opacity: 0.7 }}>深度思考过程</summary>
                    <div className="pg26-reasoning-box">{m.reasoning_content}</div>
                  </details>
                )}
                {m.role === 'user' ? (
                  m.content
                ) : (
                  <ReactMarkdown remarkPlugins={[remarkGfm]}>{m.content}</ReactMarkdown>
                )}
              </div>
            ))}
            {streaming && (
              <div className="pg26-msg-assistant">
                {streamReasoning && (
                  <details open style={{ marginBottom: 8 }}>
                    <summary style={{ cursor: 'pointer', fontSize: 12.5, opacity: 0.7 }}>正在思考...</summary>
                    <div className="pg26-reasoning-box">{streamReasoning}</div>
                  </details>
                )}
                <ReactMarkdown remarkPlugins={[remarkGfm]}>{streamContent || '...'}</ReactMarkdown>
              </div>
            )}
            {lastError && (
              <div
                role="alert"
                style={{
                  padding: '10px 14px',
                  borderRadius: 10,
                  background: 'rgba(239, 68, 68, 0.12)',
                  border: '1px solid rgba(239, 68, 68, 0.35)',
                  color: 'var(--pg-danger)',
                  fontSize: 13,
                  display: 'flex',
                  justifyContent: 'space-between',
                  alignItems: 'center',
                  gap: 10,
                }}
              >
                <span>{lastError}</span>
                <button
                  type="button"
                  onClick={() => setLastError('')}
                  style={{ border: 'none', background: 'transparent', color: 'inherit', cursor: 'pointer', fontSize: 16, lineHeight: 1 }}
                >
                  ×
                </button>
              </div>
            )}
          </div>
        )}
      </div>

      {/* Composer */}
      <div style={{ padding: '10px 18px 16px', borderTop: '1px solid var(--pg-border)', background: 'var(--pg-bg-elev)' }}>
        <div className="pg26-composer" style={{ maxWidth: 820, margin: '0 auto' }}>
          {attachments.length > 0 && (
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', marginBottom: 8 }}>
              {attachments.map((a) => (
                <span key={a.id} className="pg26-chip" style={{ height: 26, fontSize: 11.5 }}>
                  {a.file_name || a.media_type}
                  <button
                    onClick={() => setAttachments((prev) => prev.filter((x) => x.id !== a.id))}
                    style={{ border: 'none', background: 'transparent', color: 'inherit', cursor: 'pointer', padding: 0 }}
                  >
                    ×
                  </button>
                </span>
              ))}
            </div>
          )}

          <textarea
            className="pg26-textarea"
            placeholder="输入问题，Shift + Enter 换行，Enter 发送..."
            value={input}
            onChange={(e) => setInput(e.target.value)}
            style={{ minHeight: 46 }}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault();
                void handleSend();
              }
            }}
          />

          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8, marginTop: 8 }}>
            <Space wrap size={6}>
              <button
                type="button"
                title="上传附件"
                aria-label="上传附件"
                className="pg26-circle-btn"
                onClick={() => setPickerOpen(true)}
              >
                <PlusOutlined />
              </button>
              <Popover
                open={modelPopOpen}
                onOpenChange={setModelPopOpen}
                trigger="click"
                placement="top"
                arrow={false}
                classNames={{ root: 'pg26-pop-reset' }}
                content={
                  <ModelSettingsPanel
                    models={chatModels}
                    activeModel={activeModel}
                    favoriteMids={favoriteModelMids}
                    onSelectModel={setModelMid}
                    onToggleFavorite={(mid) => void toggleFavoriteModel(mid)}
                    onReset={() => {
                      setTemperature(1.0);
                      setMaxTokens(4096);
                      setTopP(0.95);
                    }}
                    onClose={() => setModelPopOpen(false)}
                    renderParams={renderChatParams}
                  />
                }
              >
                <button type="button" className="pg26-chip">
                  <ProviderMark name={activeModel?.provider_name} modelId={activeModel?.model_id} size={16} />
                  <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', maxWidth: 185 }}>
                    {activeModel?.name || '暂无聊天模型'}
                  </span>
                  <DownOutlined style={{ fontSize: 10, opacity: 0.6 }} />
                </button>
              </Popover>
              <Select
                size="small"
                allowClear
                value={skillId}
                onChange={setSkillId}
                style={{ minWidth: 132 }}
                placeholder="选择技能"
                options={skills.filter((s) => s.enabled !== 0).map((s) => ({ label: s.name, value: s.id }))}
              />
              <Popover
                open={thinkPopOpen}
                onOpenChange={setThinkPopOpen}
                trigger="click"
                placement="topLeft"
                arrow={false}
                classNames={{ root: 'pg26-pop-reset' }}
                content={
                  <QuickChoicePopover
                    width={160}
                    value={thinking}
                    onChange={(v) => setThinking(v as typeof thinking)}
                    onClose={() => setThinkPopOpen(false)}
                    options={[
                      { value: 'high', label: '高' },
                      { value: 'medium', label: '中' },
                      { value: 'low', label: '低' },
                      { value: 'off', label: '关闭思考' },
                    ]}
                  />
                }
              >
                <button type="button" className="pg26-chip">
                  <span>思考深度: {thinkingLabelMap[thinking]}</span>
                  <DownOutlined style={{ fontSize: 10, opacity: 0.6 }} />
                </button>
              </Popover>
            </Space>

            {streaming ? (
              <button type="button" className="pg26-cta-blue" style={{ background: 'var(--pg-danger)' }} onClick={() => abortRef.current?.abort()}>
                <StopOutlined /> 停止
              </button>
            ) : (
              <button type="button" className="pg26-cta-blue" disabled={!input.trim() && attachments.length === 0} onClick={() => void handleSend()}>
                <ArrowUpOutlined /> 发送
              </button>
            )}
          </div>
        </div>
      </div>

      <Drawer title="历史会话" open={historyOpen} onClose={() => setHistoryOpen(false)} styles={{ wrapper: { width: 320 } }}>
        {conversations.length === 0 ? (
          <Empty description="暂无历史会话" />
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            {conversations.map((c) => (
              <div
                key={c.id}
                className={`pg26-nav-item ${activeConvId === c.id ? 'is-active' : ''}`}
                onClick={() => void openConversation(c.id)}
              >
                <span className="pg26-nav-label">{c.title}</span>
                <button
                  className="pg26-icon-btn-sm"
                  onClick={async (e) => {
                    e.stopPropagation();
                    await pgApi.deleteConversation(c.id);
                    if (activeConvId === c.id) handleNewChat();
                    await loadConversations();
                  }}
                >
                  <DeleteOutlined style={{ fontSize: 12 }} />
                </button>
              </div>
            ))}
          </div>
        )}
      </Drawer>

      <AssetPickerModal
        open={pickerOpen}
        onClose={() => setPickerOpen(false)}
        mediaFilter="all"
        onConfirm={(selected) => setAttachments((prev) => [...prev, ...selected.filter((s) => !prev.some((p) => p.id === s.id))])}
      />
    </div>
  );
};

export default ChatsView;
