import { useTranslation } from 'react-i18next';
import { resolveContentLang } from '../../utils/language';

export const WORKFLOW_LANG_TABS = ['Claude Code', 'Codex', 'Gemini CLI', 'OpenAI · Ark'] as const;

export interface TerminalTabItem {
  id: string;
  label: string;
  filename: string;
  code: string;
}

export interface RoutingChannelCopyItem {
  id: string;
  label: string;
  region: string;
  latency: string;
  role: string;
}

export interface UsageRowItem {
  time: string;
  model: string;
  keyName: string;
  tokens: string;
  cost: string;
  costNum: number;
  duration: string;
}

export interface PortalCopyBundle {
  nav: {
    home: string;
    models: string;
    docs: string;
    partners: string;
    about: string;
    contact: string;
    login: string;
    register: string;
    dashboard: string;
    searchPlaceholder: string;
    searchTrigger: string;
    themeSwitchTitle: string;
    themeLightLabel: string;
    themeDarkLabel: string;
  };
  footer: {
    tagline: string;
    terms: string;
    privacy: string;
  };
  home: {
    hero: {
      status: string;
      titleLine1: string;
      titleLine2: string;
      subtitle: string;
      primaryCta: string;
      dashboardCta: string;
      secondaryCta: string;
      clients: readonly string[];
    };
    connect: {
      index: string;
      title: string;
      subtitle: string;
      bullets: readonly string[];
      copyBtn: string;
      copiedBtn: string;
      footNote: string;
      tabs: readonly TerminalTabItem[];
    };
    routing: {
      index: string;
      title: string;
      subtitle: string;
      bullets: readonly string[];
      entries: readonly string[];
      hubLabel: string;
      activeNotePrefix: string;
      channels: readonly RoutingChannelCopyItem[];
    };
    usage: {
      index: string;
      title: string;
      subtitle: string;
      bullets: readonly string[];
      liveLabel: string;
      pauseLabel: string;
      resumeLabel: string;
      sampleLabel: string;
      columns: {
        time: string;
        model: string;
        key: string;
        tokens: string;
        cost: string;
        duration: string;
      };
      rows: readonly UsageRowItem[];
      streamPool: readonly UsageRowItem[];
      summaryRequestsLabel: string;
      summaryTotalLabel: string;
      summaryAvgLabel: string;
    };
    capabilities: {
      index: string;
      title: string;
      metrics: readonly { value: string; label: string }[];
      modelCountLabel: string;
      features: readonly { icon: 'wallet' | 'trace' | 'key'; title: string; desc: string }[];
    };
    quickstart: {
      index: string;
      title: string;
      steps: readonly { num: string; title: string; desc: string }[];
    };
    cta: {
      title: string;
      subtitle: string;
      primary: string;
      dashboardCta: string;
      secondary: string;
    };
    railLabels: readonly string[];
  };
  about: {
    title: string;
    subtitle: string;
    primaryCta: string;
    secondaryCta: string;
    statsLabels: {
      models: string;
      providers: string;
      groups: string;
    };
    modalities: {
      index: string;
      title: string;
      items: readonly { title: string; desc: string }[];
    };
    ecosystem: {
      index: string;
      title: string;
      subtitle: string;
    };
    principles: {
      index: string;
      title: string;
      items: readonly { num: string; title: string; desc: string }[];
    };
    cta: {
      title: string;
      subtitle: string;
      primary: string;
      secondary: string;
    };
  };
  partners: {
    title: string;
    subtitle: string;
    primaryCta: string;
    secondaryCta: string;
    tracks: {
      index: string;
      title: string;
      items: readonly {
        num: string;
        title: string;
        desc: string;
        bullets: readonly [string, string];
      }[];
    };
    steps: {
      index: string;
      title: string;
      items: readonly { num: string; title: string; desc: string }[];
    };
    cta: {
      title: string;
      subtitle: string;
      primary: string;
      secondary: string;
    };
  };
  contact: {
    title: string;
    subtitle: string;
    directTitle: string;
    emailLabel: string;
    emailDefaultHint: string;
    phoneLabel: string;
    addressLabel: string;
    addressFallback: string;
    copyBtn: string;
    copiedBtn: string;
    briefCopiedToast: string;
    docsCta: string;
    composerTitle: string;
    topicLabel: string;
    modalityLabel: string;
    scaleLabel: string;
    orgLabel: string;
    orgPlaceholder: string;
    replyLabel: string;
    replyPlaceholder: string;
    noteLabel: string;
    notePlaceholder: string;
    previewLabel: string;
    copyBriefBtn: string;
    mailtoBtn: string;
    topics: readonly { id: 'enterprise' | 'partner' | 'supply' | 'support'; label: string }[];
    modalities: readonly string[];
    scales: readonly string[];
  };
}

