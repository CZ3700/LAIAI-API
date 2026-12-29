import './channelControls.css';
import { channelProviderLabel, activateWithKeyboard } from './channelLabels';
import { preferences } from '../../utils/preferences';
import React, { useEffect, useRef, useState } from 'react';
import { parseProbeBody, probeJobs, runProbeQueue, type ProbeJob } from './probeQueue';
import { useParams, useNavigate, useLocation, useSearchParams } from 'react-router-dom';
import { Card, Table, Typography, Tag, Button, Space, message, Row, Col, Divider, Select, Tooltip, Modal, Input, Grid } from 'antd';
import { SyncOutlined, ArrowLeftOutlined, CalculatorOutlined, SettingOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { localizeClassificationName } from '../../utils/language';
import request from '../../utils/request';
import type { Channel } from '../../types';
import { ChannelBillingSimulator } from './components/ChannelBillingSimulator';
import { channelEditPath, channelListPath } from './channelPaths';

const isVolcImageToolMid = (mid: string | null | undefined): boolean =>
  mid === 'vie-en' || mid === 'vir-bg';
const isVolcImageToolModel = (
  m: { mid?: string; model_id?: string } | null | undefined,
): boolean =>
  Boolean(
    m &&
      (isVolcImageToolMid(m.mid) ||
        m.model_id === 'volc_image_enhance' ||
        m.model_id === 'volc_image_remove_bg'),
  );

const { Title, Text } = Typography;

type TestStatus = 'idle' | 'testing' | 'success' | 'error';
interface TestResult {
  status: TestStatus;
  latency?: number;
  message?: string;
  connectionError?: boolean;
  request_data?: any;
  response_data?: any;
  curl_command?: string;
  timestamp?: string;
  matched_rule?: {
    eid?: string;
    target_type?: string;
    upstream_path?: string;
    auth_type?: string;
    is_cascade?: boolean;
    cascade_engine?: string;
    asset_convert?: boolean;
    fast_response?: boolean;
  };
  cascade_preflight?: {
    engine?: string;
    ready?: boolean;
    message?: string;
    crop_480p?: boolean;
    crop_timing?: string;
  };
  entry_path?: string;
  upstream_url?: string;
  upstream_model?: string;
  category?: string;
  scenario?: string;
  task_id?: string;
  log_id?: string;
  invocation_id?: number;
  cost_usd?: string;
  billing_rule_pid?: string;
  billing_detail?: string;
  usage?: {
    prompt_tokens?: number;
    completion_tokens?: number;
    cached_tokens?: number;
    reasoning_tokens?: number;
    total_tokens?: number;
  };
  trace_steps?: Array<{
    step: number;
    stage: string;
    title: string;
    detail: string;
    status: 'pass' | 'error' | 'warn' | 'normal';
  }>;
}

const isImageToolModel = (gModel?: any, rawKey?: string) =>
  isVolcImageToolModel(gModel) ||
  isVolcImageToolMid(gModel?.library_mid) ||
  isVolcImageToolMid(rawKey);

const resolveTestCategory = (gModel?: any, rawKey?: string, ruleCategory?: string) => {
  const cat = ruleCategory || gModel?.type_name || '聊天';
  return cat === '封装' && isImageToolModel(gModel, rawKey) ? '图片' : cat;
};

const parseForwardRuleIds = (raw: unknown): number[] => {
  let list: unknown = raw;
  if (typeof raw === 'string') {
    try {
      list = JSON.parse(raw);
    } catch {
      return [];
    }
  }
  if (!Array.isArray(list)) return [];
  return list
    .map((x) => Number(x))
    .filter((n) => Number.isFinite(n) && n > 0);
};

const isRuleCategoryCompatible = (rule: any, modelCat?: string): boolean => {
  if (!rule) return false;
  return !modelCat || !rule.category || rule.category === modelCat || rule.category === '封装';
};

const resolveEffectiveChannelRule = (
  target: Channel | null,
  modelKey: string,
  gModel: any,
  rMap: Record<number, any>,
) => {
  const actualModelId = gModel?.model_id ? String(gModel.model_id) : String(modelKey);
  const rawModelRuleId = Number(
    target?.model_forward_rules?.[actualModelId] ||
      target?.model_forward_rules?.[String(modelKey)] ||
      0,
  );
  const chModelRuleId = rawModelRuleId > 0 && rMap[rawModelRuleId] ? rawModelRuleId : 0;

  const rawDefaultRuleId = Number(target?.default_forward_rule_id || 0);
  const chDefaultRuleId =
    rawDefaultRuleId > 0 &&
    rMap[rawDefaultRuleId] &&
    isRuleCategoryCompatible(rMap[rawDefaultRuleId], gModel?.type_name)
      ? rawDefaultRuleId
      : 0;

  const globalRuleIds = parseForwardRuleIds(gModel?.forward_rule_ids).filter((rid) => Boolean(rMap[rid]));
  const defaultRuleId = chModelRuleId || chDefaultRuleId || globalRuleIds[0] || 0;
  return { chModelRuleId, chDefaultRuleId, globalRuleIds, defaultRuleId };
};

const PAYLOAD_PLACEHOLDERS: Record<string, string> = {
  图片: '{\n  "prompt": "一只可爱的小猫，高清画质",\n  "size": "1024x1024"\n}',
  视频: '{\n  "prompt": "海浪拍打沙滩，夕阳西下",\n  "resolution": "480p",\n  "duration": 5\n}',
  封装: '{\n  "prompt": "海浪拍打沙滩，夕阳西下",\n  "resolution": "480p",\n  "duration": 5\n}',
  音频: '{\n  "input": "欢迎使用laiai系统",\n  "voice": "alloy"\n}',
};

const videoScenarioToResolution = (scenario?: string): string | undefined => {
  switch (scenario) {
    case 'video_720p':
      return '720p';
    case 'video_1080p':
      return '1080p';
    case 'video_i2v':
      return undefined;
    default:
      return '480p';
  }
};

const videoResolutionToScenario = (resolution?: unknown): string | undefined => {
  if (typeof resolution !== 'string') return undefined;
  switch (resolution.trim().toLowerCase()) {
    case '720p':
      return 'video_720p';
    case '1080p':
      return 'video_1080p';
    case '480p':
      return 'default';
    default:
      return undefined;
  }
};

const getDefaultPayloadTemplate = (category: string, targetType?: string, modelId?: string, scenario?: string) => {
  if (category === '音频' && (targetType === 'volcengine_ark_audio' || /seed-audio-(?!1[.-]0)/i.test(modelId || ''))) {
    return JSON.stringify({
      content: [
        {
          type: 'text',
          text: '女声清晰自然地说道：欢迎体验音频生成。时长约 5 秒，无背景音乐。',
        },
      ],
      output_format: 'wav',
      audio_config: {
        sample_rate: 44100,
      },
      watermark: false,
    }, null, 2);
  }
  if (category === '视频' || category === '封装') {
    return JSON.stringify({
      prompt: '海浪拍打沙滩，夕阳西下',
      resolution: videoScenarioToResolution(scenario) || '480p',
      duration: 5,
    }, null, 2);
  }
  return PAYLOAD_PLACEHOLDERS[category] || '{\n  "messages": [\n    {"role": "user", "content": "你好"}\n  ],\n  "temperature": 0.7\n}';
};

const ChannelTest: React.FC = () => {
    const { t, i18n } = useTranslation();
    const { SCENARIO_LABELS, getAvailableScenarios } = React.useMemo(() => {
        const SCENARIO_LABELS: Record<string, string> = {
          default: t('ui_channels.scenario_default'),
          stream: t('ui_channels.stream_chat'),
          anthropic_messages: t('ui_channels.native_anthropic'),
          gemini_native: t('ui_channels.native_gemini'),
          openai_responses: t('ui_channels.responses_protocol'),
          image_i2i: t('models.feature_tags.image_to_image'),
          video_720p: t('ui_channels.text_to_video', { resolution: '720p' }),
          video_1080p: t('ui_channels.text_to_video', { resolution: '1080p' }),
          video_i2v: t('models.feature_tags.image_to_video'),
          stt: t('ui_channels.transcription'),
        };

        const SCENARIOS_BY_CATEGORY: Record<string, { label: string; value: string }[]> = {
          图片: [
            { label: t('ui_channels.text_to_image'), value: 'default' },
            { label: t('ui_channels.image_transform'), value: 'image_i2i' },
          ],
          视频: [
            { label: t('ui_channels.text_to_video', { resolution: '480p' }), value: 'default' },
            { label: t('ui_channels.text_to_video', { resolution: '720p' }), value: 'video_720p' },
            { label: t('ui_channels.text_to_video', { resolution: '1080p' }), value: 'video_1080p' },
            { label: t('ui_channels.video_transform'), value: 'video_i2v' },
          ],
          封装: [
            { label: t('ui_channels.text_to_video', { resolution: '480p' }), value: 'default' },
            { label: t('ui_channels.text_to_video', { resolution: '720p' }), value: 'video_720p' },
            { label: t('ui_channels.text_to_video', { resolution: '1080p' }), value: 'video_1080p' },
            { label: t('ui_channels.video_transform'), value: 'video_i2v' },
          ],
          音频: [
            { label: t('ui_channels.speech'), value: 'default' },
            { label: t('ui_channels.transcription'), value: 'stt' },
          ],
          向量: [{ label: t('ui_channels.embedding'), value: 'default' }],
          排序: [{ label: t('ui_channels.rerank'), value: 'default' }],
        };

        const DEFAULT_CHAT_SCENARIOS = [
          { label: t('ui_channels.standard_chat'), value: 'default' },
          { label: t('ui_channels.stream_chat'), value: 'stream' },
          { label: t('ui_channels.native_anthropic') + ' (/v1/messages)', value: 'anthropic_messages' },
          { label: t('ui_channels.native_gemini') + ' (/v1beta)', value: 'gemini_native' },
          { label: t('ui_channels.responses_protocol') + ' (/v1/responses)', value: 'openai_responses' },
        ];

        const getAvailableScenarios = (category: string = '聊天') => SCENARIOS_BY_CATEGORY[category] || DEFAULT_CHAT_SCENARIOS;
        return { SCENARIO_LABELS, getAvailableScenarios };
    }, [t]);
    const categoryLabel = (name?: string) => localizeClassificationName({ name: name || 'chat' }, i18n.language, t);
    const screens = Grid.useBreakpoint();
    const isMobile = !screens.lg;
    const params = useParams<{ id: string }>();
    const id = params.id;
    const navigate = useNavigate();
    const location = useLocation();
    const [searchParams] = useSearchParams();
    const adminPath = preferences.getItem('laiai_admin_path') || 'admin';
    const fromEdit = searchParams.get('from') === 'edit' || (location.state as { from?: string } | null)?.from === 'edit';
    const origin = (location.state as { origin?: string } | null)?.origin;
    const [channel, setChannel] = useState<Channel | null>(null);
    const [loading, setLoading] = useState(true);
    const [testStatuses, setTestStatuses] = useState<Record<string, TestResult>>({});
    const [selectedTestModels, setSelectedTestModels] = useState<React.Key[]>([]);
    
    // New states for Rules evaluation
    const [globalModels, setGlobalModels] = useState<Record<string, any>>({});
    const [forwardRules, setForwardRules] = useState<Record<number, any>>({});
    const [selectedRules, setSelectedRules] = useState<Record<string, number>>({});
    const [selectedScenarios, setSelectedScenarios] = useState<Record<string, string>>({});
    const [customPayloads, setCustomPayloads] = useState<Record<string, string>>({});
    const [editingPayloadModel, setEditingPayloadModel] = useState<string | null>(null);
    const [editingPayloadDraft, setEditingPayloadDraft] = useState<string>('');
    
    const [activeModelLog, setActiveModelLog] = useState<string | null>(null);
    const [batchTesting, setBatchTesting] = useState(false);
    const currentRun = useRef<AbortController | null>(null);

    // 高可用子渠道列表相关状态
    const [subChannels, setSubChannels] = useState<Channel[]>([]);
    const [isHaMode, setIsHaMode] = useState<boolean>(false);
    const [expandedRowKeys, setExpandedRowKeys] = useState<React.Key[]>([]);

    // 计费全链路仿真状态
    const [simulatorOpen, setSimulatorOpen] = useState(false);
    const [simModel, setSimModel] = useState<string | undefined>(undefined);

    useEffect(() => {
        let disposed = false;
        setLoading(true);
        setBatchTesting(false);
        setChannel(null);
        setSubChannels([]);
        setSelectedTestModels([]);
        setSelectedScenarios({});
        setCustomPayloads({});
        setEditingPayloadModel(null);
        setSimulatorOpen(false);
        setActiveModelLog(null);
        const fetchChannelData = async () => {
            try {
                // Parallel fetch resources needed for UI mappings (including both listed & repository models)
                const [channelResp, modelsResp, libraryResp, configsResp, rulesResp] = await Promise.all([
                    request.get('/channels') as unknown as Promise<{ data: Channel[] }>,
                    request.get('/models') as unknown as Promise<{ data: any[] }>,
                    request.get('/models', { params: { source: 'library' } }).catch(() => ({ data: [] })) as unknown as Promise<{ data: any[] }>,
                    request.get('/channel-configs') as unknown as Promise<{ data: any[] }>,
                    request.get('/forward-rules') as unknown as Promise<any[]>
                ]);
                if (disposed) return;
                const modMap: Record<string, any> = {};
                [...(libraryResp?.data || []), ...(modelsResp?.data || [])].forEach(m => { 
                    modMap[String(m.model_id)] = m; 
                    if (m.mid) {
                        modMap[String(m.mid)] = m;
                    }
                });
                setGlobalModels(modMap);

                const rMap: Record<number, any> = {};
                rulesResp.forEach(r => { rMap[r.id] = r; });
                setForwardRules(rMap);

                const target = channelResp.data.find(c => c.id === Number(id));
                if (target) {
                    setChannel(target);

                    const isHa = target.provider_type === 'high_availability_group';
                    setIsHaMode(isHa);

                    let subChs: Channel[] = [];
                    if (isHa) {
                        let parsed: any = {};
                        try {
                            parsed = target.config ? (typeof target.config === 'string' ? JSON.parse(target.config) : target.config) : {};
                        } catch {}
                        const subIds: number[] = Array.isArray(parsed.sub_channels) ? parsed.sub_channels.map(Number) : [];
                        const overrides = parsed.upstream_overrides && typeof parsed.upstream_overrides === 'object' ? parsed.upstream_overrides : {};
                        subChs = (configsResp.data || [])
                            .filter((c: any) => subIds.includes(Number(c.id)))
                            .map((c: any) => {
                                const ov = overrides[String(c.id)];
                                const effPriority = ov && typeof ov.priority === 'number' && Number.isFinite(ov.priority) ? ov.priority : Number(c.priority ?? 0);
                                const effWeight = ov && typeof ov.weight === 'number' && Number.isFinite(ov.weight) && ov.weight >= 1 ? ov.weight : Math.max(1, Number(c.weight ?? 1));
                                const effStatus = (c.status ?? 1) !== 1 || ov?.status === 0 ? 0 : 1;
                                return {
                                    ...c,
                                    priority: effPriority,
                                    weight: effWeight,
                                    status: effStatus,
                                };
                            })
                            .sort((a: any, b: any) => {
                                if (b.priority !== a.priority) return b.priority - a.priority;
                                return subIds.indexOf(Number(a.id)) - subIds.indexOf(Number(b.id));
                            });
                        setSubChannels(subChs);
                    }
                    
                    const initialStatuses: Record<string, TestResult> = {};
                    const initSelRules: Record<string, number> = {};
                    
                    target.models.forEach(m => {
                        if (isHa) {
                            subChs.forEach(sc => {
                                initialStatuses[`${m}_${sc.id}`] = { status: 'idle' };
                            });
                        } else {
                            initialStatuses[m] = { status: 'idle' };
                        }

                        const gModel = modMap[String(m)];
                        const { defaultRuleId } = resolveEffectiveChannelRule(target, m, gModel, rMap);
                        if (defaultRuleId > 0) {
                            initSelRules[m] = defaultRuleId;
                        }
                    });
                    setTestStatuses(initialStatuses);
                    setSelectedRules(initSelRules);
                    if (isHa) {
                        setExpandedRowKeys(target.models);
                    }
                } else {
                    message.error(t('ui_channels.channel_not_found'));
                    navigate(channelListPath(adminPath));
                }
            } catch (e) {
                if (!disposed) console.error(e);
            } finally {
                if (!disposed) setLoading(false);
            }
        };
        void fetchChannelData();
        return () => {
            disposed = true;
            currentRun.current?.abort();
            currentRun.current = null;
        };
    }, [id, navigate, adminPath]);

    const activeMembers = subChannels.filter(sc => (sc.status ?? 1) === 1);
    const canTest = !isHaMode || activeMembers.length > 0;
    const runSingleModelTest = async (channelId: number, { key, model, subId }: ProbeJob, signal: AbortSignal) => {
        setTestStatuses(prev => ({ ...prev, [key]: { status: 'testing', timestamp: new Date().toISOString() } }));
        try {
            const gModel = globalModels[String(model)];
            const actualModelId = gModel ? gModel.model_id : model;
            const scenario = selectedScenarios[model];
            const customStr = customPayloads[model];
            const payload = {
                model: actualModelId,
                forward_rule_id: selectedRules[model],
                scenario: scenario && scenario !== 'default' ? scenario : undefined,
                custom_body: customStr?.trim() ? parseProbeBody(customStr) : undefined,
                sub_channel_id: subId,
            };
            const resp = await (request.post(`/channels/${channelId}/test`, payload, {
                timeout: 360000, handleErrorInline: true, signal,
            }) as unknown as Promise<{
                success: boolean; 
                err_msg?: string; 
                latency?: number; 
                request_data?: any; 
                response_data?: any; 
                curl_command?: string;
                matched_rule?: any;
                cascade_preflight?: any;
                entry_path?: string;
                upstream_url?: string;
                upstream_model?: string;
                category?: string;
                scenario?: string;
                task_id?: string;
                log_id?: string;
                invocation_id?: number;
                cost_usd?: string;
                billing_rule_pid?: string;
                billing_detail?: string;
                usage?: any;
                trace_steps?: any[];
            }>);
            if (signal.aborted) return false;
            const { success, err_msg, ...result } = resp;
            setTestStatuses(prev => ({
                ...prev,
                [key]: { ...result, status: success ? 'success' : 'error', message: err_msg, timestamp: new Date().toISOString() },
            }));
            return success;
        } catch (e: any) {
            if (signal.aborted) return false;
            const error = e.response?.data?.error;
            const detail = typeof error === 'string' ? error : error?.message;
            setTestStatuses(prev => ({
                ...prev,
                [key]: {
                    status: 'error',
                    message: detail === 'channel upstream unavailable' ? t('ui_channels.test_disabled') : detail,
                    connectionError: !e.response,
                    timestamp: new Date().toISOString(),
                },
            }));
            return false;
        }
    };

    const startTests = async (models: string[], member?: Channel) => {
        if (currentRun.current || !channel) return;
        const jobs = probeJobs(models, isHaMode ? (member ? [member] : subChannels) : undefined);
        if (!jobs.length) return;
        const controller = new AbortController();
        currentRun.current = controller;
        setBatchTesting(true);
        setActiveModelLog(jobs[0].key);
        try {
            const failed = await runProbeQueue(jobs, controller.signal, job => runSingleModelTest(channel.id, job, controller.signal));
            if (controller.signal.aborted || jobs.length === 1) return;
            if (failed) message.warning(t('ui_channels.probe_failures', { failed, total: jobs.length }));
            else message.success(t('ui_channels.all_succeeded'));
        } finally {
            if (currentRun.current === controller) {
                currentRun.current = null;
                setBatchTesting(false);
            }
        }
    };
    // UI renderer for logs
    const _isLight = document.documentElement.getAttribute('data-theme') !== 'dark';
    const activeLogData = activeModelLog ? testStatuses[activeModelLog] : null;

    let displayLogTarget = activeModelLog || '';
    let displaySubChannelName = '';
    if (activeModelLog && isHaMode) {
        const parts = activeModelLog.split('_');
        if (parts.length >= 2) {
            const modelName = parts.slice(0, -1).join('_');
            const subId = Number(parts[parts.length - 1]);
            displayLogTarget = modelName;
            const sc = subChannels.find(c => c.id === subId);
            if (sc) {
                displaySubChannelName = t('ui_channels.physical_upstream', { name: sc.name });
            }
        }
    }

    const compactQueue = !screens.md;

    const resultMessage = (result: TestResult) => result.connectionError
        ? t('ui_channels.gateway_timeout')
        : result.message || (result.status === 'error' ? t('ui_channels.no_response') : undefined);
    const successLabel = (result: TestResult) => Number.isFinite(result.latency)
        ? t('common.success') + ` (${result.latency} ms)`
        : t('common.success');

    const renderQueueModel = (text: string) => {
        const gModel = globalModels[String(text)];
        if (gModel) {
            return (
                <Space direction="vertical" size={0}>
                    <Text strong>{gModel.name || gModel.model_id}</Text>
                    <Tag color="blue" style={{ fontSize: 10, margin: 0, marginTop: 4, borderRadius: 3 }}>{gModel.model_id}</Tag>
                </Space>
            );
        }
        return <Text strong>{text}</Text>;
    };

    const renderQueueStatus = (record: { model: string }) => {
        if (isHaMode) {
            const statuses = activeMembers.map(sc => testStatuses[`${record.model}_${sc.id}`]?.status);
            if (statuses.every(s => s === 'idle' || !s)) return <Tag color="default" style={{ borderRadius: 3 }}>{t('ui_channels.idle')}</Tag>;
            if (statuses.some(s => s === 'testing')) return <Tag color="processing" icon={<SyncOutlined spin />} style={{ borderRadius: 3 }}>{t('ui_channels.testing')}</Tag>;
            if (statuses.every(s => s === 'success')) return <Tag color="success" style={{ borderRadius: 3 }}>{t('ui_channels.all_succeeded')}</Tag>;
            if (statuses.every(s => s === 'error')) return <Tag color="error" style={{ borderRadius: 3 }}>{t('ui_channels.all_failed')}</Tag>;
            if (statuses.some(s => s === 'error')) {
                const errCount = statuses.filter(s => s === 'error').length;
                return <Tag color="warning" style={{ borderRadius: 3 }}>{t('ui_channels.partly_failed', { total: errCount })}</Tag>;
            }
            return <Tag color="success" style={{ borderRadius: 3 }}>{t('ui_channels.partly_succeeded')}</Tag>;
        }

        const st = testStatuses[record.model];
        if (!st || st.status === 'idle') return <Tag color="default" style={{ borderRadius: 3 }}>{t('ui_channels.idle')}</Tag>;
        if (st.status === 'testing') return <Tag color="processing" icon={<SyncOutlined spin />} style={{ borderRadius: 3 }}>{t('ui_channels.testing')}</Tag>;
        if (st.status === 'success') return <Tag color="success" style={{ borderRadius: 3 }}>{successLabel(st)}</Tag>;
        return (
            <Tooltip title={resultMessage(st)}>
                <Tag color="error" style={{ maxWidth: 150, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', verticalAlign: 'middle', borderRadius: 3 }}>
                    {t('ui_channels.failed_prefix')} {resultMessage(st)}
                </Tag>
            </Tooltip>
        );
    };

    const renderQueueActions = (record: { model: string }) => {
        const gModel = globalModels[String(record.model)];
        const curRuleId = selectedRules[record.model];
        const category = resolveTestCategory(gModel, record.model, curRuleId ? forwardRules[curRuleId]?.category : undefined);
        const scenarioOptions = getAvailableScenarios(category);

        const { chModelRuleId, chDefaultRuleId, globalRuleIds } = resolveEffectiveChannelRule(
            channel,
            record.model,
            gModel,
            forwardRules,
        );
        const ruleOptions: {label: string, value: number}[] = [];
        const addedRuleIds = new Set<number>();
        const pushRuleOption = (rid: number, suffix = '') => {
            if (!rid || addedRuleIds.has(rid)) return;
            const r = forwardRules[rid];
            if (!r) return;
            addedRuleIds.add(rid);
            ruleOptions.push({ label: `${categoryLabel(r.category)} · ${r.name}${suffix}`, value: rid });
        };
        pushRuleOption(chModelRuleId, t('ui_channels.channel_override'));
        pushRuleOption(chDefaultRuleId, t('ui_channels.channel_default'));
        globalRuleIds.forEach((rid) => pushRuleOption(rid));
        if (curRuleId) pushRuleOption(curRuleId);
        const compatOpenAIRule = Object.values(forwardRules).find(
            (r: any) => r && r.is_active !== 0 && r.rule_type === 'openai' && r.category === category,
        );
        if (compatOpenAIRule) pushRuleOption(Number(compatOpenAIRule.id));

        const isAnySubTesting = isHaMode
            ? subChannels.some(sc => testStatuses[`${record.model}_${sc.id}`]?.status === 'testing')
            : testStatuses[record.model]?.status === 'testing';

        return (
            <Space className="channel-test-actions" direction="horizontal" size="small" wrap>
                {/* 1. 先定转发规则：明晰调用协议与网关链路 */}
                {ruleOptions.length > 0 && (
                    <Tooltip title={t('ui_channels.forward_rule_hint')}>
                        <Select disabled={batchTesting}
                            aria-label={t('ui_channels.select_forward_rule') + ' · ' + record.model}
                            size="small"
                            style={compactQueue ? { width: '100%' } : { minWidth: 160 }}
                            placeholder={t('ui_channels.select_forward_rule')}
                            value={curRuleId || undefined}
                            onChange={(val) => {
                                setSelectedRules(prev => ({ ...prev, [record.model]: val }));
                                const nextCat = resolveTestCategory(gModel, record.model, val ? forwardRules[val]?.category : undefined);
                                const nextScenarios = getAvailableScenarios(nextCat);
                                if (!nextScenarios.some(s => s.value === selectedScenarios[record.model])) {
                                    setSelectedScenarios(prev => ({ ...prev, [record.model]: 'default' }));
                                }
                            }}
                            options={ruleOptions}
                            onClick={(e) => e.stopPropagation()}
                        />
                    </Tooltip>
                )}
                {/* 2. 再选规则分类下的业务场景预设 */}
                <Tooltip title={t('ui_channels.preset_for', { category: categoryLabel(category) })}>
                    <Select disabled={batchTesting}
                        aria-label={t('channels.simulator.presets') + ' · ' + record.model}
                        size="small"
                        style={compactQueue ? { width: '100%' } : { minWidth: 140 }}
                        placeholder={t('channels.simulator.presets')}
                        value={selectedScenarios[record.model] || 'default'}
                        onChange={(val) => {
                            setSelectedScenarios(prev => ({ ...prev, [record.model]: val }));
                            if (category === '视频' || category === '封装') {
                                const nextRes = videoScenarioToResolution(val);
                                if (nextRes) {
                                    setCustomPayloads(prev => {
                                        const raw = prev[record.model];
                                        if (!raw || !raw.trim()) return prev;
                                        try {
                                            const parsed = JSON.parse(raw);
                                            if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
                                                return {
                                                    ...prev,
                                                    [record.model]: JSON.stringify({ ...parsed, resolution: nextRes }, null, 2),
                                                };
                                            }
                                        } catch {
                                            // Keep unparsable draft untouched for manual edit
                                        }
                                        return prev;
                                    });
                                }
                            }
                        }}
                        options={scenarioOptions}
                        onClick={(e) => e.stopPropagation()}
                    />
                </Tooltip>
                {/* 3. 微调请求入参 */}
                <Tooltip title={customPayloads[record.model] ? t('ui_channels.edit_payload') : t('ui_channels.customize_request')}>
                    <Button
                        aria-label={(customPayloads[record.model] ? t('ui_channels.edit_payload') : t('ui_channels.customize_request')) + ' · ' + record.model}
                        size="small"
                        type={customPayloads[record.model] ? 'primary' : 'default'}
                        icon={<SettingOutlined />}
                        onClick={(e) => {
                            e.stopPropagation();
                            const existing = customPayloads[record.model];
                            const selectedTargetType = curRuleId ? forwardRules[curRuleId]?.parsedConfig?.target_type : undefined;
                            setEditingPayloadDraft(existing && existing.trim() ? existing : getDefaultPayloadTemplate(category, selectedTargetType, gModel?.model_id || record.model, selectedScenarios[record.model]));
                            setEditingPayloadModel(record.model);
                        }}
                    />
                </Tooltip>
                {/* 4. 发起拨测 */}
                <Button
                    size="small"
                    type="dashed"
                    loading={isAnySubTesting}
                    disabled={batchTesting || !canTest}
                    onClick={(e) => {
                        e.stopPropagation();
                        void startTests([record.model]);
                    }}
                >
                    {isHaMode ? t('ui_channels.test_all') : t('ui_channels.run_test')}
                </Button>
            </Space>
        );
    };

    const handleBackAction = () => {
        if (fromEdit && id) {
            navigate(channelEditPath(adminPath, id), origin ? { state: { from: origin } } : undefined);
        } else {
            navigate(channelListPath(adminPath));
        }
    };

    return (
        <Card className="channel-local channel-test" bordered={false} styles={{ body: { padding: isMobile ? 12 : 24 } }}>
            <div style={{ marginBottom: isMobile ? 16 : 24, display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 12 }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
                    <Button icon={<ArrowLeftOutlined />} onClick={handleBackAction}>
                        {fromEdit ? t('ui_channels.back_edit') : t('tokens.back_to_list')}
                    </Button>
                    <div>
                        <Title level={3} style={{ margin: 0 }}>
                            {channel?.name ? t('ui_channels.logs_for', { name: channel.name }) : t('ui_channels.channel_logs')}
                        </Title>
                        {channel?.base_url && (
                            <Text type="secondary" style={{ marginTop: 2, display: 'block', fontSize: 12 }}>
                                {t('ui_channels.base_url', { url: channel.base_url })}
                            </Text>
                        )}
                    </div>
                </div>
                <Button
                    type="primary"
                    icon={<CalculatorOutlined />}
                    onClick={() => {
                        const targetModel = displayLogTarget
                            ? (globalModels[displayLogTarget]?.model_id || displayLogTarget)
                            : undefined;
                        setSimModel(targetModel);
                        setSimulatorOpen(true);
                    }}
                >
                    {t('channels.simulate_billing', '计费全链路仿真')}
                </Button>
            </div>
            
            <Row gutter={24}>
                {/* Left Panel: Models Table */}
                <Col xs={24} lg={12} xl={14} style={{ marginBottom: 24 }}>
                    <Card size="small" title={t('ui_channels.test_queue')} extra={
                        <Button type="primary" onClick={() => void startTests(selectedTestModels.map(String))} disabled={!selectedTestModels.length || batchTesting || !canTest} loading={batchTesting}>
                            {batchTesting ? t('ui_channels.batch_testing') : t('ui_channels.test_selected', { total: selectedTestModels.length })}
                        </Button>
                    }>
                       <Table
                            dataSource={channel?.models.map(m => ({ model: m })) || []}
                            rowKey="model"
                            loading={loading}
                            pagination={false}
                            scroll={compactQueue ? { y: 'max(300px, 55vh)' } : { x: 'max-content', y: 'calc(100vh - 350px)' }}
                            onRow={(record) => {
                                const isActiveRow = !isHaMode && activeModelLog === record.model;
                                return {
                                    tabIndex: 0,
                                    onKeyDown: activateWithKeyboard,
                                    onClick: () => {
                                    if (isHaMode && activeMembers.length > 0) {
                                        setActiveModelLog(`${record.model}_${activeMembers[0].id}`);
                                        } else {
                                            setActiveModelLog(record.model);
                                        }
                                    },
                                    style: {
                                        cursor: 'pointer',
                                        background: isActiveRow
                                        ? 'var(--ui-tint)'
                                            : undefined,
                                    }
                                };
                            }}
                            rowSelection={{
                                getCheckboxProps: record => ({ 'aria-label': record.model, disabled: batchTesting || !canTest }),
                                selectedRowKeys: selectedTestModels,
                                onChange: (newSelectedRowKeys) => setSelectedTestModels(newSelectedRowKeys),
                            }}
                            expandable={isHaMode ? {
                                expandedRowKeys: expandedRowKeys,
                                onExpandedRowsChange: (keys) => setExpandedRowKeys(keys as React.Key[]),
                                expandedRowRender: (record) => {
                                    return (
                                        <div style={{ padding: '8px 12px', background: _isLight ? 'rgba(0,0,0,0.01)' : 'rgba(255,255,255,0.01)', borderRadius: 6, border: _isLight ? '1px dashed rgba(0,0,0,0.08)' : '1px dashed rgba(255,255,255,0.08)' }}>
                                            <div style={{ fontSize: 11, color: 'var(--text-secondary)', marginBottom: 6, fontWeight: 'bold' }}>
                                                {t('ui_channels.sub_test_queue')} ({subChannels.length})
                                            </div>
                                            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                                                {subChannels.map(sc => {
                                                    const statusKey = `${record.model}_${sc.id}`;
                                                    const st = testStatuses[statusKey];
                                                    const isTesting = st?.status === 'testing';
                                                    
                                                    return (
                                                        <div
                                                            className="channel-test-subrow"
                                                            key={sc.id} 
                                                            onClick={(e) => {
                                                                e.stopPropagation();
                                                                setActiveModelLog(statusKey);
                                                            }}
                                                            style={{ 
                                                                display: 'flex', 
                                                                justifyContent: 'space-between', 
                                                                alignItems: 'center', 
                                                                padding: '6px 12px', 
                                                                background: activeModelLog === statusKey ? (_isLight ? 'rgba(22,119,255,0.08)' : 'rgba(22,119,255,0.15)') : 'transparent', 
                                                                border: activeModelLog === statusKey ? '1px solid #91caff' : (_isLight ? '1px solid #e5e4e7' : '1px solid rgba(255,255,255,0.08)'),
                                                                borderRadius: 6,
                                                                cursor: 'pointer',
                                                                transition: 'all 0.15s'
                                                            }}
                                                        >
                                                            <div style={{ display: 'flex', alignItems: 'center', gap: 8, flex: 1, minWidth: 0, flexWrap: 'wrap' }}>
                                                                <button type="button" className="channel-test-log" aria-label={t('ui_channels.channel_logs') + ' · ' + sc.name}>
                                                                    {sc.name}
                                                                </button>
                                                                <span style={{ fontSize: 10, color: 'var(--text-secondary)', whiteSpace: 'nowrap' }}>
                                                                    {sc.provider_type ? `(${channelProviderLabel({ name: sc.provider_type }, i18n.language, t)})` : ''} {(sc as any).yid ? `YID: ${(sc as any).yid}` : `ID: ${sc.id}`}
                                                                </span>
                                                                {(sc as any).status !== undefined && (sc as any).status !== 1 && (
                                                                    <Tag color="error" style={{ margin: 0, fontSize: 10, borderRadius: 4 }}>{t('common.disabled')}</Tag>
                                                                )}
                                                                <Space size={4} style={{ marginLeft: 8 }}>
                                                                    <Tag color="cyan" style={{ margin: 0, fontSize: 10, borderRadius: 4 }}>{t('ui_channels.rate_prefix')} {(sc as any).rate ?? 1}x</Tag>
                                                                    <Tag color="blue" style={{ margin: 0, fontSize: 10, borderRadius: 4 }}>{t('ui_channels.priority_prefix')} {(sc as any).priority ?? 0}</Tag>
                                                                    <Tag color="cyan" style={{ margin: 0, fontSize: 10, borderRadius: 4 }}>{t('ui_channels.weight_prefix')} {(sc as any).weight ?? 1}</Tag>
                                                                </Space>
                                                            </div>
                                                            
                                                            <Space size={8} style={{ flexShrink: 0 }}>
                                                                {!st || st.status === 'idle' ? (
                                                                    <Tag color="default" style={{ margin: 0, fontSize: 10, borderRadius: 3 }}>{t('ui_channels.idle')}</Tag>
                                                                ) : isTesting ? (
                                                                    <Tag color="processing" icon={<SyncOutlined spin />} style={{ margin: 0, fontSize: 10, borderRadius: 3 }}>{t('ui_channels.testing')}</Tag>
                                                                ) : st.status === 'success' ? (
                                                                    <Tag color="success" style={{ margin: 0, fontSize: 10, borderRadius: 3 }}>{successLabel(st)}</Tag>
                                                                ) : (
                                                                    <Tooltip title={resultMessage(st)}>
                                                                        <Tag color="error" style={{ margin: 0, fontSize: 10, borderRadius: 3, maxWidth: 120, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                                                            {t('ui_channels.failed_prefix')} {resultMessage(st)}
                                                                        </Tag>
                                                                    </Tooltip>
                                                                )}
                                                                
                                                                <Button
                                                                    size="small"
                                                                    type="dashed"
                                                                    style={{ fontSize: 11 }}
                                                                    loading={isTesting}
                                                                    disabled={batchTesting || (sc.status ?? 1) !== 1}
                                                                    onClick={(e) => {
                                                                        e.stopPropagation();
                                                                        void startTests([record.model], sc);
                                                                    }}
                                                                >
                                                                    {t('ui_channels.run_test')}
                                                                </Button>
                                                            </Space>
                                                        </div>
                                                    );
                                                })}
                                            </div>
                                        </div>
                                    );
                                },
                                rowExpandable: () => true,
                                defaultExpandAllRows: true,
                            } : undefined}
                            columns={[{
                                title: t('ui_channels.connected_model'),
                                dataIndex: 'model',
                                key: 'model',
                                render: (text, record) => compactQueue ? (
                                    <div className="channel-test-queue-item">
                                        {renderQueueModel(text)}
                                        {renderQueueStatus(record)}
                                        {renderQueueActions(record)}
                                    </div>
                                ) : renderQueueModel(text),
                            }, ...(compactQueue ? [] : [
                                { title: t('ui_channels.test_status'), key: 'status', render: (_: unknown, record: { model: string }) => renderQueueStatus(record) },
                                { title: t('common.actions'), key: 'action', render: (_: unknown, record: { model: string }) => renderQueueActions(record) },
                            ])]}
                        />
                    </Card>
                </Col>

                {/* Right Panel: Data Layout Rendering */}
                <Col xs={24} lg={12} xl={10}>
                    <Card size="small" title={activeModelLog ? t('ui_channels.trace_for', { model: globalModels[String(displayLogTarget)]?.model_id || displayLogTarget, upstream: displaySubChannelName }) : t('ui_channels.request_trace')}>
                        {!activeModelLog ? (
                            <div style={{ padding: isMobile ? 24 : 40, textAlign: 'center', color: '#666', display: 'flex', flexDirection: 'column', justifyContent: 'center', height: isMobile ? 240 : 'calc(100vh - 350px)' }}>
                                <div style={{ fontSize: 16, marginBottom: 12 }}>{t('ui_channels.trace_idle')}</div>
                                <div>{t('ui_channels.trace_hint')}</div>
                            </div>
                        ) : (
                            <div style={{
                                backgroundColor: '#1e1e1e',
                                color: '#d4d4d4',
                                padding: isMobile ? 12 : 16,
                                borderRadius: 8,
                                minHeight: isMobile ? 280 : 'calc(100vh - 310px)',
                                maxHeight: isMobile ? 460 : 'calc(100vh - 310px)',
                                overflowY: 'auto',
                                fontFamily: 'monospace',
                                fontSize: 13,
                            }}>
                                <div style={{ marginBottom: 16, color: '#4ec9b0', fontWeight: 'bold' }}>
                                    {`[${activeLogData?.timestamp || t('ui_channels.outside_queue')}]`} {t('ui_channels.target')}: {globalModels[String(displayLogTarget)]?.model_id || displayLogTarget}{displaySubChannelName}
                                </div>
                                
                                {activeLogData?.status === 'idle' && (
                                    <div style={{ color: '#ce9178' }}>{t('ui_channels.no_exchange')}</div>
                                )}
                                
                                {activeLogData?.status === 'testing' && (
                                    <div style={{ color: '#569cd6' }}>{t('ui_channels.connecting')}
                                      <span style={{ color: '#9cdcfe', paddingLeft: 8, fontSize: 12 }}>{t('ui_channels.async_wait')}</span>
                                    </div>
                                )}

                                {(activeLogData?.status === 'success' || activeLogData?.status === 'error') && (
                                    <>
                                        {/* 命中的转发规则元信息徽章 */}
                                        {activeLogData.matched_rule && (
                                            <div style={{ marginBottom: 12, display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                                                <Tag color="purple">{t('ui_channels.protocol_label')} {activeLogData.matched_rule.target_type || 'openai'}</Tag>
                                                <Tag color="cyan">{t('ui_channels.auth')} {activeLogData.matched_rule.auth_type || 'bearer'}</Tag>
                                                {activeLogData.entry_path && (
                                                    <Tag color="geekblue">{t('ui_channels.entry')} {activeLogData.entry_path}</Tag>
                                                )}
                                                {activeLogData.matched_rule.upstream_path && (
                                                    <Tag color="blue">{t('ui_channels.upstream_label')} {activeLogData.matched_rule.upstream_path}</Tag>
                                                )}
                                                {activeLogData.matched_rule.is_cascade && (
                                                    <Tag color="magenta">{t('ui_channels.cascade')} {activeLogData.matched_rule.cascade_engine}</Tag>
                                                )}
                                                {activeLogData.matched_rule.asset_convert && (
                                                    <Tag color="orange">{t('ui_channels.asset_conversion')}</Tag>
                                                )}
                                                {activeLogData.scenario && (
                                                    <Tag color="green">{t('ui_channels.scenario')} {SCENARIO_LABELS[activeLogData.scenario] || activeLogData.scenario}</Tag>
                                                )}
                                            </div>
                                        )}

                                        {/* 链路解包分步跟踪 */}
                                        {Array.isArray(activeLogData.trace_steps) && activeLogData.trace_steps.length > 0 && (
                                            <div style={{ marginBottom: 14, padding: '10px 12px', borderRadius: 6, background: '#252526', border: '1px solid #333' }}>
                                                <div style={{ color: '#4ec9b0', fontSize: 12, fontWeight: 600, marginBottom: 8 }}>
                                                    {t('ui_channels.trace_header')} ({categoryLabel(activeLogData.category)})
                                                </div>
                                                <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                                                    {activeLogData.trace_steps.map((st) => (
                                                        <div key={st.step} style={{ display: 'flex', gap: 8, alignItems: 'flex-start', fontSize: 12 }}>
                                                            <span style={{ color: st.status === 'error' ? '#ff7875' : '#73d13d', fontWeight: 700, flexShrink: 0 }}>
                                                                [{st.step}] {st.status === 'error' ? '✗' : '✓'}
                                                            </span>
                                                            <div style={{ minWidth: 0 }}>
                                                                <span style={{ color: '#9cdcfe', fontWeight: 600 }}>{st.title}: </span>
                                                                <span style={{ color: '#d4d4d4', wordBreak: 'break-all' }}>{st.detail}</span>
                                                            </div>
                                                        </div>
                                                    ))}
                                                </div>
                                            </div>
                                        )}

                                        {/* 统一计费与使用日志摘要 */}
                                        {(activeLogData.log_id || activeLogData.cost_usd !== undefined) && (
                                            <div style={{ marginBottom: 12, padding: '8px 12px', borderRadius: 6, background: '#252526', border: '1px solid #333', fontSize: 12 }}>
                                                <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12, alignItems: 'center' }}>
                                                    {activeLogData.cost_usd !== undefined && (
                                                        <span>
                                                            <span style={{ color: '#8c8c8c' }}>{t('ui_channels.actual_charge')} </span>
                                                            <strong style={{ color: '#ffd666' }}>${activeLogData.cost_usd}</strong>
                                                        </span>
                                                    )}
                                                    {activeLogData.billing_rule_pid && (
                                                        <span>
                                                            <span style={{ color: '#8c8c8c' }}>{t('ui_channels.billing_rule')} </span>
                                                            <code style={{ color: '#9cdcfe' }}>{activeLogData.billing_rule_pid}</code>
                                                        </span>
                                                    )}
                                                    {activeLogData.log_id && (
                                                        <span>
                                                            <span style={{ color: '#8c8c8c' }}>{t('ui_channels.usage_log')} </span>
                                                            <code style={{ color: '#73d13d' }}>{activeLogData.log_id}</code>
                                                        </span>
                                                    )}
                                                </div>
                                                {activeLogData.billing_detail && (
                                                    <div style={{ color: '#aaa', marginTop: 4 }}>{activeLogData.billing_detail}</div>
                                                )}
                                            </div>
                                        )}

                                        {/* 级联阶段二预检提示 */}
                                        {activeLogData.cascade_preflight && (
                                            <div style={{
                                                marginBottom: 12,
                                                padding: '6px 12px',
                                                borderRadius: 6,
                                                background: activeLogData.cascade_preflight.ready ? 'rgba(82, 196, 26, 0.15)' : 'rgba(250, 173, 20, 0.15)',
                                                border: `1px solid ${activeLogData.cascade_preflight.ready ? '#52c41a' : '#faad14'}`
                                            }}>
                                                <div style={{ fontSize: 12, color: activeLogData.cascade_preflight.ready ? '#73d13d' : '#ffc53d', fontWeight: 600 }}>
                                                    {activeLogData.cascade_preflight.ready ? '✓' : '⚠'} {t('ui_channels.cascade_check')} {activeLogData.cascade_preflight.message}
                                                </div>
                                                <div style={{ fontSize: 11, color: '#aaa', marginTop: 2 }}>
                                                    {t('ui_channels.crop_480')} {activeLogData.cascade_preflight.crop_480p ? t('common.on') : t('common.off')} {t('ui_channels.timing')} {activeLogData.cascade_preflight.crop_timing}
                                                </div>
                                            </div>
                                        )}

                                        {/* 排查诊断建议 */}
                                        {activeLogData.status === 'error' && (
                                            <div style={{ marginTop: 8, marginBottom: 16, padding: '8px 12px', borderRadius: 6, background: 'rgba(245, 34, 45, 0.15)', border: '1px solid #ff4d4f' }}>
                                                <div style={{ color: '#ff7875', fontWeight: 'bold', fontSize: 12, marginBottom: 4 }}>{t('ui_channels.troubleshooting')}</div>
                                                <div style={{ color: '#ffccc7', fontSize: 12 }}>
                                                    {activeLogData.response_data?._upstream_status === 404 && t('ui_channels.http404')}
                                                    {activeLogData.response_data?._upstream_status === 401 && t('ui_channels.http401')}
                                                    {activeLogData.response_data?._upstream_status === 400 && t('ui_channels.http400')}
                                                    {activeLogData.response_data?._upstream_status === 403 && t('ui_channels.http403')}
                                                    {(!activeLogData.response_data?._upstream_status || ![400, 401, 403, 404].includes(activeLogData.response_data?._upstream_status)) && (resultMessage(activeLogData) || t('ui_channels.no_response'))}
                                                </div>
                                            </div>
                                        )}

                                        <div style={{ color: '#9cdcfe', marginTop: 8 }}>{t('ui_channels.outgoing')}</div>
                                        <div style={{ borderLeft: '3px solid #569cd6', marginTop: 8, marginBottom: 24, background: '#252526', padding: 12 }}>
                                           <pre style={{ margin: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>
                                                {JSON.stringify(activeLogData.request_data || {}, null, 2)}
                                           </pre>
                                        </div>

                                        {activeLogData.curl_command && (
                                            <>
                                                <div style={{ color: '#ce9178', marginTop: 8 }}>{t('ui_channels.curl')}</div>
                                                <div style={{ borderLeft: '3px solid #ce9178', marginTop: 8, marginBottom: 24, background: '#252526', padding: 12 }}>
                                                   <pre style={{ margin: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>
                                                         {activeLogData.curl_command}
                                                   </pre>
                                                </div>
                                            </>
                                        )}

                                        {/* 流式聚合文本展示 */}
                                        {activeLogData.response_data?.stream && activeLogData.response_data?.text && (
                                            <>
                                                <div style={{ color: '#6a9955', marginTop: 8 }}>{t('ui_channels.streamed_reply')}</div>
                                                <div style={{ borderLeft: '3px solid #6a9955', marginTop: 8, marginBottom: 16, background: '#252526', padding: 12, color: '#ececec', whiteSpace: 'pre-wrap', maxHeight: 200, overflowY: 'auto' }}>
                                                    {activeLogData.response_data.text}
                                                </div>
                                            </>
                                        )}

                                        <div style={{ color: activeLogData.status === 'success' ? '#6a9955' : '#f44336' }}>
                                            {t('ui_channels.incoming')}
                                            {(Number.isFinite(activeLogData.latency) || Boolean(activeLogData.response_data?._upstream_status)) && (
                                                <span style={{ marginLeft: 8, background: '#333', padding: '2px 8px', borderRadius: 4 }}>
                                                    {[
                                                        Number.isFinite(activeLogData.latency) && `${t('ui_channels.latency')} ${activeLogData.latency} ms`,
                                                        activeLogData.response_data?._upstream_status && `HTTP ${activeLogData.response_data._upstream_status}`,
                                                    ].filter(Boolean).join(' · ')}
                                                </span>
                                            )}
                                        </div>
                                        <div style={{ borderLeft: `3px solid ${activeLogData.status === 'success' ? '#6a9955' : '#f44336'}`, marginTop: 8, background: '#252526', padding: 12 }}>
                                           <pre style={{ margin: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>
                                                {JSON.stringify(activeLogData.response_data || { intercept_err: resultMessage(activeLogData) }, null, 2)}
                                           </pre>
                                        </div>
                                    </>
                                )}
                            </div>
                        )}
                    </Card>
                </Col>
            </Row>

            <ChannelBillingSimulator
                open={simulatorOpen}
                onClose={() => setSimulatorOpen(false)}
                channelId={channel?.id || Number(id)}
                channelName={channel?.name}
                channelData={channel}
                initialModel={simModel}
            />

            <Modal
                className="channel-dialog"
                title={t('ui_channels.edit_test_payload', { model: editingPayloadModel || '' })}
                open={!!editingPayloadModel}
                onCancel={() => setEditingPayloadModel(null)}
                footer={[
                    <Button
                        key="reset"
                        disabled={!editingPayloadModel || !customPayloads[editingPayloadModel]}
                        onClick={() => {
                            if (editingPayloadModel) {
                                setCustomPayloads(prev => {
                                    const next = { ...prev };
                                    delete next[editingPayloadModel];
                                    return next;
                                });
                            }
                            setEditingPayloadModel(null);
                        }}
                    >
                        {t('common.restore_defaults')}
                    </Button>,
                    <Button key="cancel" onClick={() => setEditingPayloadModel(null)}>
                        {t('common.cancel')}
                    </Button>,
                    <Button
                        key="ok"
                        type="primary"
                        onClick={() => {
                            if (editingPayloadModel) {
                                const val = editingPayloadDraft.trim();
                                if (val) {
                                    let parsed: any;
                                    try {
                                    parsed = parseProbeBody(val);
                                    } catch {
                                        message.error(t('ui_channels.invalid_json'));
                                        return;
                                    }
                                    setCustomPayloads(prev => ({ ...prev, [editingPayloadModel]: editingPayloadDraft }));
                                    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
                                        const mappedScenario = videoResolutionToScenario(parsed.resolution);
                                        if (mappedScenario && selectedScenarios[editingPayloadModel] !== 'video_i2v') {
                                            setSelectedScenarios(prev => ({ ...prev, [editingPayloadModel]: mappedScenario }));
                                        }
                                    }
                                } else {
                                    setCustomPayloads(prev => {
                                        const next = { ...prev };
                                        delete next[editingPayloadModel];
                                        return next;
                                    });
                                }
                            }
                            setEditingPayloadModel(null);
                        }}
                    >
                        {t('common.save')}
                    </Button>,
                ]}
                destroyOnClose
            >
                <div style={{ marginBottom: 8, fontSize: 12, color: 'var(--text-secondary)' }}>
                    {t('ui_channels.edit_json_hint')}
                </div>
                <Input.TextArea
                    aria-label={t('ui_channels.edit_test_payload', { model: editingPayloadModel || '' })}
                    rows={8}
                    value={editingPayloadDraft}
                    onChange={(e) => setEditingPayloadDraft(e.target.value)}
                    style={{ fontFamily: 'monospace', fontSize: 12 }}
                />
            </Modal>
        </Card>
    );
};

export default ChannelTest;