const SHARED_TERMINAL_TABS: readonly TerminalTabItem[] = [
  {
    id: 'claude',
    label: 'Claude Code',
    filename: '~/.zshrc',
    code: [
      'export ANTHROPIC_BASE_URL="https://api.laiai.ai"',
      'export ANTHROPIC_AUTH_TOKEN="sk-laiai-xxxxxxxx"',
      'claude',
    ].join('\n'),
  },
  {
    id: 'codex',
    label: 'Codex',
    filename: '~/.codex/config.toml',
    code: [
      'base_url = "https://api.laiai.ai/v1"',
      'api_key  = "sk-laiai-xxxxxxxx"',
      'model    = "gpt-5.4"',
    ].join('\n'),
  },
  {
    id: 'gemini',
    label: 'Gemini CLI',
    filename: '.env',
    code: [
      'GEMINI_API_BASE_URL="https://api.laiai.ai/v1beta"',
      'GEMINI_API_KEY="sk-laiai-xxxxxxxx"',
      'gemini -m gemini-2.5-pro',
    ].join('\n'),
  },
  {
    id: 'openai',
    label: 'OpenAI · Ark',
    filename: 'client.ts',
    code: [
      'const client = new OpenAI({',
      '  baseURL: "https://api.laiai.ai/v1",',
      '  apiKey: process.env.LAIAI_API_KEY,',
      '});',
    ].join('\n'),
  },
];

const SHARED_AUDIT_ROWS: readonly UsageRowItem[] = [
  { time: '14:22:08', model: 'claude-sonnet-4.6', keyName: 'agent-prod', tokens: '18.4k / 2.1k', cost: '$0.0867', costNum: 0.0867, duration: '2.4s' },
  { time: '14:21:45', model: 'gpt-5.4', keyName: 'copilot-dev', tokens: '9.2k / 1.4k', cost: '$0.0385', costNum: 0.0385, duration: '1.8s' },
  { time: '14:20:19', model: 'gemini-2.5-pro', keyName: 'docs-rag', tokens: '32.0k / 3.8k', cost: '$0.0912', costNum: 0.0912, duration: '3.1s' },
  { time: '14:18:52', model: 'seed-audio-1.5', keyName: 'voice-rtc', tokens: '1,240s audio', cost: '$0.0248', costNum: 0.0248, duration: '0.9s' },
  { time: '14:16:11', model: 'seedance-2.0', keyName: 'studio-task', tokens: '1080p · 5s', cost: '$0.1400', costNum: 0.14, duration: 'async' },
];

const SHARED_AUDIT_STREAM_POOL: readonly UsageRowItem[] = [
  { time: '14:22:14', model: 'claude-opus-4.6', keyName: 'arch-review', tokens: '24.6k / 3.2k', cost: '$0.1420', costNum: 0.142, duration: '2.9s' },
  { time: '14:22:19', model: 'seed-audio-1.5', keyName: 'live-voice', tokens: '860s audio', cost: '$0.0172', costNum: 0.0172, duration: '0.7s' },
  { time: '14:22:24', model: 'gpt-5.4-mini', keyName: 'ci-runner', tokens: '6.4k / 980', cost: '$0.0114', costNum: 0.0114, duration: '1.1s' },
  { time: '14:22:30', model: 'deepseek-r1', keyName: 'math-eval', tokens: '14.2k / 4.6k', cost: '$0.0285', costNum: 0.0285, duration: '3.4s' },
  { time: '14:22:35', model: 'seedance-2.0', keyName: 'render-q1', tokens: '1080p · 8s', cost: '$0.2100', costNum: 0.21, duration: 'async' },
  { time: '14:22:41', model: 'gemini-2.5-pro', keyName: 'vision-ocr', tokens: '19.8k / 1.9k', cost: '$0.0562', costNum: 0.0562, duration: '1.9s' },
  { time: '14:22:46', model: 'claude-sonnet-4.6', keyName: 'agent-prod', tokens: '12.1k / 1.6k', cost: '$0.0598', costNum: 0.0598, duration: '1.7s' },
  { time: '14:22:52', model: 'gpt-5.4', keyName: 'copilot-dev', tokens: '11.4k / 2.0k', cost: '$0.0492', costNum: 0.0492, duration: '2.1s' },
];

const ZH_COPY: PortalCopyBundle = {
  nav: {
    home: '首页',
    models: '模型广场',
    docs: '接口文档',
    partners: '生态合作',
    about: '关于我们',
    contact: '联系我们',
    login: '登录',
    register: '立即开始',
    dashboard: '控制台',
    searchPlaceholder: '搜索模型，如 claude / gpt / seed...',
    searchTrigger: '搜索模型',
    themeSwitchTitle: '切换明暗主题',
    themeLightLabel: '亮色',
    themeDarkLabel: '暗色',
  },
  footer: {
    tagline: '全球多模态大模型中转网关',
    terms: '服务条款',
    privacy: '隐私政策',
  },
  home: {
    hero: {
      status: 'Claude Code · Codex · Gemini CLI · Seed-Audio',
      titleLine1: '一个 API Key',
      titleLine2: '接入全球多模态大模型',
      subtitle: 'OpenAI、Anthropic、Gemini 与音视频模型，统一地址直连。',
      primaryCta: '立即开始',
      dashboardCta: '进入控制台',
      secondaryCta: '查看接入方式',
      clients: ['Claude Code', 'Codex', 'Gemini CLI', 'OpenAI SDK'],
    },
    connect: {
      index: '01',
      title: '只改一个地址，工作流照旧',
      subtitle: '保留你熟悉的客户端与 SDK，替换 Base URL 与 Key 即可切换。',
      bullets: [
        '原生兼容 OpenAI、Anthropic 与 Gemini 协议',
        '完整透传流式输出、推理字段与工具调用',
        '文本、语音、图像与视频共用同一套凭证',
      ],
      copyBtn: '复制',
      copiedBtn: '已复制',
      footNote: '零 SDK 改造 · 直接替换 Base URL',
      tabs: SHARED_TERMINAL_TABS,
    },
    routing: {
      index: '02',
      title: '换渠道，不用改配置',
      subtitle: '网关自动完成健康探测与容灾切换，业务代码零感知。',
      bullets: [
        '多区域节点毫秒级故障转移',
        '按模型与分组独立策略调度',
        '主线路恢复后自动平滑回切',
      ],
      entries: ['Messages API', 'Responses API', 'Gemini Native', 'Chat · Audio · Video'],
      hubLabel: '统一调度',
      activeNotePrefix: '当前优选路径：',
      channels: [
        { id: 'sg', label: '新加坡主池', region: 'ap-southeast-1', latency: '28ms', role: '默认主线' },
        { id: 'tyo', label: '东京节点', region: 'ap-northeast-1', latency: '34ms', role: '东亚低延迟' },
        { id: 'sjc', label: '硅谷备池', region: 'us-west-1', latency: '62ms', role: '北美容灾' },
      ],
    },
    usage: {
      index: '03',
      title: '每一次调用，都有据可查',
      subtitle: '按密钥、模型与 Token 维度实时记账，消耗与耗时一目了然。',
      bullets: [
        '输入、输出与缓存命中分开计量',
        '首字延迟与总耗时逐条记录',
        '支持按团队与项目独立签发密钥',
      ],
      liveLabel: '实时',
      pauseLabel: '暂停示例',
      resumeLabel: '继续示例',
      sampleLabel: '示例数据',
      columns: {
        time: '时间',
        model: '模型',
        key: '密钥',
        tokens: 'Token (入/出)',
        cost: '费用',
        duration: '耗时',
      },
      rows: SHARED_AUDIT_ROWS,
      streamPool: SHARED_AUDIT_STREAM_POOL,
      summaryRequestsLabel: '今日请求',
      summaryTotalLabel: '实时合计',
      summaryAvgLabel: '平均首字 410ms',
    },
    capabilities: {
      index: '04',
      title: '为高并发与多模态而建',
      metrics: [
        { value: '<35ms', label: '网关调度开销' },
        { value: '600s', label: '长推理流式保活' },
        { value: '4 模态', label: '文本 · 语音 · 视频 · 视觉' },
      ],
      modelCountLabel: '已接入在线模型',
      features: [
        { icon: 'wallet', title: '统一计费账本', desc: '单账户覆盖全模型，明细随时核对。' },
        { icon: 'trace', title: '全链路 Trace', desc: '每次请求保留状态码与耗时轨迹。' },
        { icon: 'key', title: '分权密钥管控', desc: '按业务隔离额度、模型与有效期。' },
      ],
    },
    quickstart: {
      index: '05',
      title: '三步完成接入',
      steps: [
        { num: '01', title: '注册账号', desc: '邮箱注册即可进入控制台。' },
        { num: '02', title: '创建密钥', desc: '按需配置额度与可用模型组。' },
        { num: '03', title: '替换地址', desc: '将 Base URL 指向 LAIAI 即可调用。' },
      ],
    },
    cta: {
      title: '把所有模型，收敛到一个网关',
      subtitle: '现在创建账号，几分钟内接入全球主流模型。',
      primary: '创建账号',
      dashboardCta: '打开控制台',
      secondary: '浏览模型广场',
    },
    railLabels: ['首页概览', '01 接入', '02 路由', '03 用量', '04 能力', '05 上手', '立即开始'],
  },
  about: {
    title: '稳定的多模态模型入口',
    subtitle: '把全球主流文本、语音与视频接口收敛为一套兼容标准。',
    primaryCta: '浏览模型广场',
    secondaryCta: '联系团队',
    statsLabels: {
      models: '上线模型',
      providers: '上游厂商',
      groups: '计费分组',
    },
    modalities: {
      index: '01',
      title: '四大原生能力域',
      items: [
        { title: '文本与深度推理', desc: '兼容 Chat、Responses 与 Messages。' },
        { title: '实时音频交互', desc: '支持 Seed-Audio 1.5 与语音流式对话。' },
        { title: '异步视频生成', desc: '统一异步任务与状态轮询接口。' },
        { title: '多模态视觉理解', desc: '图文混合与长上下文直接透传。' },
      ],
    },
    ecosystem: {
      index: '02',
      title: '主流厂商原生覆盖',
      subtitle: '同一账户跨厂商调度，随业务场景自由切换。',
    },
    principles: {
      index: '03',
      title: '工程运行原则',
      items: [
        { num: '01', title: '协议原样透传', desc: '不裁剪流式块与扩展字段。' },
        { num: '02', title: '多区冗余兜底', desc: '健康探测异常自动隔离切换。' },
        { num: '03', title: '实时透明记账', desc: '每次调用与账单条目严格对应。' },
      ],
    },
    cta: {
      title: '随时查看接口或试用',
      subtitle: '在控制台生成测试密钥，即刻发起首条请求。',
      primary: '查看接口文档',
      secondary: '浏览模型',
    },
  },
  partners: {
    title: '与生态伙伴共建算力入口',
    subtitle: '面向算力供给方、系统集成商与 AI 产品团队提供轻量对接。',
    primaryCta: '提交合作意向',
    secondaryCta: '查看接口文档',
    tracks: {
      index: '01',
      title: '三类合作方向',
      items: [
        {
          num: '01',
          title: '算力与模型供给',
          desc: '接入稳定合规的区域推理资源与专有模型。',
          bullets: ['标准化上游健康探针', '按实际调用量周期对账'],
        },
        {
          num: '02',
          title: '企业集成交付',
          desc: '为出海团队与 SaaS 应用提供多区域中转底座。',
          bullets: ['分权密钥与独立分组策略', '联合沙箱测试与技术支持'],
        },
        {
          num: '03',
          title: '应用生态联合',
          desc: '为 IDE 插件、Agent 与工作流工具提供预置配置。',
          bullets: ['OpenAI 与 Anthropic 即插兼容', '快速开通测试配额'],
        },
      ],
    },
    steps: {
      index: '02',
      title: '合作对接流程',
      items: [
        { num: '01', title: '需求对齐', desc: '确认接入方向与模型范围。' },
        { num: '02', title: '沙箱联调', desc: '完成密钥、协议与延迟验收。' },
        { num: '03', title: '正式上线', desc: '投入生产并持续监控保障。' },
      ],
    },
    cta: {
      title: '有合作想法，直接沟通',
      subtitle: '填写简短意向，技术团队将在一个工作日内响应。',
      primary: '前往联系我们',
      secondary: '浏览模型广场',
    },
  },
  contact: {
    title: '联系我们',
    subtitle: '商业合作、算力接入或技术咨询，随时与我们取得联系。',
    directTitle: '直接联系',
    emailLabel: '支持邮箱',
    emailDefaultHint: '默认支持通道',
    phoneLabel: '联系电话',
    addressLabel: '服务支持范围',
    addressFallback: '新加坡 · 东京 · 硅谷全天候运维支持',
    copyBtn: '复制',
    copiedBtn: '已复制',
    briefCopiedToast: '简报内容已复制到剪贴板',
    docsCta: '先看接口文档',
    composerTitle: '快速生成沟通简报',
    topicLabel: '咨询类型',
    modalityLabel: '涉及模态',
    scaleLabel: '预估并发量级',
    orgLabel: '团队或公司名称',
    orgPlaceholder: '例如：Acme AI Studio',
    replyLabel: '回复邮箱或联系方式',
    replyPlaceholder: 'name@company.com',
    noteLabel: '补充说明',
    notePlaceholder: '简述目标模型、期望延迟区域或特殊协议需求...',
    previewLabel: '简报预览',
    copyBriefBtn: '复制简报',
    mailtoBtn: '用邮件客户端发送',
    topics: [
      { id: 'enterprise', label: '企业专线与高并发' },
      { id: 'partner', label: '生态与集成合作' },
      { id: 'supply', label: '上游算力供给' },
      { id: 'support', label: '接入技术支持' },
    ],
    modalities: ['文本推理', 'Seed-Audio 语音', '异步视频', '多模态视觉'],
    scales: ['测试与原型', '日均 10万+ Token', '百万级高并发', '私有化评估'],
  },
};

const ZH_TW_COPY: PortalCopyBundle = {
  nav: {
    home: '首頁',
    models: '模型廣場',
    docs: '介面文件',
    partners: '生態合作',
    about: '關於我們',
    contact: '聯絡我們',
    login: '登入',
    register: '立即開始',
    dashboard: '控制台',
    searchPlaceholder: '搜尋模型，如 claude / gpt / seed...',
    searchTrigger: '搜尋模型',
    themeSwitchTitle: '切換明暗主題',
    themeLightLabel: '亮色',
    themeDarkLabel: '暗色',
  },
  footer: {
    tagline: '全球多模態大模型中轉閘道',
    terms: '服務條款',
    privacy: '隱私政策',
  },
  home: {
    hero: {
      status: 'Claude Code · Codex · Gemini CLI · Seed-Audio',
      titleLine1: '一個 API Key',
      titleLine2: '接入全球多模態大模型',
      subtitle: 'OpenAI、Anthropic、Gemini 與音視訊模型，統一位址直連。',
      primaryCta: '立即開始',
      dashboardCta: '進入控制台',
      secondaryCta: '查看接入方式',
      clients: ['Claude Code', 'Codex', 'Gemini CLI', 'OpenAI SDK'],
    },
    connect: {
      index: '01',
      title: '只改一個位址，工作流照舊',
      subtitle: '保留您熟悉的用戶端與 SDK，替換 Base URL 與 Key 即可切換。',
      bullets: [
        '原生相容 OpenAI、Anthropic 與 Gemini 協定',
        '完整透傳串流輸出、推理欄位與工具呼叫',
        '文本、語音、圖像與視訊共用同一套憑證',
      ],
      copyBtn: '複製',
      copiedBtn: '已複製',
      footNote: '零 SDK 改造 · 直接替換 Base URL',
      tabs: SHARED_TERMINAL_TABS,
    },
    routing: {
      index: '02',
      title: '換通路，不用改設定',
      subtitle: '閘道自動完成健康偵測與容災切換，業務程式碼零感知。',
      bullets: [
        '多區域節點毫秒級故障轉移',
        '依模型與分組獨立策略調度',
        '主線路恢復後自動平滑回切',
      ],
      entries: ['Messages API', 'Responses API', 'Gemini Native', 'Chat · Audio · Video'],
      hubLabel: '統一調度',
      activeNotePrefix: '目前優選路徑：',
      channels: [
        { id: 'sg', label: '新加坡主池', region: 'ap-southeast-1', latency: '28ms', role: '預設主線' },
        { id: 'tyo', label: '東京節點', region: 'ap-northeast-1', latency: '34ms', role: '東亞低延遲' },
        { id: 'sjc', label: '矽谷備池', region: 'us-west-1', latency: '62ms', role: '北美容災' },
      ],
    },
    usage: {
      index: '03',
      title: '每一次呼叫，都有據可查',
      subtitle: '依金鑰、模型與 Token 維度即時記帳，消耗與耗時一目瞭然。',
      bullets: [
        '輸入、輸出與快取命中分開計量',
        '首字延遲與總耗時逐條記錄',
        '支援依團隊與專案獨立簽發金鑰',
      ],
      liveLabel: '即時',
      pauseLabel: '暫停範例',
      resumeLabel: '繼續範例',
      sampleLabel: '範例資料',
      columns: {
        time: '時間',
        model: '模型',
        key: '金鑰',
        tokens: 'Token (入/出)',
        cost: '費用',
        duration: '耗時',
      },
      rows: SHARED_AUDIT_ROWS,
      streamPool: SHARED_AUDIT_STREAM_POOL,
      summaryRequestsLabel: '今日請求',
      summaryTotalLabel: '即時合計',
      summaryAvgLabel: '平均首字 410ms',
    },
    capabilities: {
      index: '04',
      title: '為高併發與多模態而建',
      metrics: [
        { value: '<35ms', label: '閘道調度開銷' },
        { value: '600s', label: '長推理串流保活' },
        { value: '4 模態', label: '文本 · 語音 · 視訊 · 視覺' },
      ],
      modelCountLabel: '已接入線上模型',
      features: [
        { icon: 'wallet', title: '統一計費帳本', desc: '單帳戶覆蓋全模型，明細隨時核對。' },
        { icon: 'trace', title: '全鏈路 Trace', desc: '每次請求保留狀態碼與耗時軌跡。' },
        { icon: 'key', title: '分權金鑰管控', desc: '依業務隔離額度、模型與有效期。' },
      ],
    },
    quickstart: {
      index: '05',
      title: '三步完成接入',
      steps: [
        { num: '01', title: '註冊帳號', desc: '信箱註冊即可進入控制台。' },
        { num: '02', title: '建立金鑰', desc: '依需求設定額度與可用模型組。' },
        { num: '03', title: '替換位址', desc: '將 Base URL 指向 LAIAI 即可呼叫。' },
      ],
    },
    cta: {
      title: '把所有模型，收斂到一個閘道',
      subtitle: '現在建立帳號，幾分鐘內接入全球主流模型。',
      primary: '建立帳號',
      dashboardCta: '開啟控制台',
      secondary: '瀏覽模型廣場',
    },
    railLabels: ['首頁概覽', '01 接入', '02 路由', '03 用量', '04 能力', '05 上手', '立即開始'],
  },
  about: {
    title: '穩定的多模態模型入口',
    subtitle: '把全球主流文本、語音與視訊介面收斂為一套相容標準。',
    primaryCta: '瀏覽模型廣場',
    secondaryCta: '聯絡團隊',
    statsLabels: {
      models: '上線模型',
      providers: '上游廠商',
      groups: '計費分組',
    },
    modalities: {
      index: '01',
      title: '四大原生能力域',
      items: [
        { title: '文本與深度推理', desc: '相容 Chat、Responses 與 Messages。' },
        { title: '即時音訊互動', desc: '支援 Seed-Audio 1.5 與語音串流對話。' },
        { title: '非同步視訊生成', desc: '統一非同步任務與狀態輪詢介面。' },
        { title: '多模態視覺理解', desc: '圖文混合與長上下文直接透傳。' },
      ],
    },
    ecosystem: {
      index: '02',
      title: '主流廠商原生覆蓋',
      subtitle: '同一帳戶跨廠商調度，隨業務場景自由切換。',
    },
    principles: {
      index: '03',
      title: '工程運行原則',
      items: [
        { num: '01', title: '協定原樣透傳', desc: '不裁剪串流區塊與擴充欄位。' },
        { num: '02', title: '多區冗餘兜底', desc: '健康偵測異常自動隔離切換。' },
        { num: '03', title: '即時透明記帳', desc: '每次呼叫與帳單條目嚴格對應。' },
      ],
    },
    cta: {
      title: '隨時查看介面或試用',
      subtitle: '在控制台產生測試金鑰，即刻發起首條請求。',
      primary: '查看介面文件',
      secondary: '瀏覽模型',
    },
  },
  partners: {
    title: '與生態夥伴共建算力入口',
    subtitle: '面向算力供給方、系統整合商與 AI 產品團隊提供輕量對接。',
    primaryCta: '提交合作意向',
    secondaryCta: '查看介面文件',
    tracks: {
      index: '01',
      title: '三類合作方向',
      items: [
        {
          num: '01',
          title: '算力與模型供給',
          desc: '接入穩定合規的區域推理資源與專有模型。',
          bullets: ['標準化上游健康探針', '依實際呼叫量週期對帳'],
        },
        {
          num: '02',
          title: '企業整合交付',
          desc: '為出海團隊與 SaaS 應用提供多區域中轉底座。',
          bullets: ['分權金鑰與獨立分組策略', '聯合沙盒測試與技術支援'],
        },
        {
          num: '03',
          title: '應用生態聯合',
          desc: '為 IDE 外掛、Agent 與工作流工具提供預置設定。',
          bullets: ['OpenAI 與 Anthropic 即插相容', '快速開通測試配額'],
        },
      ],
    },
    steps: {
      index: '02',
      title: '合作對接流程',
      items: [
        { num: '01', title: '需求對齊', desc: '確認接入方向與模型範圍。' },
        { num: '02', title: '沙盒聯調', desc: '完成金鑰、協定與延遲驗收。' },
        { num: '03', title: '正式上線', desc: '投入生產並持續監控保障。' },
      ],
    },
    cta: {
      title: '有合作想法，直接溝通',
      subtitle: '填寫簡短意向，技術團隊將在一個工作日內回應。',
      primary: '前往聯絡我們',
      secondary: '瀏覽模型廣場',
    },
  },
  contact: {
    title: '聯絡我們',
    subtitle: '商業合作、算力接入或技術諮詢，隨時與我們取得聯繫。',
    directTitle: '直接聯絡',
    emailLabel: '支援信箱',
    emailDefaultHint: '預設支援通道',
    phoneLabel: '聯絡電話',
    addressLabel: '服務支援範圍',
    addressFallback: '新加坡 · 東京 · 矽谷全天候維運支援',
    copyBtn: '複製',
    copiedBtn: '已複製',
    briefCopiedToast: '簡報內容已複製到剪貼簿',
    docsCta: '先看介面文件',
    composerTitle: '快速產生溝通簡報',
    topicLabel: '諮詢類型',
    modalityLabel: '涉及模態',
    scaleLabel: '預估併發量級',
    orgLabel: '團隊或公司名稱',
    orgPlaceholder: '例如：Acme AI Studio',
    replyLabel: '回覆信箱或聯絡方式',
    replyPlaceholder: 'name@company.com',
    noteLabel: '補充說明',
    notePlaceholder: '簡述目標模型、期望延遲區域或特殊協定需求...',
    previewLabel: '簡報預覽',
    copyBriefBtn: '複製簡報',
    mailtoBtn: '用郵件用戶端傳送',
    topics: [
      { id: 'enterprise', label: '企業專線與高併發' },
      { id: 'partner', label: '生態與整合合作' },
      { id: 'supply', label: '上游算力供給' },
      { id: 'support', label: '接入技術支援' },
    ],
    modalities: ['文本推理', 'Seed-Audio 語音', '非同步視訊', '多模態視覺'],
    scales: ['測試與原型', '日均 10萬+ Token', '百萬級高併發', '私有化評估'],
  },
};

const EN_COPY: PortalCopyBundle = {
  nav: {
    home: 'Home',
    models: 'Models',
    docs: 'Docs',
    partners: 'Partners',
    about: 'About',
    contact: 'Contact',
    login: 'Sign in',
    register: 'Get started',
    dashboard: 'Console',
    searchPlaceholder: 'Search models, e.g. claude / gpt / seed...',
    searchTrigger: 'Search models',
    themeSwitchTitle: 'Toggle theme',
    themeLightLabel: 'Light',
    themeDarkLabel: 'Dark',
  },
  footer: {
    tagline: 'Global Multimodal Model Gateway',
    terms: 'Terms',
    privacy: 'Privacy',
  },
  home: {
    hero: {
      status: 'Claude Code · Codex · Gemini CLI · Seed-Audio',
      titleLine1: 'One API Key',
      titleLine2: 'Every Multimodal Model',
      subtitle: 'Direct unified endpoint for OpenAI, Anthropic, Gemini, audio, and video.',
      primaryCta: 'Get started',
      dashboardCta: 'Open console',
      secondaryCta: 'See how it connects',
      clients: ['Claude Code', 'Codex', 'Gemini CLI', 'OpenAI SDK'],
    },
    connect: {
      index: '01',
      title: 'Change one URL, keep your workflow',
      subtitle: 'Keep your existing CLI tools and SDKs. Swap only the Base URL and key.',
      bullets: [
        'Native OpenAI, Anthropic, and Gemini compatibility',
        'Full pass-through for streaming, reasoning, and tools',
        'Shared credentials across text, audio, and video',
      ],
      copyBtn: 'Copy',
      copiedBtn: 'Copied',
      footNote: 'Zero SDK rewrites · Drop-in Base URL',
      tabs: SHARED_TERMINAL_TABS,
    },
    routing: {
      index: '02',
      title: 'Switch channels without touching config',
      subtitle: 'Automatic health checks and failover happen silently inside the gateway.',
      bullets: [
        'Sub-second multi-region failover',
        'Per-model and per-group routing policies',
        'Automatic recovery when primary links heal',
      ],
      entries: ['Messages API', 'Responses API', 'Gemini Native', 'Chat · Audio · Video'],
      hubLabel: 'Unified Router',
      activeNotePrefix: 'Active route: ',
      channels: [
        { id: 'sg', label: 'Singapore Core', region: 'ap-southeast-1', latency: '28ms', role: 'Primary' },
        { id: 'tyo', label: 'Tokyo Edge', region: 'ap-northeast-1', latency: '34ms', role: 'East Asia' },
        { id: 'sjc', label: 'Silicon Valley', region: 'us-west-1', latency: '62ms', role: 'US Failover' },
      ],
    },
    usage: {
      index: '03',
      title: 'Every request accounted for',
      subtitle: 'Track cost, latency, and token breakdown across keys and models in real time.',
      bullets: [
        'Separate input, output, and cache-hit accounting',
        'TTFT and total latency logged per request',
        'Scoped API keys for each team and project',
      ],
      liveLabel: 'Live',
      pauseLabel: 'Pause stream',
      resumeLabel: 'Resume stream',
      sampleLabel: 'Sample data',
      columns: {
        time: 'Time',
        model: 'Model',
        key: 'Key',
        tokens: 'Tokens (In/Out)',
        cost: 'Cost',
        duration: 'Latency',
      },
      rows: SHARED_AUDIT_ROWS,
      streamPool: SHARED_AUDIT_STREAM_POOL,
      summaryRequestsLabel: 'Today',
      summaryTotalLabel: 'Live total',
      summaryAvgLabel: 'Avg TTFT 410ms',
    },
    capabilities: {
      index: '04',
      title: 'Built for concurrency and multimodality',
      metrics: [
        { value: '<35ms', label: 'Router overhead' },
        { value: '600s', label: 'Long-stream keepalive' },
        { value: '4 Modes', label: 'Text · Audio · Video · Vision' },
      ],
      modelCountLabel: 'Live models indexed',
      features: [
        { icon: 'wallet', title: 'Unified ledger', desc: 'One balance across all vendors with clean logs.' },
        { icon: 'trace', title: 'End-to-end trace', desc: 'Status codes and latency stored per call.' },
        { icon: 'key', title: 'Scoped keys', desc: 'Isolate quotas, allowed models, and expiry.' },
      ],
    },
    quickstart: {
      index: '05',
      title: 'Live in three steps',
      steps: [
        { num: '01', title: 'Create account', desc: 'Sign up with email to open your workspace.' },
        { num: '02', title: 'Issue API key', desc: 'Set budget caps and model group access.' },
        { num: '03', title: 'Point Base URL', desc: 'Route any CLI or SDK through LAIAI.' },
      ],
    },
    cta: {
      title: 'Bring every model into one gateway',
      subtitle: 'Create an account and ship your first request in minutes.',
      primary: 'Create account',
      dashboardCta: 'Open console',
      secondary: 'Browse models',
    },
    railLabels: ['Overview', '01 Connect', '02 Routing', '03 Usage', '04 Capabilities', '05 Quickstart', 'Get started'],
  },
  about: {
    title: 'Reliable multimodal AI ingress',
    subtitle: 'Converging frontier text, speech, and video models behind one clean standard.',
    primaryCta: 'Browse models',
    secondaryCta: 'Contact team',
    statsLabels: {
      models: 'Live Models',
      providers: 'Providers',
      groups: 'Pricing Groups',
    },
    modalities: {
      index: '01',
      title: 'Four native capability domains',
      items: [
        { title: 'Text & reasoning', desc: 'Compatible with Chat, Responses, and Messages.' },
        { title: 'Real-time audio', desc: 'Seed-Audio 1.5 and streaming voice sessions.' },
        { title: 'Async video generation', desc: 'Unified task submission and status polling.' },
        { title: 'Multimodal vision', desc: 'Pass-through vision and long context payloads.' },
      ],
    },
    ecosystem: {
      index: '02',
      title: 'Native upstream coverage',
      subtitle: 'Route across model families under one unified account.',
    },
    principles: {
      index: '03',
      title: 'Engineering principles',
      items: [
        { num: '01', title: 'Faithful protocol', desc: 'No stripped chunks or vendor fields.' },
        { num: '02', title: 'Multi-region resilience', desc: 'Automatic isolation on upstream faults.' },
        { num: '03', title: 'Transparent metering', desc: 'Every call maps cleanly to its ledger row.' },
      ],
    },
    cta: {
      title: 'Ready to inspect the API',
      subtitle: 'Read the quickstart guide or explore supported models.',
      primary: 'Read API docs',
      secondary: 'Browse models',
    },
  },
  partners: {
    title: 'Build AI infrastructure together',
    subtitle: 'Lightweight integration for compute suppliers, system integrators, and AI tools.',
    primaryCta: 'Partner with us',
    secondaryCta: 'Read API docs',
    tracks: {
      index: '01',
      title: 'Three partnership tracks',
      items: [
        {
          num: '01',
          title: 'Compute & Model Supply',
          desc: 'Connect regional inference clusters and specialized endpoints.',
          bullets: ['Standard upstream health probes', 'Usage-verified settlement logs'],
        },
        {
          num: '02',
          title: 'Enterprise Integration',
          desc: 'Deliver reliable multi-region model routing for global teams.',
          bullets: ['Scoped keys and group policies', 'Dedicated sandbox validation'],
        },
        {
          num: '03',
          title: 'Ecosystem Tooling',
          desc: 'Pre-wire IDEs, agents, and developer workflows cleanly.',
          bullets: ['Drop-in OpenAI and Anthropic URLs', 'Fast developer test quotas'],
        },
      ],
    },
    steps: {
      index: '02',
      title: 'Onboarding flow',
      items: [
        { num: '01', title: 'Align scope', desc: 'Confirm model coverage and regions.' },
        { num: '02', title: 'Sandbox verify', desc: 'Validate keys, latency, and payloads.' },
        { num: '03', title: 'Go live', desc: 'Launch with continuous health monitoring.' },
      ],
    },
    cta: {
      title: 'Have an integration in mind',
      subtitle: 'Share a short brief and our engineering team will follow up.',
      primary: 'Contact us',
      secondary: 'Browse models',
    },
  },
  contact: {
    title: 'Contact us',
    subtitle: 'Enterprise routing, partner integrations, or technical questions.',
    directTitle: 'Direct channels',
    emailLabel: 'Support email',
    emailDefaultHint: 'Default support desk',
    phoneLabel: 'Phone',
    addressLabel: 'Operations',
    addressFallback: 'Singapore · Tokyo · Silicon Valley 24/7 Ops',
    copyBtn: 'Copy',
    copiedBtn: 'Copied',
    briefCopiedToast: 'Inquiry brief copied to clipboard',
    docsCta: 'Read API docs',
    composerTitle: 'Compose a quick brief',
    topicLabel: 'Topic',
    modalityLabel: 'Modalities',
    scaleLabel: 'Estimated volume',
    orgLabel: 'Team or company',
    orgPlaceholder: 'e.g. Acme AI Studio',
    replyLabel: 'Reply email or contact',
    replyPlaceholder: 'name@company.com',
    noteLabel: 'Notes',
    notePlaceholder: 'Target models, preferred regions, or protocol needs...',
    previewLabel: 'Brief preview',
    copyBriefBtn: 'Copy brief',
    mailtoBtn: 'Send via email app',
    topics: [
      { id: 'enterprise', label: 'Enterprise & High QPS' },
      { id: 'partner', label: 'Ecosystem Partnership' },
      { id: 'supply', label: 'Compute Supply' },
      { id: 'support', label: 'Technical Support' },
    ],
    modalities: ['Text Reasoning', 'Seed-Audio Speech', 'Async Video', 'Vision'],
    scales: ['Prototype', '100k+ Tokens/day', 'Million+ Scale', 'Dedicated Setup'],
  },
};

const BUNDLES: Record<string, PortalCopyBundle> = {
  zh: ZH_COPY,
  'zh-TW': ZH_TW_COPY,
  en: EN_COPY,
};

export function usePortalCraftCopy() {
  const { i18n } = useTranslation();
  const lang = resolveContentLang(i18n.language);
  const copy = BUNDLES[lang] || ZH_COPY;
  return {
    lang,
    isEn: lang === 'en',
    copy,
  };
}
