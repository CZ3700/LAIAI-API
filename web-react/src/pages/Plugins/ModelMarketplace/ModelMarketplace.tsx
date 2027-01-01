import { catalogueSymbol, marketplaceAmount } from '../../../utils/catalogueCurrency';
import React, { useState, useEffect, useLayoutEffect, useMemo, useRef } from 'react';
import { getAnnouncementLabel, getAnnouncementDisplayTime } from '../../../utils/announcement';
import { modelMatchesKeyword } from '../../../utils/modelKeywordMatch';
import { usePublicAnnouncements } from './usePublicAnnouncements';
import {
  ArrowDownAZ, Bell, Check, ChevronDown, Copy, Image as ImageIcon, Video,
  AudioLines, Type, Cuboid, ListOrdered, Code, LayoutGrid, Sparkles, Clock, Info,
  Store, PanelLeft, Search, SlidersHorizontal, List as ListIcon, Settings2, X, Tags, Boxes,
} from 'lucide-react';
import PortalLayout from '../../Portal/PortalLayout';
import CategoryStrip from '../../Portal/CategoryStrip';
import ModelPicker from '../../Portal/ModelPicker';
import { modelChoices, textCategoryFilter } from '../../Portal/catalog';
import { monochromeMark } from '../../Portal/CatalogMark';
import { catalogIconSource, defaultIcon } from '../../Portal/brandIcons';
import { modelBrand } from '../../Portal/usePortalData';
import { isAlibaba, providerMatches, publicModel, publicProvider } from '../../Portal/providerBrand';
import './marketplace.css';
import './compactCatalog.css';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Input, Dropdown, Drawer, Tooltip, Popover, Button, Grid, Result, Badge, List, message, Switch } from 'antd';
import {
  ArrowLeftOutlined, LockOutlined, BellOutlined, ScheduleOutlined,
} from '@ant-design/icons';

const { useBreakpoint } = Grid;
import request from '../../../utils/request';
import { isTextModelType, localizeFeatureTag, localizeGroupName, resolveContentLang, toDisplayLocale } from '../../../utils/language';
import { setLobeIconVersions, withLobeIconVersion } from '../../../components/SmartSvgIcon';
import useSettingsStore from '../../../store/settings';
import { formatApiDateTime, parseApiTimeAsUtc } from '../../../utils/timedisplay';
import { tokenCardPrices, tokenDetailLabel, tokenPricing } from './tokenPricing';
import {
  formatClockMinutes,
  formatRate,
  formatWeekdayRange,
  isFreeTimeMultiplier,
} from '../../../utils/timeMultipliers';
import ModelApi from './ModelApi';
import { modelModalities, type Modality } from './modelModalities';
import {
  displaySchedule, billingTimeZone, durationUnitKey, extraImagePrice, falReferenceRates, getEffectiveMarketplaceDiscount, kling4Rates, klingMultipliers,
  modelGroupRatio, requestUnitKey, tableRates, usesPricingTiers, videoSecondPrices,
  type MarketplaceDiscount, type PublicGroupPricing,
} from './modelPricing';
import { FormatIcon, formats, ModelFormats, parseFormat } from './ModelFormats';
import { catalogueSections } from './catalogueSections';
import { filterDetailGroup, marketplaceNumber, peersFor, selectRoutes, type Selection } from './catalogue';
import { modelRateNumber } from '../../../utils/modelRateNumber';
import TrendingPage from './TrendingPage';
import { descriptionFor } from './modelDescriptions';
import { modelLinkParams, modelLogsHref, resolveModelLink } from './modelLinks';
import { copyToClipboard } from '../../../utils/clipboard';

interface MarketplaceModel extends MarketplaceDiscount, PublicGroupPricing {
  id: number | string;
  mid: string;
  name: string;
  model_id: string;
  original_id?: string;
  provider_id: number | string;
  provider_name: string;
  provider_name_en?: string;
  provider_logo?: string;
  type_id: number | string;
  type_name: string;
  type_name_en?: string;
  type_logo?: string;
  logo?: string;
  sort_order: number;
  description: string;
  description_en?: string;
  model_description?: string;
  billing: any;
  /** 未挂计费模板或模板已停用/删除：调用会被拒绝，展示计费失效 */
  billing_invalid?: boolean;
  created_at: string;
  has_ha?: boolean;
  ha_sub_count?: number;
  variant_count?: number;
  variants?: MarketplaceModel[];
  feature_attributes?: string | string[];
  feature_keys?: string[];
  context_length?: number;
}

interface MarketplaceGroup {
  name: string;
  display_name: string;
  display_name_en?: string;
  description?: string;
  ratio: string;
  ratio_num: number;
  sort_order: number;
  is_default?: boolean;
  model_count: number;
}

interface FilterItem {
  id: number | string;
  name: string;
  name_en?: string;
  logo?: string;
  provider_type?: string;
}

// Family names such as Qwen remain model searches, even when an older
// provider_type still uses the original family name.
function matchesProviderQuery(provider: FilterItem, query: string) {
  if (isAlibaba(provider.name)) return isAlibaba(query, false);
  const keyword = query.trim().toLowerCase();
  return [provider.name, provider.name_en, provider.provider_type].some(name => name?.toLowerCase() === keyword);
}

const MARKETPLACE_BATCH = 30;

type MarketplaceQueryPatch = {
  tab?: 'trending' | 'models';
  type?: number | string | null;
  provider?: number | string | null;
  group?: string | null;
  discount?: 'special' | null;
  q?: string | null;
  closeModel?: boolean;
  input?: Modality | null;
  output?: Modality | null;
};

function marketplaceVariants(model: MarketplaceModel): MarketplaceModel[] {
  return model.variants && model.variants.length > 0 ? model.variants : [model];
}

function firstQueryToken(raw: string | null): string {
  if (!raw) return '';
  return raw.split(',')[0].trim();
}

type MarketplaceLang = 'zh' | 'zh-TW' | 'en' | 'ja' | 'ko' | 'vi' | 'th' | 'ms' | 'fr' | 'de' | 'es' | 'pt' | 'ru' | 'ar';

function marketplaceLang(language?: string): MarketplaceLang {
  const lang = resolveContentLang(language);
  if (lang === 'zh' || lang === 'zh-TW') return lang;
  if (lang.startsWith('ja')) return 'ja';
  if (lang.startsWith('ko')) return 'ko';
  if (lang.startsWith('vi')) return 'vi';
  if (lang.startsWith('th')) return 'th';
  if (lang.startsWith('ms')) return 'ms';
  if (lang.startsWith('fr')) return 'fr';
  if (lang.startsWith('de')) return 'de';
  if (lang.startsWith('es')) return 'es';
  if (lang.startsWith('pt')) return 'pt';
  if (lang.startsWith('ru')) return 'ru';
  if (lang.startsWith('ar')) return 'ar';
  return 'en';
}

const WEEKDAY_LABELS: Record<MarketplaceLang, string[]> = {
  zh: ['周一', '周二', '周三', '周四', '周五', '周六', '周日'],
  'zh-TW': ['週一', '週二', '週三', '週四', '週五', '週六', '週日'],
  en: ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'],
  ja: ['月', '火', '水', '木', '金', '土', '日'],
  ko: ['월', '화', '수', '목', '금', '토', '일'],
  vi: ['T2', 'T3', 'T4', 'T5', 'T6', 'T7', 'CN'],
  th: ['จ.', 'อ.', 'พ.', 'พฤ.', 'ศ.', 'ส.', 'อา.'],
  ms: ['Isn', 'Sel', 'Rab', 'Kha', 'Jum', 'Sab', 'Ahd'],
  fr: ['Lun', 'Mar', 'Mer', 'Jeu', 'Ven', 'Sam', 'Dim'],
  de: ['Mo', 'Di', 'Mi', 'Do', 'Fr', 'Sa', 'So'],
  es: ['Lun', 'Mar', 'Mié', 'Jue', 'Vie', 'Sáb', 'Dom'],
  pt: ['Seg', 'Ter', 'Qua', 'Qui', 'Sex', 'Sáb', 'Dom'],
  ru: ['Пн', 'Вт', 'Ср', 'Чт', 'Пт', 'Сб', 'Вс'],
  ar: ['إثنين', 'ثلاثاء', 'أربعاء', 'خميس', 'جمعة', 'سبت', 'أحد'],
};

const ALL_DAY_LABEL: Record<MarketplaceLang, string> = {
  zh: '每天',
  'zh-TW': '每天',
  en: 'Every day',
  ja: '毎日',
  ko: '매일',
  vi: 'Mỗi ngày',
  th: 'ทุกวัน',
  ms: 'Setiap hari',
  fr: 'Tous les jours',
  de: 'Jeden Tag',
  es: 'Todos los días',
  pt: 'Todos os dias',
  ru: 'Каждый день',
  ar: 'كل يوم',
};

function marketplaceWeekdayLabels(lang: string): string[] {
  return WEEKDAY_LABELS[marketplaceLang(lang)];
}

// The rate windows use the billing service's Shanghai clock. Keep this
// separate from the catalogue so ticking does not rerender the cards.
const operatingZone = billingTimeZone(true);
const billingClock = new Intl.DateTimeFormat('en-GB', {
  timeZone: operatingZone, hourCycle: 'h23', hour: '2-digit', minute: '2-digit', second: '2-digit',
});
const billingDay = new Intl.DateTimeFormat('en-US', { timeZone: operatingZone, weekday: 'short' });

function useBillingClock() {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const refresh = () => setNow(new Date());
    let timer: number | undefined;
    const sync = () => {
      window.clearInterval(timer);
      if (!document.hidden) {
        refresh();
        timer = window.setInterval(refresh, 1000);
      }
    };
    sync();
    document.addEventListener('visibilitychange', sync);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', sync);
    };
  }, []);
  const clock = billingClock.format(now);
  const [hour, minute] = clock.split(':').map(Number);
  const weekday = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'].indexOf(billingDay.format(now)) + 1;
  return { clock, weekday, minutes: hour * 60 + minute };
}

function BillingSchedule({ ext, brief }: { ext: Record<string, unknown>; brief?: boolean }) {
  const { t, i18n } = useTranslation('model_marketplace');
  const periods = useMemo(() => displaySchedule(ext), [ext]);
  const { clock, weekday, minutes } = useBillingClock();
  if (!periods.length) return null;
  const lang = i18n.language;
  const labels = marketplaceWeekdayLabels(lang);
  const everyday = ALL_DAY_LABEL[marketplaceLang(lang)];
  return (
    <div className="mp-schedule" data-brief={!!brief}>
      <div className="mp-schedule-title">
        <Clock size={13} aria-hidden />
        <strong>{t('time_multiplier_schedule')}</strong>
        <span>· {t('time_multiplier_formula')}</span>
      </div>
      {periods.map(({ windows, standard, rate }, index) => {
        const active = windows.some(p => p.days.includes(weekday) && p.startMin <= minutes && minutes < p.endMin);
        const { startMin, endMin, days } = windows[0];
        const time = startMin === 0 && endMin === 1440
          ? t('all_day') : formatClockMinutes(startMin) + ' ~ ' + formatClockMinutes(endMin);
        return (
          <div className="mp-slot-row" key={index} aria-current={active || undefined}>
            <span>{standard ? t('unplanned_period') : time + ' · ' + formatWeekdayRange(days, labels, everyday)}</span>
            {active && <span>{t('current_active_slot')}</span>}
            <strong>{isFreeTimeMultiplier(rate) ? t('free') : formatRate(rate) + 'x'}</strong>
          </div>
        );
      })}
      <div className="mp-schedule-time">
        <Info size={12} aria-hidden />{t('live_timezone_note_prefix')} ({t('live_timezone_current_time')} <time title={operatingZone}>{clock} UTC+8</time>)
      </div>
    </div>
  );
}

function resolveFilterId(
  raw: string | null,
  items: FilterItem[],
  extraMatch?: (item: FilterItem, token: string) => boolean,
): number | string | null {
  const token = firstQueryToken(raw);
  if (!token) return null;
  const lower = token.toLowerCase();
  const found = items.find(
    (item) =>
      String(item.id) === token ||
      item.name.toLowerCase() === lower ||
      extraMatch?.(item, lower) === true,
  );
  if (found) return found.id;
  if (/^\d+$/.test(token)) {
    return Number.isSafeInteger(Number(token)) ? Number(token) : token;
  }
  return null;
}

// 类型图标映射
const getTypeIcon = (typeName = '') => {
  const style = { width: '1em', height: '1em' };
  const normalized = typeName.toLowerCase();
  if (typeName.includes('封装') || normalized.includes('encapsulation')) return <Sparkles style={style} />;
  if (isTextModelType(typeName)) return <Type style={style} />;
  if (typeName.includes('图片') || typeName.includes('图像') || normalized.includes('image')) return <ImageIcon style={style} />;
  if (typeName.includes('视频') || normalized.includes('video')) return <Video style={style} />;
  if (typeName.includes('音频') || typeName.includes('语音') || normalized.includes('audio') || normalized.includes('speech')) return <AudioLines style={style} />;
  if (typeName.includes('代码') || normalized.includes('code')) return <Code style={style} />;
  if (typeName.includes('嵌入') || typeName.includes('向量') || normalized.includes('embedding') || normalized.includes('vector')) return <Cuboid style={style} />;
  if (typeName.includes('排序') || typeName.includes('重排') || normalized.includes('rerank')) return <ListOrdered style={style} />;
  if (typeName.includes('服务商') || typeName.includes('服務商') || normalized === 'provider' || normalized.includes('service provider')) return <Store style={style} />;
  return <LayoutGrid style={style} />;
};

const CJK_PATTERN = /[\u3400-\u9fff]/;

const CLASSIFICATION_NAMES: Record<Exclude<MarketplaceLang, 'zh'>, Record<string, string>> = {
  en: {
    '视频 [NSFW]': 'Video [NSFW]',
    '视频［NSFW］': 'Video [NSFW]',
    '图片 [NSFW]': 'Image [NSFW]',
    '图片［NSFW］': 'Image [NSFW]',
    封装: 'Wrapped',
    视频: 'Video',
    图片: 'Image',
    图像: 'Image',
    音频: 'Audio',
    语音: 'Speech',
    代码: 'Code',
    向量: 'Embedding',
    嵌入: 'Embedding',
    排序: 'Rerank',
    重排: 'Rerank',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里巴巴: 'Alibaba',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    快手: 'Kuaishou',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': 'Omni-Ref Video',
    '参考生视频': 'Ref to Video',
    '视频参考': 'Video Reference',
    '文生视频': 'Text to Video',
    '图生视频': 'Image to Video',
    '图生视频（首帧）': 'Image to Video (First Frame)',
    '图生视频(首帧)': 'Image to Video (First Frame)',
    '首帧生视频': 'First Frame to Video',
    '首尾帧生视频': 'First & Last Frame',
    '视频生视频': 'Video to Video',
    '编辑视频': 'Video Editing',
    '视频编辑': 'Video Editing',
    '延长视频': 'Video Extension',
    '视频延长': 'Video Extension',
    '文生图': 'Text to Image',
    '图文生图': 'Image to Image',
    '多图文生图': 'Multi-Image to Image',
    '图层拆解': 'Layer Decomposition',
    '垫图': 'Image Prompt',
    '蒙版': 'Inpainting Mask',
    '坐标框': 'Bounding Box',
    '创建图片': 'Image Generation',
    '编辑图片': 'Image Editing',
    '放大图片': 'Image Upscaling',
    '理解图片': 'Image Understanding',
    '理解音频': 'Audio Understanding',
    '理解视频': 'Video Understanding',
    '理解文件': 'File Understanding',
    '输入-文字输入': 'Text Input',
    '输入-语音输入': 'Audio Input',
    '输入-视频输入': 'Video Input',
    '输出-文字输出': 'Text Output',
    '文本转语音': 'Text to Speech',
    '语音合成': 'Speech Synthesis',
  },
  'zh-TW': {
    '视频 [NSFW]': '影片 [NSFW]',
    '视频［NSFW］': '影片 [NSFW]',
    '图片 [NSFW]': '圖片 [NSFW]',
    '图片［NSFW］': '圖片 [NSFW]',
    封装: '封裝',
    视频: '影片',
    图片: '圖片',
    图像: '圖像',
    音频: '音訊',
    语音: '語音',
    代码: '程式碼',
    向量: '向量',
    嵌入: '嵌入',
    排序: '重排',
    重排: '重排',
    火山引擎: '火山引擎',
    字节跳动: '字節跳動',
    字节: '字節跳動',
    谷歌: 'Google',
    阿里云: '阿里雲',
    阿里: '阿里巴巴',
    通义千问: '通義千問',
    通义: '通義',
    腾讯云: '騰訊雲',
    腾讯: '騰訊',
    '可灵 AI': '可靈 AI',
    可灵: '可靈 AI',
    快手: '快手',
    智谱: '智譜 AI',
    智谱AI: '智譜 AI',
    '智谱 AI': '智譜 AI',
    百川: '百川智能',
    百川智能: '百川智能',
    百度: '百度',
    文心一言: '文心一言',
    月之暗面: '月之暗面',
    阶跃星辰: '階躍星辰',
    零一万物: '零一萬物',
    商汤: '商湯',
    深度求索: '深度求索',
    海螺: '海螺 AI',
    海螺AI: '海螺 AI',
    '海螺 AI': '海螺 AI',
    即梦: '即夢 AI',
    即梦AI: '即夢 AI',
    '即梦 AI': '即夢 AI',
    '全能参考生视频': '全能參考生影片',
    '参考生视频': '參考生影片',
    '视频参考': '影片參考',
    '文生视频': '文生影片',
    '图生视频': '圖生影片',
    '图生视频（首帧）': '圖生影片（首幀）',
    '图生视频(首帧)': '圖生影片（首幀）',
    '首帧生视频': '首幀生影片',
    '首尾帧生视频': '首尾幀生影片',
    '视频生视频': '影片生影片',
    '编辑视频': '編輯影片',
    '视频编辑': '影片編輯',
    '延长视频': '延長影片',
    '视频延长': '影片延長',
    '文生图': '文生圖',
    '图文生图': '圖文生圖',
    '多图文生图': '多圖文生圖',
    '图层拆解': '圖層拆解',
    '垫图': '墊圖',
    '蒙版': '蒙版',
    '坐标框': '座標框',
    '创建图片': '建立圖片',
    '编辑图片': '編輯圖片',
    '放大图片': '放大圖片',
    '理解图片': '理解圖片',
    '理解音频': '理解音訊',
    '理解视频': '理解影片',
    '理解文件': '理解檔案',
    '输入-文字输入': '輸入-文字輸入',
    '输入-语音输入': '輸入-語音輸入',
    '输入-视频输入': '輸入-影片輸入',
    '输出-文字输出': '輸出-文字輸出',
    '文本转语音': '文本轉語音',
    '语音合成': '語音合成',
  },
  ja: {
    '视频 [NSFW]': '動画 [NSFW]',
    '视频［NSFW］': '動画 [NSFW]',
    '图片 [NSFW]': '画像 [NSFW]',
    '图片［NSFW］': '画像 [NSFW]',
    封装: 'ラッパー',
    视频: '動画',
    图片: '画像',
    图像: '画像',
    音频: '音声',
    语音: '音声',
    代码: 'コード',
    向量: '埋め込み',
    嵌入: '埋め込み',
    排序: 'リランク',
    重排: 'リランク',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': 'マルチ参照動画生成',
    '参考生视频': '参照動画生成',
    '视频参考': '動画参照',
    '文生视频': 'テキスト→動画',
    '图生视频': '画像→動画',
    '图生视频（首帧）': '画像→動画（開始フレーム）',
    '图生视频(首帧)': '画像→動画（開始フレーム）',
    '首帧生视频': '開始フレーム動画生成',
    '首尾帧生视频': '開始・終了フレーム動画',
    '视频生视频': '動画→動画',
    '编辑视频': '動画編集',
    '视频编辑': '動画編集',
    '延长视频': '動画延長',
    '视频延长': '動画延長',
    '文生图': 'テキスト→画像',
    '图文生图': '画像→画像',
    '多图文生图': '複数画像→画像',
    '图层拆解': 'レイヤー分解',
    '垫图': '参照画像',
    '蒙版': 'マスク',
    '坐标框': 'バウンディングボックス',
    '创建图片': '画像生成',
    '编辑图片': '画像編集',
    '放大图片': '高解像度化',
    '理解图片': '画像理解',
    '理解音频': '音声理解',
    '理解视频': '動画理解',
    '理解文件': 'ファイル理解',
    '输入-文字输入': 'テキスト入力',
    '输入-语音输入': '音声入力',
    '输入-视频输入': '動画入力',
    '输出-文字输出': 'テキスト出力',
    '文本转语音': '音声合成 (TTS)',
    '语音合成': '音声合成',
  },
  ko: {
    '视频 [NSFW]': '영상 [NSFW]',
    '视频［NSFW］': '영상 [NSFW]',
    '图片 [NSFW]': '이미지 [NSFW]',
    '图片［NSFW］': '이미지 [NSFW]',
    封装: '래퍼',
    视频: '영상',
    图片: '이미지',
    图像: '이미지',
    音频: '오디오',
    语音: '음성',
    代码: '코드',
    向量: '임베딩',
    嵌入: '임베딩',
    排序: '리랭크',
    重排: '리랭크',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': '통합 참조 영상 생성',
    '参考生视频': '참조 영상 생성',
    '视频参考': '영상 참조',
    '文生视频': '텍스트→영상',
    '图生视频': '이미지→영상',
    '图生视频（首帧）': '이미지→영상 (첫 프레임)',
    '图生视频(首帧)': '이미지→영상 (첫 프레임)',
    '首帧生视频': '첫 프레임 영상 생성',
    '首尾帧生视频': '시작/끝 프레임 영상',
    '视频生视频': '영상→영상',
    '编辑视频': '영상 편집',
    '视频编辑': '영상 편집',
    '延长视频': '영상 연장',
    '视频延长': '영상 연장',
    '文生图': '텍스트→이미지',
    '图文生图': '이미지→이미지',
    '多图文生图': '다중 이미지 생성',
    '图层拆解': '레이어 분리',
    '垫图': '참조 이미지',
    '蒙版': '마스크',
    '坐标框': '바운딩 박스',
    '创建图片': '이미지 생성',
    '编辑图片': '이미지 편집',
    '放大图片': '이미지 업스케일',
    '理解图片': '이미지 이해',
    '理解音频': '오디오 이해',
    '理解视频': '영상 이해',
    '理解文件': '파일 이해',
    '输入-文字输入': '텍스트 입력',
    '输入-语音输入': '음성 입력',
    '输入-视频输入': '영상 입력',
    '输出-文字输出': '텍스트 출력',
    '文本转语音': '음성 합성 (TTS)',
    '语音合成': '음성 합성',
  },
  vi: {
    '视频 [NSFW]': 'Video [NSFW]',
    '视频［NSFW］': 'Video [NSFW]',
    '图片 [NSFW]': 'Hình ảnh [NSFW]',
    '图片［NSFW］': 'Hình ảnh [NSFW]',
    封装: 'Đóng gói',
    视频: 'Video',
    图片: 'Hình ảnh',
    图像: 'Hình ảnh',
    音频: 'Âm thanh',
    语音: 'Giọng nói',
    代码: 'Mã nguồn',
    向量: 'Embedding',
    嵌入: 'Embedding',
    排序: 'Rerank',
    重排: 'Rerank',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': 'Video tham chiếu đa năng',
    '参考生视频': 'Video tham chiếu',
    '视频参考': 'Tham chiếu video',
    '文生视频': 'Văn bản sang video',
    '图生视频': 'Ảnh sang video',
    '图生视频（首帧）': 'Ảnh sang video (khung đầu)',
    '图生视频(首帧)': 'Ảnh sang video (khung đầu)',
    '首帧生视频': 'Khung đầu sang video',
    '首尾帧生视频': 'Khung đầu & cuối video',
    '视频生视频': 'Video sang video',
    '编辑视频': 'Chỉnh sửa video',
    '视频编辑': 'Chỉnh sửa video',
    '延长视频': 'Kéo dài video',
    '视频延长': 'Kéo dài video',
    '文生图': 'Văn bản sang ảnh',
    '图文生图': 'Ảnh sang ảnh',
    '多图文生图': 'Nhiều ảnh sang ảnh',
    '图层拆解': 'Tách lớp ảnh',
    '垫图': 'Ảnh gợi ý',
    '蒙版': 'Mặt nạ (Mask)',
    '坐标框': 'Khung tọa độ',
    '创建图片': 'Tạo ảnh',
    '编辑图片': 'Sửa ảnh',
    '放大图片': 'Phóng đại ảnh',
    '理解图片': 'Hiểu hình ảnh',
    '理解音频': 'Hiểu âm thanh',
    '理解视频': 'Hiểu video',
    '理解文件': 'Hiểu tài liệu',
    '输入-文字输入': 'Đầu vào văn bản',
    '输入-语音输入': 'Đầu vào giọng nói',
    '输入-视频输入': 'Đầu vào video',
    '输出-文字输出': 'Đầu ra văn bản',
    '文本转语音': 'Văn bản sang giọng nói',
    '语音合成': 'Tổng hợp giọng nói',
  },
  th: {
    '视频 [NSFW]': 'วิดีโอ [NSFW]',
    '视频［NSFW］': 'วิดีโอ [NSFW]',
    '图片 [NSFW]': 'รูปภาพ [NSFW]',
    '图片［NSFW］': 'รูปภาพ [NSFW]',
    封装: 'ห่อหุ้ม',
    视频: 'วิดีโอ',
    图片: 'รูปภาพ',
    图像: 'รูปภาพ',
    音频: 'เสียง',
    语音: 'เสียงพูด',
    代码: 'โค้ด',
    向量: 'Embedding',
    嵌入: 'Embedding',
    排序: 'Rerank',
    重排: 'Rerank',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': 'สร้างวิดีโอจากข้อมูลอ้างอิงรอบด้าน',
    '参考生视频': 'สร้างวิดีโอจากข้อมูลอ้างอิง',
    '视频参考': 'วิดีโออ้างอิง',
    '文生视频': 'ข้อความเป็นวิดีโอ',
    '图生视频': 'รูปภาพเป็นวิดีโอ',
    '图生视频（首帧）': 'รูปภาพเป็นวิดีโอ (เฟรมแรก)',
    '图生视频(首帧)': 'รูปภาพเป็นวิดีโอ (เฟรมแรก)',
    '首帧生视频': 'เฟรมแรกเป็นวิดีโอ',
    '首尾帧生视频': 'เฟรมแรกและเฟรมสุดท้ายเป็นวิดีโอ',
    '视频生视频': 'วิดีโอเป็นวิดีโอ',
    '编辑视频': 'แก้ไขวิดีโอ',
    '视频编辑': 'แก้ไขวิดีโอ',
    '延长视频': 'ขยายความยาววิดีโอ',
    '视频延长': 'ขยายความยาววิดีโอ',
    '文生图': 'ข้อความเป็นรูปภาพ',
    '图文生图': 'รูปภาพเป็นรูปภาพ',
    '多图文生图': 'หลายรูปภาพเป็นรูปภาพ',
    '图层拆解': 'แยกเลเยอร์ภาพ',
    '垫图': 'ภาพอ้างอิง',
    '蒙版': 'มาสก์ (Mask)',
    '坐标框': 'กรอบพิกัด',
    '创建图片': 'สร้างรูปภาพ',
    '编辑图片': 'แก้ไขรูปภาพ',
    '放大图片': 'ขยายความละเอียดภาพ',
    '理解图片': 'เข้าใจรูปภาพ',
    '理解音频': 'เข้าใจเสียง',
    '理解视频': 'เข้าใจวิดีโอ',
    '理解文件': 'เข้าใจเอกสาร',
    '输入-文字输入': 'อินพุตข้อความ',
    '输入-语音输入': 'อินพุตเสียงพูด',
    '输入-视频输入': 'อินพุตวิดีโอ',
    '输出-文字输出': 'เอาต์พุตข้อความ',
    '文本转语音': 'ข้อความเป็นเสียงพูด',
    '语音合成': 'สังเคราะห์เสียงพูด',
  },
  ms: {
    '视频 [NSFW]': 'Video [NSFW]',
    '视频［NSFW］': 'Video [NSFW]',
    '图片 [NSFW]': 'Imej [NSFW]',
    '图片［NSFW］': 'Imej [NSFW]',
    封装: 'Bungkusan',
    视频: 'Video',
    图片: 'Imej',
    图像: 'Imej',
    音频: 'Audio',
    语音: 'Suara',
    代码: 'Kod',
    向量: 'Embedding',
    嵌入: 'Embedding',
    排序: 'Rerank',
    重排: 'Rerank',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': 'Video Rujukan Omni',
    '参考生视频': 'Rujukan ke Video',
    '视频参考': 'Rujukan Video',
    '文生视频': 'Teks ke Video',
    '图生视频': 'Imej ke Video',
    '图生视频（首帧）': 'Imej ke Video (Bingkai Pertama)',
    '图生视频(首帧)': 'Imej ke Video (Bingkai Pertama)',
    '首帧生视频': 'Bingkai Pertama ke Video',
    '首尾帧生视频': 'Bingkai Awal & Akhir ke Video',
    '视频生视频': 'Video ke Video',
    '编辑视频': 'Suntingan Video',
    '视频编辑': 'Suntingan Video',
    '延长视频': 'Lanjutan Video',
    '视频延长': 'Lanjutan Video',
    '文生图': 'Teks ke Imej',
    '图文生图': 'Imej ke Imej',
    '多图文生图': 'Berbilang Imej ke Imej',
    '图层拆解': 'Pemisahan Lapisan',
    '垫图': 'Imej Rujukan',
    '蒙版': 'Topeng (Mask)',
    '坐标框': 'Kotak Sempadan',
    '创建图片': 'Cipta Imej',
    '编辑图片': 'Sunting Imej',
    '放大图片': 'Besarkan Imej',
    '理解图片': 'Pemahaman Imej',
    '理解音频': 'Pemahaman Audio',
    '理解视频': 'Pemahaman Video',
    '理解文件': 'Pemahaman Fail',
    '输入-文字输入': 'Input Teks',
    '输入-语音输入': 'Input Suara',
    '输入-视频输入': 'Input Video',
    '输出-文字输出': 'Output Teks',
    '文本转语音': 'Teks ke Suara',
    '语音合成': 'Sintesis Suara',
  },
  fr: {
    '视频 [NSFW]': 'Vidéo [NSFW]',
    '视频［NSFW］': 'Vidéo [NSFW]',
    '图片 [NSFW]': 'Image [NSFW]',
    '图片［NSFW］': 'Image [NSFW]',
    封装: 'Encapsulé',
    视频: 'Vidéo',
    图片: 'Image',
    图像: 'Image',
    音频: 'Audio',
    语音: 'Voix',
    代码: 'Code',
    向量: 'Embedding',
    嵌入: 'Embedding',
    排序: 'Rerank',
    重排: 'Rerank',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': 'Vidéo réf. omni',
    '参考生视频': 'Réf. vers vidéo',
    '视频参考': 'Référence vidéo',
    '文生视频': 'Texte → Vidéo',
    '图生视频': 'Image → Vidéo',
    '图生视频（首帧）': 'Image → Vidéo (1re trame)',
    '图生视频(首帧)': 'Image → Vidéo (1re trame)',
    '首帧生视频': '1re trame → Vidéo',
    '首尾帧生视频': ' Première & dernière trame',
    '视频生视频': 'Vidéo → Vidéo',
    '编辑视频': 'Édition vidéo',
    '视频编辑': 'Édition vidéo',
    '延长视频': 'Extension vidéo',
    '视频延长': 'Extension vidéo',
    '文生图': 'Texte → Image',
    '图文生图': 'Image → Image',
    '多图文生图': 'Multi-images → Image',
    '图层拆解': 'Décomposition de calques',
    '垫图': 'Image de réf.',
    '蒙版': 'Masque',
    '坐标框': 'Cadre de sélection',
    '创建图片': 'Création d’image',
    '编辑图片': 'Édition d’image',
    '放大图片': 'Agrandi d’image',
    '理解图片': 'Analyse d’image',
    '理解音频': 'Analyse audio',
    '理解视频': 'Analyse vidéo',
    '理解文件': 'Analyse de fichier',
    '输入-文字输入': 'Entrée texte',
    '输入-语音输入': 'Entrée vocale',
    '输入-视频输入': 'Entrée vidéo',
    '输出-文字输出': 'Sortie texte',
    '文本转语音': 'Synthèse vocale',
    '语音合成': 'Synthèse vocale',
  },
  de: {
    '视频 [NSFW]': 'Video [NSFW]',
    '视频［NSFW］': 'Video [NSFW]',
    '图片 [NSFW]': 'Bild [NSFW]',
    '图片［NSFW］': 'Bild [NSFW]',
    封装: 'Wrapper',
    视频: 'Video',
    图片: 'Bild',
    图像: 'Bild',
    音频: 'Audio',
    语音: 'Sprache',
    代码: 'Code',
    向量: 'Embedding',
    嵌入: 'Embedding',
    排序: 'Rerank',
    重排: 'Rerank',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': 'Omni-Ref-Video',
    '参考生视频': 'Referenz-Video',
    '视频参考': 'Videoreferenz',
    '文生视频': 'Text → Video',
    '图生视频': 'Bild → Video',
    '图生视频（首帧）': 'Bild → Video (Startframe)',
    '图生视频(首帧)': 'Bild → Video (Startframe)',
    '首帧生视频': 'Startframe → Video',
    '首尾帧生视频': 'Start- & Endframe-Video',
    '视频生视频': 'Video → Video',
    '编辑视频': 'Videobearbeitung',
    '视频编辑': 'Videobearbeitung',
    '延长视频': 'Videoverlängerung',
    '视频延长': 'Videoverlängerung',
    '文生图': 'Text → Bild',
    '图文生图': 'Bild → Bild',
    '多图文生图': 'Multi-Bild → Bild',
    '图层拆解': 'Ebenenzerlegung',
    '垫图': 'Bild-Prompt',
    '蒙版': 'Maske',
    '坐标框': 'Begrenzungsrahmen',
    '创建图片': 'Bilderstellung',
    '编辑图片': 'Bildbearbeitung',
    '放大图片': 'Bild-Upscaling',
    '理解图片': 'Bildverständnis',
    '理解音频': 'Audioverständnis',
    '理解视频': 'Videoverständnis',
    '理解文件': 'Dateiverständnis',
    '输入-文字输入': 'Texteingabe',
    '输入-语音输入': 'Spracheingabe',
    '输入-视频输入': 'Videoeingabe',
    '输出-文字输出': 'Textausgabe',
    '文本转语音': 'Text-zu-Sprache',
    '语音合成': 'Sprachsynthese',
  },
  es: {
    '视频 [NSFW]': 'Vídeo [NSFW]',
    '视频［NSFW］': 'Vídeo [NSFW]',
    '图片 [NSFW]': 'Imagen [NSFW]',
    '图片［NSFW］': 'Imagen [NSFW]',
    封装: 'Encapsulado',
    视频: 'Vídeo',
    图片: 'Imagen',
    图像: 'Imagen',
    音频: 'Audio',
    语音: 'Voz',
    代码: 'Código',
    向量: 'Embedding',
    嵌入: 'Embedding',
    排序: 'Rerank',
    重排: 'Rerank',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': 'Video ref. omni',
    '参考生视频': 'Ref. a video',
    '视频参考': 'Referencia de video',
    '文生视频': 'Texto a video',
    '图生视频': 'Imagen a video',
    '图生视频（首帧）': 'Imagen a video (1er fotograma)',
    '图生视频(首帧)': 'Imagen a video (1er fotograma)',
    '首帧生视频': '1er fotograma a video',
    '首尾帧生视频': 'Fotograma inicial y final',
    '视频生视频': 'Video a video',
    '编辑视频': 'Edición de video',
    '视频编辑': 'Edición de video',
    '延长视频': 'Extensión de video',
    '视频延长': 'Extensión de video',
    '文生图': 'Texto a imagen',
    '图文生图': 'Imagen a imagen',
    '多图文生图': 'Multi-imagen a imagen',
    '图层拆解': 'Desglose de capas',
    '垫图': 'Imagen guía',
    '蒙版': 'Máscara',
    '坐标框': 'Cuadro delimitador',
    '创建图片': 'Crear imagen',
    '编辑图片': 'Editar imagen',
    '放大图片': 'Escalar imagen',
    '理解图片': 'Comprensión de imagen',
    '理解音频': 'Comprensión de audio',
    '理解视频': 'Comprensión de video',
    '理解文件': 'Comprensión de archivos',
    '输入-文字输入': 'Entrada de texto',
    '输入-语音输入': 'Entrada de voz',
    '输入-视频输入': 'Entrada de video',
    '输出-文字输出': 'Salida de texto',
    '文本转语音': 'Texto a voz',
    '语音合成': 'Síntesis de voz',
  },
  pt: {
    '视频 [NSFW]': 'Vídeo [NSFW]',
    '视频［NSFW］': 'Vídeo [NSFW]',
    '图片 [NSFW]': 'Imagem [NSFW]',
    '图片［NSFW］': 'Imagem [NSFW]',
    封装: 'Encapsulado',
    视频: 'Vídeo',
    图片: 'Imagem',
    图像: 'Imagem',
    音频: 'Áudio',
    语音: 'Voz',
    代码: 'Código',
    向量: 'Embedding',
    嵌入: 'Embedding',
    排序: 'Rerank',
    重排: 'Rerank',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': 'Vídeo ref. omni',
    '参考生视频': 'Ref. para vídeo',
    '视频参考': 'Referência de vídeo',
    '文生视频': 'Texto para vídeo',
    '图生视频': 'Imagem para vídeo',
    '图生视频（首帧）': 'Imagem para vídeo (1º quadro)',
    '图生视频(首帧)': 'Imagem para vídeo (1º quadro)',
    '首帧生视频': '1º quadro para vídeo',
    '首尾帧生视频': 'Quadro inicial e final',
    '视频生视频': 'Vídeo para vídeo',
    '编辑视频': 'Edição de vídeo',
    '视频编辑': 'Edição de vídeo',
    '延长视频': 'Extensão de vídeo',
    '视频延长': 'Extensão de vídeo',
    '文生图': 'Texto para imagem',
    '图文生图': 'Imagem para imagem',
    '多图文生图': 'Multi-imagem para imagem',
    '图层拆解': 'Separação de camadas',
    '垫图': 'Imagem base',
    '蒙版': 'Máscara',
    '坐标框': 'Caixa delimitadora',
    '创建图片': 'Criar imagem',
    '编辑图片': 'Editar imagem',
    '放大图片': 'Ampliar imagem',
    '理解图片': 'Compreensão de imagem',
    '理解音频': 'Compreensão de áudio',
    '理解视频': 'Compreensão de vídeo',
    '理解文件': 'Compreensão de arquivo',
    '输入-文字输入': 'Entrada de texto',
    '输入-语音输入': 'Entrada de voz',
    '输入-视频输入': 'Entrada de vídeo',
    '输出-文字输出': 'Saída de texto',
    '文本转语音': 'Texto para voz',
    '语音合成': 'Síntese de voz',
  },
  ru: {
    '视频 [NSFW]': 'Видео [NSFW]',
    '视频［NSFW］': 'Видео [NSFW]',
    '图片 [NSFW]': 'Изображения [NSFW]',
    '图片［NSFW］': 'Изображения [NSFW]',
    封装: 'Сценарии',
    视频: 'Видео',
    图片: 'Изображения',
    图像: 'Изображения',
    音频: 'Аудио',
    语音: 'Речь',
    代码: 'Код',
    向量: 'Эмбеддинги',
    嵌入: 'Эмбеддинги',
    排序: 'Реранк',
    重排: 'Реранк',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': 'Мульти-референс видео',
    '参考生视频': 'Видео по референсу',
    '视频参考': 'Видео-референс',
    '文生视频': 'Текст → Видео',
    '图生视频': 'Фото → Видео',
    '图生视频（首帧）': 'Фото → Видео (1-й кадр)',
    '图生视频(首帧)': 'Фото → Видео (1-й кадр)',
    '首帧生视频': 'Видео по 1-му кадру',
    '首尾帧生视频': 'Первый и последний кадр',
    '视频生视频': 'Видео → Видео',
    '编辑视频': 'Редактирование видео',
    '视频编辑': 'Редактирование видео',
    '延长视频': 'Продление видео',
    '视频延长': 'Продление видео',
    '文生图': 'Текст → Фото',
    '图文生图': 'Фото → Фото',
    '多图文生图': 'Мульти-фото → Фото',
    '图层拆解': 'Разделение слоёв',
    '垫图': 'Референс-фото',
    '蒙版': 'Маска',
    '坐标框': 'Рамка координат',
    '创建图片': 'Генерация фото',
    '编辑图片': 'Редактирование фото',
    '放大图片': 'Апскейл фото',
    '理解图片': 'Анализ изображений',
    '理解音频': 'Анализ аудио',
    '理解视频': 'Анализ видео',
    '理解文件': 'Анализ файлов',
    '输入-文字输入': 'Текстовый вход',
    '输入-语音输入': 'Голосовой вход',
    '输入-视频输入': 'Видеовход',
    '输出-文字输出': 'Текстовый выход',
    '文本转语音': 'Синтез речи',
    '语音合成': 'Синтез речи',
  },
  ar: {
    '视频 [NSFW]': 'فيديو [NSFW]',
    '视频［NSFW］': 'فيديو [NSFW]',
    '图片 [NSFW]': 'صور [NSFW]',
    '图片［NSFW］': 'صور [NSFW]',
    封装: 'مغلّف',
    视频: 'فيديو',
    图片: 'صور',
    图像: 'صور',
    音频: 'صوتيات',
    语音: 'صوت',
    代码: 'برمجة',
    向量: 'تضمين',
    嵌入: 'تضمين',
    排序: 'إعادة ترتيب',
    重排: 'إعادة ترتيب',
    火山引擎: 'Volcengine',
    字节跳动: 'ByteDance',
    字节: 'ByteDance',
    谷歌: 'Google',
    阿里云: 'Alibaba Cloud',
    阿里: 'Alibaba',
    通义千问: 'Qwen',
    通义: 'Qwen',
    腾讯云: 'Tencent Cloud',
    腾讯: 'Tencent',
    '可灵 AI': 'Kling AI',
    可灵: 'Kling AI',
    智谱: 'Zhipu AI',
    智谱AI: 'Zhipu AI',
    '智谱 AI': 'Zhipu AI',
    百川: 'Baichuan',
    百川智能: 'Baichuan',
    百度: 'Baidu',
    文心一言: 'ERNIE',
    月之暗面: 'Moonshot AI',
    阶跃星辰: 'StepFun',
    零一万物: '01.AI',
    商汤: 'SenseTime',
    深度求索: 'DeepSeek',
    海螺: 'Hailuo AI',
    海螺AI: 'Hailuo AI',
    '海螺 AI': 'Hailuo AI',
    即梦: 'Jimeng AI',
    即梦AI: 'Jimeng AI',
    '即梦 AI': 'Jimeng AI',
    '全能参考生视频': 'فيديو بمرجع شامل',
    '参考生视频': 'فيديو بمرجع',
    '视频参考': 'مرجع فيديو',
    '文生视频': 'نص إلى فيديو',
    '图生视频': 'صورة إلى فيديو',
    '图生视频（首帧）': 'صورة إلى فيديو (الإطار الأول)',
    '图生视频(首帧)': 'صورة إلى فيديو (الإطار الأول)',
    '首帧生视频': 'الإطار الأول إلى فيديو',
    '首尾帧生视频': 'إطار البداية والنهاية',
    '视频生视频': 'فيديو إلى فيديو',
    '编辑视频': 'تعديل الفيديو',
    '视频编辑': 'تعديل الفيديو',
    '延长视频': 'تمديد الفيديو',
    '视频延长': 'تمديد الفيديو',
    '文生图': 'نص إلى صورة',
    '图文生图': 'صورة إلى صورة',
    '多图文生图': 'صور متعددة إلى صورة',
    '图层拆解': 'تفكيك الطبقات',
    '垫图': 'صورة مرجعية',
    '蒙版': 'قناع',
    '坐标框': 'مربع إحداثيات',
    '创建图片': 'إنشاء صورة',
    '编辑图片': 'تعديل صورة',
    '放大图片': 'تكبير صورة',
    '理解图片': 'فهم الصور',
    '理解音频': 'فهم الصوت',
    '理解视频': 'فهم الفيديو',
    '理解文件': 'فهم الملفات',
    '输入-文字输入': 'إدخال نصي',
    '输入-语音输入': 'إدخال صوتي',
    '输入-视频输入': 'إدخال فيديو',
    '输出-文字输出': 'إخراج نصي',
    '文本转语音': 'نص إلى صوت',
    '语音合成': 'توليد الصوت',
  },
};

// Some catalogues expose only the English name for standard modalities.
const ENGLISH_MODALITIES = new Map([
  ['image', '图片'], ['video', '视频'], ['audio', '音频'],
  ['speech', '语音'], ['embedding', '向量'], ['rerank', '排序'], ['code', '代码'],
]);

function localizedClassificationName(name: string | undefined, nameEn: string | undefined, language: string | undefined, fallback: string) {
  const lang = marketplaceLang(language);
  const source = (name || '').trim();
  const english = (nameEn || '').trim();
  if (lang === 'zh') return source || english || fallback;
  const category = ENGLISH_MODALITIES.get((source || english).toLowerCase());
  const names = CLASSIFICATION_NAMES[lang];
  const mapped = names[source] || names[english] || (category && names[category]);
  if (mapped) return mapped;
  if (lang !== 'zh-TW') {
    if (english) return english;
    const enMapped = CLASSIFICATION_NAMES.en?.[source];
    if (enMapped) return enMapped;
    if (fallback && fallback !== 'Other' && fallback !== '其它' && fallback !== '其他' && !CJK_PATTERN.test(fallback)) return fallback;
    return source && !CJK_PATTERN.test(source) ? source : fallback;
  }
  return source || english || fallback;
}

// 计费类型中文
const getBillingLabel = (billing: any, tp: any) => {
  if (!billing) return null;
  switch (billing.billing_type) {
    case 'tokens': return tp('billing_tokens');
    case 'requests': return tp('billing_requests');
    case 'duration': return tp('billing_duration');
    case 'tiered': return tp('billing_tiered');
    default: return billing.billing_type;
  }
};

const lobeIconSrc = (logo?: string | null, providerLogo?: string | null, hint?: string | null) =>
  catalogIconSource(logo, providerLogo, hint, withLobeIconVersion);

/** 图标加载失败时降级到默认图；保持默认图标显示 */
const handleLobeIconError = (e: React.SyntheticEvent<HTMLImageElement>) => {
  const img = e.currentTarget;
  img.onerror = null;
  img.style.filter = 'none';
  if (!img.src.endsWith(defaultIcon)) {
    img.src = defaultIcon;
  }
};

function MarketplaceIcon({ src, size }: { src: string; size: number }) {
  return monochromeMark(src, size) ?? <img src={src} alt="" onError={handleLobeIconError} />;
}

/** 所有变体显式返回空绑定渠道时视为暂不可用（未下发 ha_subchannels 字段的目录模型不误报） */
const isModelUnavailable = (model: any) =>
  marketplaceVariants(model).every(
    (v: any) => Array.isArray(v?.ha_subchannels) && v.ha_subchannels.length === 0
  );

/** 高可用组可对应多个上游；倍率相同则计价相同，按倍率升序排列且相同倍率只保留一条展示 */
function uniqueSubchannelsByRate(subs: any[]) {
  const sorted = [...subs].sort((a, b) => (Number(a?.rate) || 1) - (Number(b?.rate) || 1));
  const seen = new Set<string>();
  return sorted.filter((sub) => {
    const key = (Number(sub?.rate) || 1).toFixed(6);
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

const NEW_MODEL_WINDOW_MS = 7 * 24 * 60 * 60 * 1000;
const isNewModel = (model: { created_at?: string; variants?: { created_at?: string }[] }) => {
  const cutoff = Date.now() - NEW_MODEL_WINDOW_MS;
  const stamps = [model.created_at, ...(model.variants || []).map(v => v.created_at)];
  return stamps.some(createdAt => {
    const t = parseApiTimeAsUtc(createdAt);
    return !!t && t.getTime() >= cutoff;
  });
};

const CopyModelIdButton = ({ modelId }: { modelId: string }) => {
  const { t } = useTranslation();
  const { t: tp } = useTranslation('model_marketplace');
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!copied) return;
    const reset = window.setTimeout(() => setCopied(false), 1500);
    return () => window.clearTimeout(reset);
  }, [copied]);

  return (
    <Tooltip title={copied ? tp('copied') : tp('copy_model_id') + ' · ' + modelId}>
      <button
        className="mp-copy"
        type="button"
        aria-label={copied ? tp('copied') : tp('copy_model_id') + ' · ' + modelId}
        onClick={async (event) => {
          event.stopPropagation();
          if (await copyToClipboard(modelId)) setCopied(true);
          else message.error(t('tokens.copy_failed'));
        }}
      >
        {copied ? <Check size={15} /> : <Copy size={14} />}
      </button>
    </Tooltip>
  );
};

function featureLabels(raw: MarketplaceModel['feature_attributes']): string[] {
  if (!raw) return [];
  let values: unknown = raw;
  if (typeof raw === 'string') {
    try {
      values = JSON.parse(raw);
    } catch {
      values = raw.split(',');
    }
  }
  return Array.isArray(values)
    ? values.filter((value): value is string => typeof value === 'string').map(value => value.trim()).filter(Boolean)
    : [];
}

function ModelSummary({ model, groups, displayName, description, switcher }: {
  model: MarketplaceModel;
  groups: string[];
  displayName: (name?: string, english?: string, fallback?: string) => string;
  description: string;
  switcher: React.ReactNode;
}) {
  const { t: tp, i18n } = useTranslation('model_marketplace');
  const { t } = useTranslation();
  const variants = marketplaceVariants(model);
  const route = variants[0];
  const title = model.original_id || route.name || model.name || route.model_id;
  const provider = displayName(route.provider_name, route.provider_name_en, '');
  const types = new Set(variants.map(v => displayName(v.type_name, v.type_name_en, '')).filter(Boolean));
  const attributes = new Set(variants.flatMap(v => featureLabels(v.feature_attributes))
    .map(value => localizeFeatureTag(value, (key, raw) => t(key, displayName(raw, undefined, raw)))));
  return (
    <section className="mp-model-info">
      <div className="mp-detail-title">
        <MarketplaceIcon src={lobeIconSrc(route.logo || model.logo, route.provider_logo, modelBrand(route))} size={44} />
        <div>
          <h1>{title}</h1>
          <div className="mp-detail-providers">
            {provider && (
              <span>
                <MarketplaceIcon src={lobeIconSrc(route.provider_logo, null, route.provider_name_en || provider)} size={14} />
                {provider}
              </span>
            )}
            {isModelUnavailable(route) && <span className="mp-offline">{tp('unavailable')}</span>}
          </div>
        </div>
        {switcher}
      </div>
      <h2><Info size={14} aria-hidden />{tp('model_desc')}</h2>
      <p>{description || tp('no_desc')}</p>
      <div className="mp-route-summary">
        <ModelFormats {...modelModalities(route)} expanded />
        {route.context_length != null && route.context_length > 0 && (
          <span>{tp('context_window')} {route.context_length.toLocaleString(toDisplayLocale(i18n.language))}</span>
        )}
        {groups.length > 0 && <span>{tp('routes')} · {groups.join(' · ')}</span>}
      </div>
      <dl className="mp-specs">
        <div>
          <dt>{tp('model_type')}</dt>
          <dd>{types.size ? [...types].map(type => <span key={type}>{type}</span>) : '—'}</dd>
        </div>
        <div>
          <dt>{tp('capability_attributes')}</dt>
          <dd>{attributes.size ? [...attributes].map(value => <span key={value}>{value}</span>) : '—'}</dd>
        </div>
        <div>
          <dt>{tp('pricing_plan')}</dt>
          <dd>{tp('pricing_count', { count: variants.length })}</dd>
        </div>
        <div>
          <dt>{tp('updated_at')}</dt>
          <dd>{model.created_at ? formatApiDateTime(model.created_at, 'YYYY-MM-DD') : '—'}</dd>
        </div>
      </dl>
    </section>
  );
}

// Keep long provider lists to a single scrollable line until explicitly expanded.
function MarketplaceFacet({ label, selected, children }: {
  label: string;
  selected: string | number | null;
  children: React.ReactNode;
}) {
  const id = React.useId();
  const row = useRef<HTMLDivElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [overflow, setOverflow] = useState(false);
  useLayoutEffect(() => {
    const list = row.current;
    if (!list || expanded) return;
    const measure = () => {
      setOverflow(list.scrollWidth > list.clientWidth + 1);
      const active = list.querySelector<HTMLButtonElement>('[aria-pressed="true"]');
      if (!active) return;
      if (active.offsetLeft < list.scrollLeft || active.offsetLeft + active.offsetWidth > list.scrollLeft + list.clientWidth) {
        list.scrollLeft = active.offsetLeft - 8;
      }
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(list);
    return () => observer.disconnect();
  }, [selected, expanded, label]);

  return (
    <div className="mp-facet" role="group" aria-label={label}>
      <span>{label}</span>
      <div id={id} className="mp-options" data-expanded={expanded} ref={row}>{children}</div>
      {(overflow || expanded) && (
        <button type="button" className="mp-expand" aria-label={label} aria-controls={id}
          aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
          <ChevronDown size={16} aria-hidden />
        </button>
      )}
    </div>
  );
}

const MpSkel = ({ width, height, radius = 8, style }: { width: number | string; height: number; radius?: number; style?: React.CSSProperties }) => (
  <div className="mp-skel" style={{ width, height, borderRadius: radius, flexShrink: 0, ...style }} />
);

const MarketplaceModelsSkeleton = ({ isGrid, isXs }: { isGrid: boolean; isXs: boolean }) => {
  const count = isXs ? 4 : 9;
  return (
    <div className="mp-skeleton" aria-busy="true">
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 16 }}>
        <MpSkel width={18} height={18} radius={6} />
        <MpSkel width={72} height={16} radius={6} />
        <MpSkel width={40} height={20} radius={10} />
      </div>
      <div className={isGrid ? 'mp-grid' : 'mp-list'}>
        {Array.from({ length: count }, (_, i) => (
          <div
            key={i}
            className="mp-card mp-skel-card"
            style={{
              display: 'flex',
              flexDirection: 'column',
              padding: isGrid ? 15 : '16px 20px',
              minHeight: isGrid ? undefined : 88,
              cursor: 'default',
              pointerEvents: 'none',
            }}
          >
            <div style={{ display: 'flex', alignItems: 'flex-start', gap: isGrid ? 8 : 12 }}>
              <MpSkel width={isGrid ? 48 : 20} height={isGrid ? 48 : 20} radius={5} />
              <div style={{ flex: 1, minWidth: 0, paddingTop: 2 }}>
                <MpSkel width="72%" height={isGrid ? 18 : 16} radius={6} />
                <MpSkel width="38%" height={12} radius={6} style={{ marginTop: isGrid ? 4 : 6 }} />
              </div>
            </div>
            {isGrid && <div style={{ flex: 1, minHeight: 10 }} />}
            <div style={{
              display: 'grid',
              gridTemplateColumns: isGrid ? '1fr 1fr' : '1fr',
              gap: 16,
              marginTop: isGrid ? 0 : 12,
              paddingTop: isGrid ? 10 : 0,
            }}>
              <div>
                <MpSkel width={40} height={12} radius={4} />
                <MpSkel width={88} height={16} radius={6} style={{ marginTop: 8 }} />
              </div>
              {isGrid && (
                <div>
                  <MpSkel width={40} height={12} radius={4} />
                  <MpSkel width={96} height={16} radius={6} style={{ marginTop: 8 }} />
                </div>
              )}
            </div>
          </div>
        ))}
      </div>
    </div>
  );
};

const ModelMarketplace: React.FC = () => {
  const { t: _t, i18n } = useTranslation();
  const { t: tp } = useTranslation('model_marketplace');
  const uiLang = marketplaceLang(i18n.language);
  const locale = toDisplayLocale(uiLang);
  const formatDecimal = useMemo(() => marketplaceNumber(locale), [locale]);
  const formatRate = modelRateNumber(locale);
  const displayClassName = (
    name?: string,
    nameEn?: string,
    fallback = tp('other_category', 'Other')
  ) => isTextModelType(name) || isTextModelType(nameEn)
    ? _t('models.sys_names.chat')
    : localizedClassificationName(name, nameEn, i18n.language, fallback);
  const localizedModelDescription = (model: MarketplaceModel) => descriptionFor(model, uiLang);
  const localizedGroupName = (group: MarketplaceGroup) =>
    localizeGroupName(group, uiLang, tp('default_group', '默认分组'));
  const { settings } = useSettingsStore();
  const navigate = useNavigate();
  const [selectedCurrencyCode, setSelectedCurrencyCode] = useState<string>('');
  const { announcements, unreadCount, announcementsDrawerVisible, setAnnouncementsDrawerVisible } = usePublicAnnouncements();
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState(false);
  const [forbidden, setForbidden] = useState(false);
  const [models, setModels] = useState<MarketplaceModel[]>([]);
  const [groupedModels, setGroupedModels] = useState<MarketplaceModel[]>([]);
  const [providers, setProviders] = useState<FilterItem[]>([]);
  const [types, setTypes] = useState<FilterItem[]>([]);
  const [groups, setGroups] = useState<MarketplaceGroup[]>([]);
  const [trendingConfig, setTrendingConfig] = useState<any>(null);
  const [trendingQuery, setTrendingQuery] = useState('');
  const [sortBy, setSortBy] = useState<'popular' | 'name' | 'newest'>('popular');
  const [searchParams, setSearchParams] = useSearchParams();
  const modelParam = searchParams.get('model');
  const detail = useMemo(
    () => resolveModelLink(modelParam, groupedModels, models),
    [modelParam, groupedModels, models],
  );
  const groupParam = searchParams.get('group');
  const selectedModel = useMemo(() => filterDetailGroup(detail?.model, groupParam), [detail, groupParam]);
  const selectedVariantId = detail?.selectedVariantId;
  const selectedRoute = selectedModel && marketplaceVariants(selectedModel)[0];
  const [expandedPrice, setExpandedPrice] = useState<string | null>(null);
  const [switching, setSwitching] = useState(false);
  const panel = searchParams.get('panel');
  const showApi = panel === 'api';
  const [visibleCount, setVisibleCount] = useState(MARKETPLACE_BATCH);
  const [mobileFilters, setMobileFilters] = useState(false);
  const listScrollY = useRef(0);
  const listTrigger = useRef('');
  const loadMoreRef = useRef<HTMLDivElement>(null);

  const typeParam = searchParams.get('type') || searchParams.get('category') || searchParams.get('type_id');
  const providerParam = searchParams.get('provider') || searchParams.get('providers') || searchParams.get('provider_id');
  const discountParam = searchParams.get('discount');
  const qParam = searchParams.get('q') || searchParams.get('keyword');
  const tabParam = searchParams.get('tab') || searchParams.get('view');
  const selectedType = resolveFilterId(typeParam, types, (type, token) =>
    isTextModelType(token) && (isTextModelType(type.name) || isTextModelType(type.name_en)),
  );
  const selectedProvider = resolveFilterId(providerParam, providers, (item, token) =>
    item.provider_type?.toLowerCase() === token || item.name_en?.toLowerCase() === token ||
      (isAlibaba(item.name) && isAlibaba(token)),
  );
  const selectedGroup = groupParam && groupParam.trim() ? groupParam.trim() : 'all';
  const discountFilter = discountParam === 'special' ? 'special' : null;
  const input = parseFormat(searchParams.get('input'));
  const output = parseFormat(searchParams.get('output'));
  const selection = useMemo<Selection>(() => ({
    type: selectedType, provider: selectedProvider, group: selectedGroup, input, output,
  }), [selectedType, selectedProvider, selectedGroup, input, output]);
  const searchKeyword = qParam ?? '';
  // 带筛选的旧链接一律展示目录，避免推荐页对全部模型套用不可见的分组倍率。
  const hasCatalogParams = Boolean(input || output || typeParam || providerParam || groupParam || discountParam || qParam);
  const activeView = !hasCatalogParams && tabParam !== 'models' && trendingConfig?.enabled === true
    ? 'trending'
    : 'models';

  const activeGroupObj = useMemo(
    () => (selectedGroup !== 'all' ? groups.find((g) => g.name === selectedGroup) : undefined),
    [groups, selectedGroup],
  );
  const groupApplies = activeGroupObj && (!selectedRoute || selectedRoute.groups?.includes(activeGroupObj.name));
  const activeGroupRatio = groupApplies && Number(activeGroupObj.ratio_num) > 0 ? Number(activeGroupObj.ratio_num) : 1;

  const choices = useMemo(() => modelChoices(groupedModels.length ? groupedModels : models, groupApplies ? selectedGroup : undefined),
    [groupedModels, models, groupApplies, selectedGroup]);
  const related = useMemo(() => selectedModel && !showApi
    ? peersFor(choices, marketplaceVariants(selectedModel), item => item.billing && !item.billing_invalid && !isModelUnavailable(item))
    : [], [choices, selectedModel, showApi]);
  useEffect(() => { setSwitching(false); }, [modelParam]);

  const patchMarketplaceParams = (patch: MarketplaceQueryPatch) => {
    const next = new URLSearchParams(searchParams);
    if (patch.tab || activeView === 'models') {
      next.set('tab', patch.tab ?? 'models');
      next.delete('view');
    }
    if (patch.type !== undefined) {
      next.delete('category');
      next.delete('type_id');
      if (patch.type === null) next.delete('type');
      else next.set('type', String(patch.type));
    }
    if (patch.provider !== undefined) {
      next.delete('providers');
      next.delete('provider_id');
      if (patch.provider === null) next.delete('provider');
      else next.set('provider', String(patch.provider));
    }
    if (patch.group !== undefined) {
      if (!patch.group || patch.group === 'all') next.delete('group');
      else next.set('group', patch.group);
    }
    if (patch.discount !== undefined) {
      if (!patch.discount) next.delete('discount');
      else next.set('discount', patch.discount);
    }
    if (patch.q !== undefined) {
      next.delete('keyword');
      if (patch.q) next.set('q', patch.q);
      else next.delete('q');
    }
    for (const key of ['input', 'output'] as const) {
      const value = patch[key];
      if (value === null) next.delete(key);
      else if (value) next.set(key, value);
    }
    if (patch.closeModel) {
      next.delete('model');
      next.delete('panel');
    }
    setSearchParams(next, { replace: patch.q !== undefined && !patch.closeModel });
  };

  const setSelectedModel = (model: MarketplaceModel | null, panel?: 'api' | 'pricing') => {
    if (model && !selectedModel) {
      listScrollY.current = window.scrollY;
      listTrigger.current = document.activeElement?.closest('.mp-card')
        ? document.activeElement.id : '';
    }
    // Directory cards already represent one concrete, matched route.
    // Configured topics may instead link to a whole family.
    let target = model;
    if (model && activeView === 'trending') {
      const options = marketplaceVariants(model);
      const query = trendingQuery.trim();
      target = options.find(v => v.model_id === query)
        ?? options.find(v => v.model_id?.toLowerCase() === query.toLowerCase())
        ?? options.find(v => modelMatchesKeyword(v, query))
        ?? options[0];
    }
    const next = modelLinkParams(searchParams, target);
    if (panel) next.set('panel', panel);
    else next.delete('panel');
    setSearchParams(next);
  };

  const handleNavTrending = () => {
    setTrendingQuery('');
    patchMarketplaceParams({
      tab: 'trending',
      type: null,
      provider: null,
      group: null,
      input: null,
      output: null,
      discount: null,
      q: null,
      closeModel: true,
    });
  };

  const handleNavAllModels = () => {
    patchMarketplaceParams({
      tab: 'models',
      type: null,
      closeModel: true,
    });
  };

  const handleNavType = (t: FilterItem) => {
    patchMarketplaceParams({
      tab: 'models',
      type: selectedType !== null && String(selectedType) === String(t.id) ? null : t.id,
      closeModel: true,
    });
  };

  const [viewMode, setViewMode] = useState<'list' | 'grid'>('grid');
  const [showDiscount, setShowDiscount] = useState(() => {
    try {
      return localStorage.getItem('model_marketplace_discount_display') !== '0';
    } catch {
      return true;
    }
  });
  const setDiscountDisplay = (on: boolean) => {
    setShowDiscount(on);
    try {
      localStorage.setItem('model_marketplace_discount_display', on ? '1' : '0');
    } catch {
      /* 隐私模式写不进本地存储时，本次会话仍然生效 */
    }
  };
  const screens = useBreakpoint();
  const compact = !screens.lg;
  const phone = !screens.md;
  useEffect(() => {
    if (!compact) setMobileFilters(false);
  }, [compact]);
  const [collapsed, setCollapsed] = useState(() => {
    try { return localStorage.getItem('model_marketplace_sidebar_collapsed') === 'true'; }
    catch { return false; }
  });

  const toggleFilters = () => {
    if (!screens.lg) {
      setMobileFilters(true);
      return;
    }
    setCollapsed(!collapsed);
    try {
      localStorage.setItem('model_marketplace_sidebar_collapsed', JSON.stringify(!collapsed));
    } catch { /* Private browsing may disable storage. */ }
  };

  const siteName = settings?.site?.name || 'LAIAI';
  const currencySymbol = catalogueSymbol(settings?.currency);
  const auxiliaryCurrencies = useMemo(() => {
    const list = settings?.currency?.auxiliary_currencies;
    return Array.isArray(list) ? list.filter(c => c.enabled && c.symbol && Number.isFinite(Number(c.exchange_rate)) && Number(c.exchange_rate) > 0) : [];
  }, [settings?.currency?.auxiliary_currencies]);

  useEffect(() => {
    fetchData();
  }, []);

  useEffect(() => {
    if (selectedModel) {
      document.title = `${selectedModel.original_id || selectedModel.name} - ${tp('page_title')}`;
    } else {
      document.title = `${siteName} - ${tp('page_title')}`;
    }
  }, [selectedModel, siteName, tp]);

  const fetchData = async () => {
    try {
      setLoading(true);
      setLoadError(false);

      const res = await (request.get('/marketplace/public') as Promise<any>);
      if (res) {
        const entries = (res.models || []).map(publicModel);
        setModels(entries);
        setGroupedModels(res.grouped_models?.length ? res.grouped_models.map(publicModel) : entries);
        setProviders((res.providers || []).map(publicProvider));
        setTypes(res.types || []);
        setGroups(Array.isArray(res.groups) ? res.groups : []);
        if (res.trending_config) {
          setTrendingConfig(res.trending_config);
        }
        if (res.icon_versions && typeof res.icon_versions === 'object') setLobeIconVersions(res.icon_versions, true);
      }
    } catch (e: any) {
      if (e?.response?.status === 403 || e?.status === 403) {
        setForbidden(true);
      } else {
        setLoadError(true);
      }
    } finally {
      setLoading(false);
    }
  };

  const matchesDiscountFilter = (model: MarketplaceModel, offer = discountFilter) => {
    if (!offer) return true;
    return !!model.billing && !model.billing_invalid && (getEffectiveMarketplaceDiscount(model) ?? 1) < 1;
  };

  const matchingModels = useMemo(() => {
    const kw = searchKeyword.trim().toLowerCase();
    if (!kw) return groupedModels;
    const matchesSearch = textCategoryFilter(kw) ?? ((m: MarketplaceModel) =>
      modelMatchesKeyword(m, searchKeyword) || providerMatches(m, kw) ||
      [m.original_id, m.model_id, m.name, m.type_name_en, m.description, m.description_en, m.model_description,
        localizedModelDescription(m),
        displayClassName(m.type_name, m.type_name_en, ''), displayClassName(m.provider_name, m.provider_name_en, '')]
        .some(value => value?.toLowerCase().includes(kw)));
    return groupedModels.flatMap(family => {
      const variants = marketplaceVariants(family).filter(matchesSearch);
      return variants.length ? [{ ...family, variants }] : [];
    });
  }, [groupedModels, searchKeyword, uiLang]);

  const filteredModels = useMemo(() => {
    const result: MarketplaceModel[] = [];
    for (const family of matchingModels) {
      const candidates = selectRoutes(family, selection, v => matchesDiscountFilter(v));
      if (!candidates.length) continue;
      const first = candidates.find(v => v.model_id === searchKeyword.trim())
        ?? candidates.find(v => v.model_id?.toLowerCase() === searchKeyword.trim().toLowerCase())
        ?? candidates.find(v => !isModelUnavailable(v)) ?? candidates[0];
      result.push({
        ...first, variants: [first, ...candidates.filter(v => v !== first)],
        variant_count: candidates.length,
      });
    }

    if (sortBy === 'popular') {
      const brandRank = new Map(providers.map((p, index) => [String(p.id), index]));
      const rankOf = (m: MarketplaceModel) => {
        const rank = brandRank.get(String(m.provider_id));
        return rank == null ? brandRank.size + 1 : rank;
      };
      result.sort((a, b) =>
        rankOf(a) - rankOf(b)
        || ((Number(b.sort_order) || 0) - (Number(a.sort_order) || 0))
        || ((Number(b.id) || 0) - (Number(a.id) || 0))
      );
    } else if (sortBy === 'name') {
      result.sort((a, b) => (a.original_id || a.name).localeCompare(b.original_id || b.name));
    } else if (sortBy === 'newest') {
      result.sort((a, b) => (parseApiTimeAsUtc(b.created_at)?.getTime() ?? 0) - (parseApiTimeAsUtc(a.created_at)?.getTime() ?? 0));
    }

    return result;
  }, [matchingModels, providers, selection, discountFilter, searchKeyword, sortBy]);

  const sections = useMemo(
    () => catalogueSections(filteredModels, providers, types, sortBy, selectedType, visibleCount),
    [filteredModels, providers, types, sortBy, selectedType, visibleCount],
  );

  useEffect(() => {
    setExpandedPrice(null);
    setVisibleCount(MARKETPLACE_BATCH);
    listScrollY.current = 0;
    listTrigger.current = '';
    window.scrollTo({ top: 0, behavior: 'instant' });
  }, [selection, discountFilter, searchKeyword, sortBy, activeView]);

  // The shorter detail DOM clamps scrollY before layout cleanup. Track it
  // while the long list is actually visible, including browser back/forward.
  useLayoutEffect(() => {
    if (selectedModel) {
      window.scrollTo({ top: 0, behavior: 'instant' });
      return;
    }
    window.scrollTo({ top: listScrollY.current, behavior: 'instant' });
    if (listTrigger.current) document.getElementById(listTrigger.current)?.focus({ preventScroll: true });
    const remember = () => { listScrollY.current = window.scrollY; };
    window.addEventListener('scroll', remember, { passive: true });
    return () => window.removeEventListener('scroll', remember);
  }, [selectedModel]);

  useEffect(() => {
    const target = loadMoreRef.current;
    if (!target || visibleCount >= filteredModels.length) return;
    const observer = new IntersectionObserver((entries) => {
      if (!entries.some((entry) => entry.isIntersecting)) return;
      setVisibleCount((count) => Math.min(count + MARKETPLACE_BATCH, filteredModels.length));
    }, { rootMargin: '320px' });
    observer.observe(target);
    return () => observer.disconnect();
  }, [visibleCount, filteredModels.length, selectedModel, loading, activeView]);

  const counts = useMemo(() => {
    const count = (patch: Partial<Selection>, offer = discountFilter) => {
      const next = { ...selection, ...patch };
      return matchingModels.filter(m => selectRoutes(m, next, v => matchesDiscountFilter(v, offer)).length).length;
    };
    const entries = (items: FilterItem[], key: 'type' | 'provider') =>
      Object.fromEntries(items.map(({ id }) => [id, count({ [key]: id })]));
    return {
      all: count({ type: null }), types: entries(types, 'type'), providers: entries(providers, 'provider'),
      groups: Object.fromEntries(groups.map(({ name }) => [name, count({ group: name })])),
      anyGroup: count({ group: 'all' }), special: count({}, 'special'),
      input: formats.map(format => ({ format, total: count({ input: format }) })),
      output: formats.map(format => ({ format, total: count({ output: format }) })),
    };
  }, [matchingModels, selection, discountFilter, types, providers, groups]);

  const handleProviderToggle = (id: number | string) => {
    const nextProvider = selectedProvider !== null && String(selectedProvider) === String(id) ? null : id;
    const kw = searchKeyword.trim().toLowerCase();
    const qIsProviderName = !!kw && providers.some(p => matchesProviderQuery(p, kw));
    patchMarketplaceParams({
      tab: 'models',
      provider: nextProvider,
      q: qIsProviderName ? null : undefined,
      closeModel: true,
    });
  };

  const hasActiveFilters = !!input || !!output || selectedType !== null || selectedProvider !== null || selectedGroup !== 'all' || discountFilter !== null || !!searchKeyword.trim();

  const clearFilters = () => {
    patchMarketplaceParams({
      tab: 'models',
      type: null,
      provider: null,
      group: null,
      input: null,
      output: null,
      discount: null,
      q: null,
      closeModel: true,
    });
  };

  const c = {
    cardBg: 'var(--ui-panel)',
    cardBorder: 'var(--ui-line)',
    text1: 'var(--ui-ink)',
    text2: 'var(--ed-fg-75)',
    text3: 'var(--ui-muted)',
    textMuted: 'var(--ui-muted)',
    accent: 'var(--ui-accent)',
    link: 'var(--ui-accent)',
    activeBg: 'var(--ui-tint)',
    activeBorder: 'var(--ed-border-strong)',
  };

  const resolveDurationUnit = (rule: string, ext: any) => tp(durationUnitKey(rule, ext?.duration_unit));

  const formatMarketplaceDiscountBadgeText = (discount: number): string => {
    if (discount <= 0) return tp('free');
    if (discount > 1) return `${Number(discount.toFixed(3))}${tp('unit_multiplier')}`;
    const params = {
      percent: formatDecimal(Number(((1 - discount) * 100).toFixed(1))),
      discount: Number((discount * 10).toFixed(2)),
    };
    return tp('discount_percent_off', params);
  };

  const formatPrice = (price: number | string | undefined | null, discountModel: MarketplaceModel, digits: 4 | 6 = 6) => {
    if (price === undefined || price === null || price === '') return '-';
    const num = Number(price) * modelGroupRatio(discountModel, groupApplies ? activeGroupObj : undefined);
    if (!Number.isFinite(num)) return '—';
    const currency = auxiliaryCurrencies.find(curr => curr.code === selectedCurrencyCode);
    const getRaw = (value: number) => marketplaceAmount(value, currencySymbol, digits, currency);
    const raw = getRaw(num);

    const effectiveDiscount = getEffectiveMarketplaceDiscount(discountModel);
    if (effectiveDiscount !== null) {
      const discountedNum = num * effectiveDiscount;
      const discountedRaw = getRaw(discountedNum);
      if (!showDiscount || effectiveDiscount >= 1 || discountedRaw === raw) return discountedRaw;
      return (
        <span className="mp-price-pair">
          <span className="mp-original-price" style={{
            textDecorationLine: 'line-through',
            textDecorationColor: c.text3,
            textDecorationThickness: '1px',
            color: c.text3,
            fontSize: '0.95em',
            fontWeight: 500,
          }}>{raw}</span>
          <span style={{ color: c.accent, fontWeight: 650 }}>{discountedRaw}</span>
        </span>
      );
    }
    return raw;
  };

  const renderPriceGridTable = (title: string, items: { label: string, price: number | undefined | null, unit: string, showZero?: boolean, column?: number, resolution?: string }[], variant: any, discount?: number, discountLabel: string = tp('offpeak_discount_prefix'), subRate: number = 1) => {
    const validItems = items.filter(item => Number(item.price) > 0 || (item.showZero && item.price === 0));
    if (!validItems.length) return null;
    const resolutions = [...new Set(validItems.map(item => item.resolution).filter(Boolean))];
    return (
      <div className="mp-rate-block">
        {title && <div style={{ fontSize: 12, fontWeight: 600, color: c.text2, marginBottom: 1 }}>{title}</div>}
        <div className="mp-detail-rates">
          {validItems.map((item, idx) => (
            <div key={idx} className="mp-rate-cell" data-column={item.column}
              style={item.resolution ? { '--mp-row': resolutions.indexOf(item.resolution) + 1 } as React.CSSProperties : undefined}>
              <span title={item.label}>{item.label}:</span>
              <strong>
                {item.unit === tp('unit_multiplier')
                  ? Number(item.price).toFixed(2)
                  : formatPrice(Number(item.price) * subRate, variant)}
                <small>{item.unit}</small>
              </strong>
            </div>
          ))}
        </div>
        {discount !== undefined && discount !== 1 && (
          <div style={{ fontSize: 11, color: c.text3, marginTop: 1 }}>{discountLabel}{discount}</div>
        )}
      </div>
    );
  };

  const falPriceItems = (duration: number, ext: Record<string, unknown>) => {
    const { free, rate } = falReferenceRates(ext);
    const items = [{ label: _t('rate_display.video_output_gen'), price: duration, unit: tp('unit_per_second') }];
    if (rate > 0) {
      const label = [
        _t('rate_display.ref_assets'),
        free > 0 && _t('rate_display.free_tokens', { tokens: formatDecimal(free) }),
        free > 0 && _t('rate_display.extra'),
      ].filter(Boolean).join(' · ');
      items.push({ label, price: rate, unit: _t('rate_display.per_1k_tokens') });
    }
    return items.filter(item => item.price > 0);
  };

  const searchPriceItem = (price: number) => ({
    label: _t('rate_display.web_search'), unit: _t('rate_display.per_1k_queries'), price,
  });
  const extraImageItem = (billing: Record<string, unknown>, ext: Record<string, unknown>) => {
    const extra = extraImagePrice(billing, ext);
    return extra && {
      freeCount: extra.start - 1, label: tp('extra_input_image_from_n', { n: extra.start }), unit: tp('unit_per_image'), price: extra.price,
    };
  };

  const renderCardPrice = (model: MarketplaceModel, featured = false) => {
    if (model.billing_invalid) return renderBillingInvalid();
    const billing = model.billing;
    if (!billing) return <span className="mp-offline">{tp('unconfigured')}</span>;
    const { billing_type, fixed_rate, duration_rate, billing_rule, extended_config, pricing_tiers } = billing;

    const ext = safeParseJson(extended_config);
    const tiers = usesPricingTiers(billing_rule) ? safeParseJson(pricing_tiers, []) : [];

    const priceLine = (label: string, amount: React.ReactNode, unit: string) => (
      <span className="mp-rate">
        {label && <span>{label}</span>}
        <strong>{amount}<small>{unit}</small></strong>
      </span>
    );

    const freeBadge = <span className="mp-deal">{tp('free')}</span>;

    const priceItems: React.ReactNode[] = [];
    let extra: ReturnType<typeof searchPriceItem> | null = extraImageItem(billing, ext);
    const cardAmount = (value: number) => formatPrice(value, model, 4);
    const startLabel = featured ? '' : tp('starts_at') + ':';

    const pushMinPrice = (rates: (number | undefined | null)[], unit: string) => {
      const activeRates = rates.map(r => Number(r)).filter(r => !isNaN(r) && r > 0);
      if (activeRates.length > 0) {
        priceItems.push(priceLine(startLabel, cardAmount(Math.min(...activeRates)), unit));
      }
    };

    if (billing_type === 'tokens') {
      const quote = tokenPricing(billing, ext, tiers);
      if (quote.disabled) return <span>{tp('gpt_billing_disabled')}</span>;
      if (quote.free) return freeBadge;
      for (const { label, price } of tokenCardPrices(quote)) {
        priceItems.push(priceLine(label === 'starts_at' ? startLabel : tp(label), cardAmount(price), '/1M'));
      }
      if (quote.searchRate) extra = searchPriceItem(quote.searchRate);
    } else if (billing_type === 'requests') {
      if (billing_rule === 'image_resolution' && Array.isArray(tiers) && tiers.length > 0) {
        pushMinPrice(tiers.filter(t => t.enabled !== false).map(t => t.rate), tp('unit_per_image'));
      }
      else if (billing_rule === 'image_resolution_io' && Array.isArray(tiers) && tiers.length > 0) {
        pushMinPrice(tiers.filter(t => t.enabled !== false).flatMap(t => [t.input_rate, t.rate]), tp('unit_per_image'));
      }
      else if (billing_rule === 'image_size_pixel' && Array.isArray(tiers) && tiers.length > 0) {
        const rates = tiers.filter(t => t.enabled !== false)
          .flatMap(t => t.quality_pricing ? [t.rate_low, t.rate_medium, t.rate_high] : [t.rate]);
        pushMinPrice(rates, tp('unit_per_image'));
      }
      else if (billing_rule === 'volc_seedream_pro' && Array.isArray(tiers) && tiers.length > 0) {
        const rates = tiers.filter(t => t.enabled !== false).flatMap(t => [Number(t.rate), Number(t.layer_rate)]).filter(r => !isNaN(r) && r > 0);
        pushMinPrice(rates, tp('unit_per_image'));
      }
      else if (billing_rule === 'vidu_image') {
        pushMinPrice(tableRates(ext, billing_rule).map(([, rate]) => rate), tp('unit_per_image'));
      }
    } else if (billing_type === 'duration') {
      if ((billing_rule === 'video_resolution' || billing_rule === 'minimax_h3') && Array.isArray(tiers) && tiers.length > 0) {
        pushMinPrice(tiers.filter(t => t.enabled !== false).map(t => t.rate), tp('unit_per_second'));
      }
      else if ((billing_rule === 'video_seconds_io' || billing_rule === 'video_seconds_ref') && Array.isArray(tiers) && tiers.length > 0) {
        const rates = tiers.filter(t => t.enabled !== false)
          .flatMap(t => videoSecondPrices(t, billing_rule, ext).map(([, price]) => price));
        pushMinPrice(rates, tp('unit_per_second'));
      }
      else if (billing_rule === 'kling4_video') {
        const values = kling4Rates(ext).flatMap(rates => [rates.withInput, rates.noInput]);
        pushMinPrice(values, tp('unit_per_second'));
      }
      else if (['kling_video', 'vidu_video', 'volc_enhance_cascade', 'volc_audio_gen'].includes(billing_rule)) {
        pushMinPrice(tableRates(ext, billing_rule).map(([, rate]) => rate), resolveDurationUnit(billing_rule, ext));
      }
      else if (billing_rule === 'video_quality' && Array.isArray(tiers) && tiers.length > 0) {
        pushMinPrice(tiers.filter(t => t.enabled !== false).map(t => t.rate), tp('unit_per_second'));
      }
      else if (billing_rule === 'fal_ref_video') {
        for (const item of falPriceItems(Number(duration_rate), ext)) {
          priceItems.push(priceLine(item.label, cardAmount(item.price), item.unit));
        }
      }
    }

    const baseRate = billing_type === 'requests' ? fixed_rate : billing_type === 'duration' ? duration_rate : null;
    if (!priceItems.length && Number(baseRate) > 0) {
      const unit = billing_type === 'requests' ? tp(requestUnitKey(billing_rule)) : resolveDurationUnit(billing_rule, ext);
      priceItems.push(priceLine('', cardAmount(Number(baseRate)), unit));
    }
    // Conditional charges belong to the full price breakdown. If there is no
    // base price, keep the only charge here rather than advertising it as free.
    if (!priceItems.length && extra) priceItems.push(priceLine(extra.label, cardAmount(extra.price), extra.unit));
    if (!priceItems.length && baseRate != null && baseRate !== '' && Number(baseRate) === 0) return freeBadge;

    if (priceItems.length > 0) {
      const visibleItems = priceItems.slice(0, featured ? 2 : 3);
      const hasMore = priceItems.length > visibleItems.length;
      
      return (
        <div className="mp-prices">
          {visibleItems.map((item, idx) => (
             <div key={idx} style={{ maxWidth: '100%', lineHeight: 1.5 }}>{item}</div>
          ))}
          {hasMore && (
             <div style={{ fontSize: 11, color: c.text3, marginTop: 2 }}>
               +{priceItems.length - visibleItems.length} {tp('more', '更多')}...
             </div>
          )}
        </div>
      );
    }
    return <span className="mp-offline">{tp('unconfigured')}</span>;
  };

  const renderScheduleBadge = (model: MarketplaceModel) => {
    const ext = safeParseJson(model.billing?.extended_config);
    if (ext?.enable_time_multipliers !== true || !Array.isArray(ext.time_multipliers) || !ext.time_multipliers.length) return null;
    return (
      <Tooltip destroyOnHidden trigger={['hover', 'focus', 'click']} title={() => <BillingSchedule ext={ext} brief />}>
        <button type="button" className="mp-schedule-toggle" aria-label={tp('time_multiplier') + ' · ' + model.model_id}>
          <Clock size={12} aria-hidden />{tp('offpeak_discount')}
        </button>
      </Tooltip>
    );
  };

  const renderBillingInvalid = () => (
    <Tooltip title={tp('billing_invalid_tip', '该模型未配置有效计费，暂不可调用')}>
      <span style={{
        fontSize: 11,
        fontWeight: 500,
        padding: '2px 8px',
        borderRadius: 4,
        background: 'rgba(255,77,79,0.08)',
        color: 'var(--ui-error)',
        border: '1px solid rgba(255,77,79,0.3)',
        whiteSpace: 'nowrap',
      }}>
        {tp('billing_invalid', '计费失效')}
      </span>
    </Tooltip>
  );

  const renderUniversalPriceDetailsInner = (variant: any, subRate: number = 1) => {
    if (variant.billing_invalid) return renderBillingInvalid();
    const billing = variant.billing;
    if (!billing) return <span style={{ color: c.text3, fontSize: 13 }}>{tp('unconfigured', 'Unconfigured')}</span>;

    const isTokens = billing.billing_type === 'tokens';
    const isRequests = billing.billing_type === 'requests';
    const isDuration = billing.billing_type === 'duration';
    const br = billing.billing_rule;

    const ext = safeParseJson(billing.extended_config);
    const tiers = usesPricingTiers(br) ? safeParseJson(billing.pricing_tiers, []) : [];
    const billingLabel = (key: string) => translateBillingKey(key, tp, uiLang !== 'zh' && uiLang !== 'zh-TW');

    if (isTokens) {
      const quote = tokenPricing(billing, ext, tiers);
      if (quote.disabled) return <span>{tp('gpt_billing_disabled')}</span>;
      if (quote.free) return <span>{tp('free')}</span>;
      if (!quote.summary.length && !quote.searchRate) return <span>{tp('unconfigured')}</span>;
      return (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          {quote.sections.map(({ rows, limit }, index) => {
            let title = br === 'kimi_chat' ? tp('kimi_chat_rates') : br === 'claude' ? tp('claude_rates') : '';
            if (limit) {
              const input = limit.input > 0 ? '≤' + formatDecimal(limit.input) + 'k' : tp('unlimited');
              title = tp('tier') + ' ' + (index + 1) + ': ' + tp('input') + ' ' + input;
              if (limit.output > 0) title += ' | ' + tp('output') + ' ≤' + formatDecimal(limit.output) + 'k';
            }
            const items = rows.map(row => {
              const { price, resolution, when, compact } = row;
              const context = resolution ? billingLabel(resolution) : when ? tp(when) : '';
              const label = tp(tokenDetailLabel(row, !!limit));
              return {
                label: context ? context + ' (' + label + ')' : label,
                price, unit: '/ 1M',
                resolution, column: resolution ? (row.label === 'with_input_video' ? 1 : 2) : undefined,
                showZero: !!limit || br === 'multimodal' || br === 'gpt_billing' || compact === 'starts_at',
              };
            });
            const offline = br === 'seedance1.5pro' ? ext.offline_discount ?? 0.5 : undefined;
            return (
              <React.Fragment key={index}>
                {renderPriceGridTable(title, items, variant, offline, tp('offline_discount_prefix'), subRate)}
              </React.Fragment>
            );
          })}
          {quote.searchRate > 0 && renderPriceGridTable('', [searchPriceItem(quote.searchRate)], variant, undefined, undefined, subRate)}
        </div>
      );
    }

    const extra = extraImageItem(billing, ext);
    const imgRefStr = br === 'per_image' && ext.image_ref_multiplier != null && Number(ext.image_ref_multiplier) !== 1
      ? ` (${tp('img2img', '图生图')}×${ext.image_ref_multiplier})` : '';

    if (tiers.length > 0) {
      const items: any[] = [];
      const unit = isDuration ? resolveDurationUnit(br, ext) : tp(requestUnitKey(br));
      tiers.filter((tier: any) => tier.enabled !== false).forEach((tier: any) => {
        let label = tp('specification');
        if (tier.resolution && tier.fps_range) {
          label = `${tier.resolution} | ${tier.fps_range === '<=30' ? '≤30fps' : tier.fps_range === '>30' ? '>30fps' : tier.fps_range}`;
        } else if (tier.resolution) {
          label = tier.resolution;
        } else if (tier.size) {
          label = tier.size;
        } else if (tier.max_pixels_wan !== undefined) {
          const limit = ['zh', 'zh-TW', 'ja', 'ko'].includes(uiLang)
            ? `${tier.max_pixels_wan}${tp('ten_thousand_suffix')}`
            : (Number(tier.max_pixels_wan) * 10000).toLocaleString(locale);
          label = `${tp('output_total_pixels')} <= ${limit}`;
        }
        if (tier.quality_pricing) {
          items.push({ label: `${label} (${tp('quality_low')})`, price: tier.rate_low, unit });
          items.push({ label: `${label} (${tp('quality_medium')})`, price: tier.rate_medium, unit });
          items.push({ label: `${label} (${tp('quality_high')})`, price: tier.rate_high, unit });
        } else if (br === 'image_resolution_io') {
          items.push({ label: `${label} ${tp('image_input')}`, price: tier.input_rate, unit });
          items.push({ label: `${label} ${tp('image_generation')}`, price: tier.rate, unit });
        } else if (br === 'video_seconds_io' || br === 'video_seconds_ref') {
          for (const [key, price] of videoSecondPrices(tier, br, ext)) {
            items.push({ label: `${label} ${tp(key)}`, price, unit });
          }
        } else {
          items.push({ label, price: tier.rate, unit });
          if (br === 'volc_seedream_pro' && Number(tier.layer_rate) > 0) {
            items.push({ label: `${label} ${tp('layer_suffix', '(图层)')}`, price: tier.layer_rate, unit });
          }
        }
      });
      if (items.some(item => Number(item.price) > 0)) {
        return (
          <>
            {extra && <div className="mp-free-images">
              {tp('free_images_then_extra', { n: extra.freeCount })}
              {formatPrice(extra.price * subRate, variant)}{extra.unit}
            </div>}
            {renderPriceGridTable(isDuration ? tp('duration_by_resolution') : '', items, variant, undefined, undefined, subRate)}
          </>
        );
      }
    }

    const table = tableRates(ext, br);
    if (table.length > 0) {
      const unit = isDuration ? resolveDurationUnit(br, ext) : tp(requestUnitKey(br));
      if (br === 'volc_audio_gen') {
        const order = ['text', 'ref_no_video', 'ref_video', 'dubbing', 'separate'];
        const rank = (key: string) => {
          const index = order.indexOf(key.trim().toLowerCase());
          return index < 0 ? order.length : index;
        };
        table.sort(([a], [b]) => rank(a) - rank(b) || a.localeCompare(b));
      }
      const items = table.map(([key, price]) => ({
        label: br === 'volc_audio_gen' && key.trim().toLowerCase() === 'text'
          ? tp('billing_key_audio_text', '文生音频') : billingLabel(key),
        price, unit,
      }));
      const discount = br === 'vidu_video' && Number(ext.offpeak_discount) < 1 ? ext.offpeak_discount : undefined;
      return renderPriceGridTable('', items, variant, discount, undefined, subRate);
    }

    if (isDuration && br === 'fal_ref_video') {
      const items = falPriceItems(Number(billing.duration_rate), ext);
      if (items.length) return renderPriceGridTable('', items, variant, undefined, undefined, subRate);
    }

    if (isDuration && br === 'kling_video') {
      const items = [
        { label: tp('base_unit_price'), price: billing.duration_rate, unit: tp('unit_per_second') },
        ...klingMultipliers(ext).map(([key, price]) => ({ label: tp(key), price, unit: tp('unit_multiplier') })),
      ];
      return renderPriceGridTable(tp('kling_video_multiplier_details'), items, variant, undefined, undefined, subRate);
    }

    if (isDuration && br === 'kling4_video') {
      const items = kling4Rates(ext).flatMap(({ resolution, withInput, noInput }) => [
        { label: `${resolution.toUpperCase()} (${tp('with_input_video')})`, price: withInput, unit: tp('unit_per_second') },
        { label: `${resolution.toUpperCase()} (${tp('without_input_video')})`, price: noInput, unit: tp('unit_per_second') },
      ]);
      return renderPriceGridTable(tp('kling4_rates'), items, variant, undefined, undefined, subRate);
    }

    const items: any[] = [];
    const fRate = Number(billing.fixed_rate);
    const dRate = Number(billing.duration_rate);
    if (isRequests && fRate > 0) {
      items.push({ label: tp('fixed_rate'), price: fRate, unit: tp(requestUnitKey(br)) });
    } else if (isDuration && dRate > 0) {
      items.push({ label: tp('duration_rate'), price: dRate, unit: resolveDurationUnit(br, ext) });
    }
    if (extra) items.push(extra);

    if (items.length > 0) {
      return (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
          {renderPriceGridTable('', items, variant, undefined, undefined, subRate)}
          {imgRefStr && <div style={{ fontSize: 11, color: c.text3, marginTop: 2 }}>{imgRefStr}</div>}
        </div>
      );
    }

    const baseRate = isRequests ? billing.fixed_rate : isDuration ? billing.duration_rate : null;
    const free = baseRate != null && baseRate !== '' && Number(baseRate) === 0;
    return (
      <div style={{ display: 'flex', alignItems: 'baseline', gap: 6 }}>
        <span style={{ fontSize: 16, fontWeight: 600 }}>{tp(free ? 'free' : 'unconfigured')}</span>
      </div>
    );
  };

  const renderUniversalPriceDetails = (variant: any) => {
    if (variant.billing_invalid) return renderBillingInvalid();
    const node = renderUniversalPriceDetailsInner(variant);
    const effectiveDiscount = getEffectiveMarketplaceDiscount(variant);
    const hasDiscount = showDiscount && effectiveDiscount !== null;
    const billing = variant.billing;
    const ext = safeParseJson(billing?.extended_config);
    const showScheduleCard = ext?.enable_time_multipliers === true && Array.isArray(ext.time_multipliers) && ext.time_multipliers.length > 0;
    const allUpstreamChannels = uniqueSubchannelsByRate(
      (Array.isArray(variant.ha_subchannels) ? variant.ha_subchannels : []).filter((sub: any) => sub.is_ha || Number(sub.rate) !== 1)
    );
    const isOneRate = (rate: any) => Math.abs((Number(rate) || 1) - 1) < 1e-6;
    const hasDefaultHa = Boolean(
      variant.has_ha && (
        allUpstreamChannels.length === 0 ||
        allUpstreamChannels.some((sub: any) => sub.is_ha && isOneRate(sub.rate))
      )
    );
    const upstreamChannels = allUpstreamChannels.filter((sub: any) => !isOneRate(sub.rate));

    const showDefaultPricingHeader = hasDefaultHa || upstreamChannels.length > 0;
    const showUpstreamChannels = upstreamChannels.length > 0;

    const discountBadgeNode = hasDiscount ? (
      <span className={effectiveDiscount < 1 ? 'mp-deal' : 'mp-rate-label'}>
        {formatMarketplaceDiscountBadgeText(effectiveDiscount)}
      </span>
    ) : null;

    return (
      <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
        {(showDefaultPricingHeader || hasDiscount) && (
          <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', marginBottom: 2 }}>
            {showDefaultPricingHeader && <span className="mp-rate-label">{tp('default_pricing', 'Default pricing')}</span>}
            {hasDefaultHa && (
              <Tooltip title={tp('high_availability', '高可用')}>
                <span className="mp-rate-label">HA</span>
              </Tooltip>
            )}
            {discountBadgeNode}
          </div>
        )}
        {node}
        {showScheduleCard && <BillingSchedule ext={ext} />}
        {showUpstreamChannels && (
          <div style={{
            marginTop: showScheduleCard ? 8 : 10,
            display: 'flex',
            flexDirection: 'column'
          }}>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
              {upstreamChannels.map((sub: any, idx: number) => {
                const subRate = Number(sub.rate) || 1;
                return (
                  <div key={idx} style={{ 
                    fontSize: 13, 
                    display: 'flex', 
                    flexDirection: 'column',
                    gap: 4,
                    paddingBottom: idx === upstreamChannels.length - 1 ? 0 : 8,
                    paddingTop: idx === 0 ? 0 : 8,
                    borderBottom: idx === upstreamChannels.length - 1 ? 'none' : `1px dashed ${c.cardBorder}`
                  }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                      <Tooltip title={tp('high_availability', '高可用')}>
                        <span className="mp-rate-label">HA</span>
                      </Tooltip>
                      <span className="mp-rate-label">{formatRate(subRate)}x</span>
                    </div>
                    <div style={{ background: 'var(--ui-hover)', padding: '6px 10px', borderRadius: 6 }}>
                      {renderUniversalPriceDetailsInner(variant, subRate)}
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        )}
      </div>
    );
  };

  const announcementContent = (
    <div style={{ width: 'min(360px, calc(100vw - 52px))', display: 'flex', flexDirection: 'column' }}>
      <div style={{
        display: 'flex', alignItems: 'center', justifyContent: 'space-between',
        padding: '16px 20px', borderBottom: `1px solid ${c.cardBorder}`
      }}>
        <span style={{ color: c.text1, fontSize: 16, fontWeight: 500 }}>{_t('header.notifications', '通知')}</span>
      </div>

      <div style={{
        maxHeight: 'min(480px, 62svh)', overflowY: 'auto', padding: announcements.length > 0 ? '16px' : '60px 20px',
        display: 'flex', flexDirection: 'column',
      }}>
        {announcements.length > 0 ? (
          <List
            itemLayout="vertical"
            dataSource={announcements}
            split={false}
            renderItem={(item) => (
              <div
                key={item.id}
                style={{
                  background: 'var(--ui-canvas)',
                  border: `1px solid ${c.cardBorder}`,
                  borderRadius: 12,
                  padding: '16px',
                  marginBottom: 12,
                }}
              >
                <div style={{ display: 'flex', flexDirection: 'column', gap: 8, marginBottom: 12 }}>
                  <div style={{ display: 'flex', alignItems: 'flex-start', gap: 10 }}>
                    {item.is_pinned === 1 && (
                      <div style={{
                        background: c.activeBg,
                        color: c.link,
                        border: `1px solid ${c.activeBorder}`,
                        fontSize: 12,
                        padding: '2px 6px', borderRadius: 4, marginTop: 2, whiteSpace: 'nowrap',
                        flexShrink: 0
                      }}>
                        {_t('common.pinned', '置顶')}
                      </div>
                    )}
                    <div style={{ color: c.text1, fontSize: 15, fontWeight: 500, lineHeight: 1.5 }}>
                      {getAnnouncementLabel(item.title)}
                    </div>
                  </div>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, color: c.text3, fontSize: 12 }}>
                    <ScheduleOutlined />
                    {formatApiDateTime(getAnnouncementDisplayTime(item), 'YYYY-MM-DD HH:mm')}
                  </div>
                </div>

                <div
                  className="quill-content"
                  dangerouslySetInnerHTML={{ __html: getAnnouncementLabel(item.content) }}
                  style={{
                    color: c.text2, fontSize: 13, lineHeight: 1.6,
                    background: 'transparent', padding: '0', overflowWrap: 'break-word', wordBreak: 'break-all'
                  }}
                />
              </div>
            )}
          />
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', textAlign: 'center' }}>
            <BellOutlined style={{ fontSize: 32, color: c.text3, marginBottom: 18 }} />
            <div style={{ color: c.text1, fontSize: 15, fontWeight: 500, marginBottom: 8 }}>{_t('header.no_notifications', '你的通知将出现在这里')}</div>
            <div style={{ color: c.text3, fontSize: 13, lineHeight: 1.6, maxWidth: 260 }}>
              {_t('header.no_notifications_desc', '平台重要公告及更新内容将在这里展示，即可第一时间收到通知。')}
            </div>
          </div>
        )}
      </div>
    </div>
  );

  const showModelsSkeleton = loading && groupedModels.length === 0 && !forbidden;

  const renderModel = (model: MarketplaceModel, index: number, list = false, directory = false) => {
    const billing = model.billing_invalid ? null : model.billing;
    const modelTitle = model.original_id || model.name || model.model_id;
    const description = localizedModelDescription(model);
    const route = marketplaceVariants(model)[0];
    const copyId = route.model_id;
    const expanded = list && expandedPrice === copyId;
    const discount = billing ? getEffectiveMarketplaceDiscount(route) : null;
    const billingLabel = billing?.billing_type === 'requests' ? tp('billing_requests')
      : billing?.billing_type === 'duration' ? (
        ['video_seconds_io', 'video_seconds_ref', 'kling4_video'].includes(billing?.billing_rule || '')
          ? tp('billing_duration_io', '按输入/输出时长')
          : tp('billing_duration')
      )
        : getBillingLabel(billing, tp);
    const icon = lobeIconSrc(route.logo || model.logo, route.provider_logo, modelBrand(route));
    const type = displayClassName(model.type_name, model.type_name_en, model.type_name);
    const provider = displayClassName(model.provider_name, model.provider_name_en, model.provider_name);
    const priceFlags = (
      <>
        {showDiscount && discount !== null && (
          <span className={discount < 1 ? 'mp-deal' : 'mp-rate-label'}>{formatMarketplaceDiscountBadgeText(discount)}</span>
        )}
        {isNewModel(model) && <span className="mp-deal">{tp('new_badge')}</span>}
        {isModelUnavailable(model) && <span className="mp-offline">{tp('unavailable')}</span>}
      </>
    );

    return (
      <article
        key={copyId || model.id || model.mid}
        className="mp-card"
        style={directory ? undefined : { animationDelay: index < 9 ? `${index * 18}ms` : '0ms' }}
      >
        <div className="mp-identity">
          <div className="mp-card-logo">
            <MarketplaceIcon src={icon} size={30} />
          </div>
          <div className="mp-model-name">
            <h3>
              <button type="button" id={'mp-route-' + copyId}
                onClick={() => setSelectedModel(model, selectedModel ? 'pricing' : undefined)} title={modelTitle}>
                <span>{!directory && !phone && provider && <small>{provider} / </small>}{modelTitle}</span>
              </button>
            </h3>
            <div className="mp-model-id">
              {(model.variant_count || 0) > 1 ? (
                <span>{tp('model_id_count', { count: model.variant_count })}</span>
              ) : (
                <>
                  <code title={copyId}>{copyId}</code>
                  {copyId && <CopyModelIdButton modelId={copyId} />}
                </>
              )}
            </div>
          </div>
        </div>
        {!directory && description && <p className="mp-card-intro" title={description}>{description}</p>}
        {(!phone || !list) && (
          <div className="mp-model-meta">
            <span className="mp-type-title">
              {type && getTypeIcon(model.type_name)}
              {[type, billingLabel].filter(Boolean).join(' · ')}
            </span>
            {billing && renderScheduleBadge(route)}
            {list && model.created_at && <span>{tp('updated_at')} {formatApiDateTime(model.created_at, 'YYYY-MM-DD')}</span>}
            {!directory && <ModelFormats {...modelModalities(route)} />}
          </div>
        )}
        <div className="mp-card-pricing">
          {renderCardPrice(route, !list) || '—'}
          <div className="mp-price-flags">{priceFlags}</div>
        </div>
        {list && (
          <div className="mp-row-actions">
            <button type="button" id={'mp-open-api-' + copyId} aria-label={tp('model_api') + ' · ' + copyId}
              onClick={() => setSelectedModel(route, 'api')}>API</button>
            <button type="button" aria-expanded={expanded} title={tp('price_details_col')}
              aria-label={tp('price_details_col') + ' · ' + copyId}
              onClick={() => setExpandedPrice(expanded ? null : copyId)}><ChevronDown size={16} /></button>
          </div>
        )}
        {expanded && (
          <div className="mp-expanded">
            <div>
              <strong>{tp('price_details_col')}</strong>
              {description && <p>{description}</p>}
            </div>
            <div>{renderUniversalPriceDetails(route)}</div>
          </div>
        )}
      </article>
    );
  };

  const renderSections = () => {
    const list = viewMode === 'list';
    return sections.map(({ brand, type, total, categories, groups }) => {
      const label = brand || type!;
      const name = displayClassName(label.name, label.name_en, tp(brand ? 'unknown_provider' : 'other_category'));
      return (
        <section className="mp-section" key={(brand ? 'brand-' : 'category-') + (label.id ?? label.name)}>
          <div className="mp-section-head">
            {brand
              ? brand.logo
                ? <MarketplaceIcon src={lobeIconSrc(brand.logo, null, brand.name_en || name)} size={18} />
                : <Store size={18} aria-hidden />
              : getTypeIcon(label.name)}
            <h2>{name}</h2>
            <small>{total} {tp('kinds')}</small>
            {brand && brand.id != null && categories.length > 1 && (
              <div className="mp-section-types">
                {categories.map(({ type, total }) => {
                  if (type.id == null) return null;
                  const text = displayClassName(type.name, type.name_en, type.name) + ' (' + total + ')';
                  return (
                    <button type="button" key={type.id} title={text} aria-label={name + ' · ' + text}
                      onClick={() => patchMarketplaceParams({ tab: 'models', type: type.id, provider: brand.id, closeModel: true })}>
                      {getTypeIcon(type.name)}
                    </button>
                  );
                })}
              </div>
            )}
          </div>
          {groups.map(group => (
            <div className="mp-subsection" key={group.type?.id ?? group.type?.name ?? 'all'}>
              {group.type && (
                <div className="mp-subsection-head">
                  {getTypeIcon(group.type.name)}
                  <h3>{displayClassName(group.type.name, group.type.name_en)}</h3>
                  <small>{group.total} {tp('kinds')}</small>
                </div>
              )}
              <div className={list ? 'mp-list' : 'mp-grid'}>
                {group.items.map((item, index) => renderModel(item, index, list, true))}
              </div>
            </div>
          ))}
        </section>
      );
    });
  };

  const selectedProviderItem = providers.find(p => String(p.id) === String(selectedProvider));
  const selectedTypeItem = types.find(t => String(t.id) === String(selectedType));
  const filterLabel = _t('assets.filter');
  const formatOptions = (
    <>
      {(['input', 'output'] as const).map(side => {
        const available = counts[side].filter(item => item.total || item.format === selection[side]);
        if (!available.length) return null;
        return (
          <section key={side}>
            <div className="mp-category-title">
              <h2>{tp(side === 'input' ? 'input_formats' : 'output_formats')}</h2>
              {selection[side] && <button type="button" aria-label={tp('clear_option')}
                onClick={() => patchMarketplaceParams({ [side]: null })}><X size={15} /></button>}
            </div>
            {available.map(({ format, total }) => (
              <button type="button" key={format} aria-pressed={format === selection[side]}
                onClick={() => patchMarketplaceParams({ [side]: selection[side] === format ? null : format })}>
                <FormatIcon format={format} /><span>{tp('format_' + format)}</span><small>{total}</small>
              </button>
            ))}
          </section>
        );
      })}
    </>
  );

  const filters = (
    <div className="mp-filters">
      <section>
        <button type="button" aria-pressed={selectedType === null} onClick={handleNavAllModels}>
          <Boxes size={17} /><span>{tp('all_models')}</span><small>{counts.all}</small>
        </button>
        {types.map(type => (
          <button type="button" key={type.id} aria-pressed={type === selectedTypeItem} onClick={() => handleNavType(type)}>
            {getTypeIcon(type.name)}
            <span>{displayClassName(type.name, type.name_en, type.name)}</span>
            <small>{counts.types[type.id] || 0}</small>
          </button>
        ))}
      </section>
    </div>
  );

  const providerOptions = (
    <>
      {compact && <button type="button" aria-pressed={selectedProvider === null}
        onClick={() => patchMarketplaceParams({ provider: null })}>{_t('common.all')}</button>}
      {providers.filter(provider => !compact || counts.providers[provider.id] || provider === selectedProviderItem).map(provider => (
        <button
          type="button"
          key={provider.id}
          aria-pressed={provider === selectedProviderItem}
          onClick={() => handleProviderToggle(provider.id)}
        >
          <MarketplaceIcon src={lobeIconSrc(provider.logo, null, provider.name_en || provider.name)} size={17} />
          {displayClassName(provider.name, provider.name_en, provider.name)}
          <small>{counts.providers[provider.id] || 0}</small>
        </button>
      ))}
    </>
  );

  const offers = (counts.special > 0 || discountFilter) && (
    <button type="button" className="mp-tool mp-offer" aria-pressed={!!discountFilter}
      onClick={() => patchMarketplaceParams({ discount: discountFilter ? null : 'special' })}>
      {!compact && <Tags size={14} />}{tp('special_discount')} <small>{counts.special}</small>
    </button>
  );

  const sortOptions = [
    { key: 'popular', label: tp('sort_popular') },
    { key: 'newest', label: tp('sort_newest') },
    { key: 'name', label: tp('sort_name_az') },
  ];
  const selectedCurrency = auxiliaryCurrencies.find(currency => currency.code === selectedCurrencyCode);
  const currencyLabel = selectedCurrency
    ? `${selectedCurrency.code} (${selectedCurrency.symbol})`
    : `${tp('default_currency')} (${currencySymbol})`;

  const settingsLabel = auxiliaryCurrencies.length > 0
    ? [tp('discount_display'), tp('switch_currency')].join(' · ')
    : tp('discount_display');

  const notices = (
    <Popover
      content={announcementContent}
      trigger="click"
      placement="bottomRight"
      open={announcementsDrawerVisible}
      onOpenChange={setAnnouncementsDrawerVisible}
    >
      <button
        type="button"
        className="mp-notices"
        aria-label={_t('header.notifications')}
        title={_t('header.notifications')}
      >
        <Badge dot={compact && unreadCount > 0} count={unreadCount} overflowCount={99}><Bell size={18} /></Badge>
      </button>
    </Popover>
  );

  const search = (
    <Input
      className="mp-search"
      aria-label={tp('search_placeholder')}
      placeholder={tp(compact ? 'quick_search' : 'search_placeholder')}
      prefix={<Search size={17} />}
      value={searchKeyword}
      onChange={event => patchMarketplaceParams({ tab: 'models', q: event.target.value || null })}
      allowClear
    />
  );

  const settingsContent = (
    <div className="mp-settings">
      <label className="mp-switch">
        {tp('discount_display')}
        <Switch aria-label={tp('discount_display')} checked={showDiscount} onChange={setDiscountDisplay} />
      </label>
      {!compact && <div className="mp-filters">{formatOptions}</div>}
      {auxiliaryCurrencies.length > 0 && (
        <Dropdown
          menu={{
            items: [
              { key: '', label: `${tp('default_currency')} (${currencySymbol})` },
              ...auxiliaryCurrencies.map(curr => ({ key: curr.code, label: `${curr.code} (${curr.symbol})` })),
            ],
            style: { maxHeight: 230, overflowY: 'auto' },
            selectable: true,
            selectedKeys: [selectedCurrencyCode],
            onClick: ({ key }) => setSelectedCurrencyCode(key),
          }}
          placement="bottomRight"
          trigger={['click']}
        >
          <button type="button" className="mp-currency" title={tp('switch_currency')}>{currencyLabel}<ChevronDown size={14} /></button>
        </Dropdown>
      )}
    </div>
  );

  const viewTitle = (mode: 'grid' | 'list') => compact
    ? tp(mode === 'grid' ? 'view_detailed' : 'view_compact')
    : tp(mode === 'grid' ? 'grid_layout' : 'list_layout');

  const views = (
    <div className="mp-views">
      {(compact ? ['grid', 'list'] as const : ['list', 'grid'] as const).map(mode => (
        <button
          key={mode}
          type="button"
          className="mp-tool"
          title={viewTitle(mode)}
          aria-label={viewTitle(mode)}
          aria-pressed={viewMode === mode}
          onClick={() => setViewMode(mode)}
        >
          {mode === 'grid' ? <LayoutGrid size={16} /> : <ListIcon size={17} />}
          {compact && viewTitle(mode)}
        </button>
      ))}
    </div>
  );

  const sidebarToggle = !compact && (
    <button type="button" className="mp-tool mp-filter-toggle" title={filterLabel} aria-label={filterLabel}
      aria-expanded={!collapsed} onClick={toggleFilters}>
      <PanelLeft size={17} />
    </button>
  );
  const toolbar = (
    <>
      <div className="mp-toolbar">
        {sidebarToggle}
        {search}
        {offers}
        <div className="mp-tools">
          {views}
          <Dropdown
            menu={{
              items: sortOptions, selectable: true, selectedKeys: [sortBy],
              onClick: ({ key }) => setSortBy(key as typeof sortBy),
            }}
            trigger={['click']}
            placement="bottomRight"
          >
            <button type="button" className="mp-tool mp-sort" aria-label={sortOptions.find(item => item.key === sortBy)?.label}>
              <ArrowDownAZ size={16} /><span>{sortOptions.find(item => item.key === sortBy)?.label}</span><ChevronDown size={14} />
            </button>
          </Dropdown>
          <Popover
            trigger="click"
            placement="bottomRight"
            content={settingsContent}
          >
            <button type="button" className="mp-tool" aria-label={settingsLabel} title={settingsLabel}>
              <Settings2 size={17} />
            </button>
          </Popover>
          {notices}
        </div>
      </div>
      <div className="mp-facets">
        {groups.length > 0 && (
          <MarketplaceFacet label={tp('group')} selected={selectedGroup}>
            <button type="button" aria-pressed={selectedGroup === 'all'}
              onClick={() => patchMarketplaceParams({ group: null })}>
              {tp('all_groups')} <small>{counts.anyGroup}</small>
            </button>
            {groups.map(group => (
              <button type="button" key={group.name} aria-pressed={activeGroupObj === group}
                onClick={() => patchMarketplaceParams({ group: activeGroupObj === group ? null : group.name })}>
                {localizedGroupName(group)}
                <span>{group.ratio_num}×</span>
                <small>{counts.groups[group.name]}</small>
              </button>
            ))}
          </MarketplaceFacet>
        )}
        {providers.length > 0 && (
          <MarketplaceFacet label={tp('provider')} selected={selectedProvider}>
            {providerOptions}
          </MarketplaceFacet>
        )}
      </div>
    </>
  );

  // The search field and category stay visible. Only count filters inside the sheet.
  const hiddenFilters = [selectedProvider !== null, selectedGroup !== 'all', discountFilter, input, output].filter(Boolean).length;
  const compactToolbar = (
    <>
      <div className="mp-compact-tools">
        <div className="mp-find">
          {search}
          <button className="mp-sheet-trigger" type="button" aria-expanded={mobileFilters} aria-haspopup="dialog"
            onClick={toggleFilters}>
            <SlidersHorizontal size={16} />{filterLabel}
            {hiddenFilters > 0 && <b>{hiddenFilters}</b>}
          </button>
        </div>
        {types.length > 0 && (
          <CategoryStrip className="mp-category-strip" label={tp('category')} selected={selectedType}>
            <button type="button" aria-pressed={selectedType === null} onClick={handleNavAllModels}>
              {tp('filter_all')}
            </button>
            {types.map(type => (
              <button key={type.id} type="button" aria-pressed={type === selectedTypeItem} onClick={() => handleNavType(type)}>
                {displayClassName(type.name, type.name_en, type.name)}
              </button>
            ))}
          </CategoryStrip>
        )}
      </div>
      <Drawer
        rootClassName="mp-filter-sheet"
        title={filterLabel}
        open={mobileFilters}
        placement="bottom"
        onClose={() => setMobileFilters(false)}
        closeIcon={<X size={19} />}
        destroyOnHidden
        size="min(86dvh, 760px)"
        footer={
          <div className="mp-drawer-actions">
            <button type="button" onClick={clearFilters} disabled={!hasActiveFilters}>{tp('clear')}</button>
            <button type="button" onClick={() => setMobileFilters(false)}>
              {tp('show_results')} · {filteredModels.length}
            </button>
          </div>
        }
      >
        <div className="mp-filters">
          <label className="mp-sort-field">
            {tp('sort_by')}
            <select value={sortBy} onChange={event => setSortBy(event.target.value as typeof sortBy)}>
              {sortOptions.map(({ key, label }) => <option key={key} value={key}>{label}</option>)}
            </select>
          </label>
          {providers.length > 0 && (
            <section>
              <h2>{tp('provider')}</h2>
              {providerOptions}
            </section>
          )}
          {offers && (
            <section>
              <h2>{tp('offers')}</h2>
              {offers}
            </section>
          )}
          {groups.length > 0 && (
            <section>
              <h2>{tp('group')}</h2>
              <button type="button" aria-pressed={selectedGroup === 'all'} onClick={() => patchMarketplaceParams({ group: null })}>
                {tp('filter_all')}
              </button>
              {groups.filter(group => counts.groups[group.name] || activeGroupObj === group).map(group => (
                <button type="button" key={group.name} aria-pressed={activeGroupObj === group}
                  onClick={() => patchMarketplaceParams({ group: activeGroupObj === group ? null : group.name })}>
                  {localizedGroupName(group)} {group.ratio_num}× <small>{counts.groups[group.name]}</small>
                </button>
              ))}
            </section>
          )}
          {formatOptions}
          <section>
            <h2>{tp('display_options')}</h2>
            {views}
            {settingsContent}
          </section>
        </div>
      </Drawer>
    </>
  );

  const resultCount = tp('pagination_total', { count: filteredModels.length });
  const activeOptions = (compact ? hiddenFilters > 0 : hasActiveFilters) && (
    <div className="mp-selection">
      {!compact && <span role="status">{resultCount}</span>}
      {compact && selectedProviderItem && (
        <button type="button" onClick={() => patchMarketplaceParams({ provider: null })}>
          {displayClassName(selectedProviderItem.name, selectedProviderItem.name_en)}<X size={13} />
        </button>
      )}
      {compact && discountFilter && (
        <button type="button" onClick={() => patchMarketplaceParams({ discount: null })}>
          {tp('special_discount')}<X size={13} />
        </button>
      )}
      {activeGroupObj && compact && (
        <button type="button" aria-pressed="true" onClick={() => patchMarketplaceParams({ group: null })}>
          {localizedGroupName(activeGroupObj)} {activeGroupRatio}×<X size={13} />
        </button>
      )}
      {!compact && selectedTypeItem && collapsed && (
        <button type="button" aria-pressed="true" onClick={handleNavAllModels}>
          {displayClassName(selectedTypeItem.name, selectedTypeItem.name_en, selectedTypeItem.name)}<X size={13} />
        </button>
      )}
      {(['input', 'output'] as const).map(key => selection[key] && (
        <button key={key} type="button" aria-pressed="true" onClick={() => patchMarketplaceParams({ [key]: null })}>
          {tp(key)} · {tp('format_' + selection[key])}<X size={13} />
        </button>
      ))}
      {(!compact || hiddenFilters > 1) && <button className="mp-reset" type="button" onClick={clearFilters}>{tp('clear_all_filters')}</button>}
    </div>
  );
  const directoryLayout = (content: React.ReactNode) => (
    <div className={!compact && !collapsed ? 'mp-layout has-filters' : 'mp-layout'}>
      {!compact && !collapsed && <aside className="mp-sidebar" aria-label={filterLabel}>{filters}</aside>}
      <div className="mp-results">{content}</div>
    </div>
  );
  const browsing = activeView === 'models' && !selectedModel && !loadError && !forbidden;

  return (
    <PortalLayout activeKey="models" hasInlineSearch={browsing}>
      <div className="mp-catalog">
        <div className="mp-wrap">
          {!selectedModel && (
            <div className="mp-heading">
              <h1>
                {tp('page_title')}{' '}
                {compact && browsing && !loading && (
                  <sup role="status" aria-label={resultCount}>
                    {filteredModels.length}
                  </sup>
                )}
              </h1>
              {trendingConfig?.enabled === true && (
                <nav className="mp-tabs" aria-label={tp('browse')}>
                  <button type="button" aria-pressed={activeView === 'trending'} onClick={handleNavTrending}>
                    {tp('trending_recommendations')}
                  </button>
                  <button type="button" aria-pressed={activeView === 'models'} onClick={handleNavAllModels}>
                    {tp('all_models')}
                  </button>
                </nav>
              )}
              {(compact || !browsing) && notices}
            </div>
          )}
          {showModelsSkeleton ? (
            <MarketplaceModelsSkeleton isGrid={viewMode === 'grid'} isXs={!!screens.xs} />
          ) : loadError ? (
            <div className="mp-empty">
              <h2>{_t('common.fetch_failed')}</h2>
              <Button onClick={fetchData}>{_t('common.refresh')}</Button>
            </div>
          ) : forbidden ? (
              <div style={{ display: 'flex', justifyContent: 'center', alignItems: 'center', height: '100%', minHeight: 400 }}>
                <Result
                  icon={<LockOutlined style={{ color: c.text3 }} />}
                  title={<span style={{ color: c.text1 }}>{tp('no_access')}</span>}
                  subTitle={<span style={{ color: c.text3 }}>{tp('no_access_desc')}</span>}
                  extra={
                    <Button type="primary" onClick={() => navigate('/dashboard')}>{tp('back_dashboard')}</Button>
                  }
                />
              </div>
            ) : modelParam && !selectedModel ? (
              <div className="mp-empty">
                <h2>{tp('unavailable')}</h2>
                <code>{modelParam}</code>
                <Button onClick={() => setSelectedModel(null)}>{tp('back_list')}</Button>
              </div>
            ) : selectedModel && selectedRoute ? directoryLayout(
              <div className="mp-detail">
                <nav className="mp-breadcrumb" aria-label={tp('model_details')}>
                  {sidebarToggle}
                  <button type="button" className="mp-back" onClick={() => setSelectedModel(null)}>
                    <ArrowLeftOutlined />{tp('back_list')}
                  </button>
                  <button type="button" className="mp-crumb" onClick={() => setSelectedModel(null)}>{tp('page_title')}</button>
                  <span aria-hidden="true">/</span>
                  <span aria-current="page">{selectedModel.original_id || selectedRoute.name || selectedRoute.model_id}</span>
                  {notices}
                </nav>
                <ModelSummary
                  model={selectedModel}
                  groups={groups.filter(g => selectedRoute.groups?.includes(g.name))
                    .map(g => localizedGroupName(g) + (groupApplies && g.name === selectedGroup ? ' · ' + modelGroupRatio(selectedRoute, g) + '×' : ''))}
                  displayName={displayClassName}
                  description={localizedModelDescription(selectedRoute) || localizedModelDescription(selectedModel)}
                  switcher={choices.length > 1 && (
                    <button type="button" className="mp-change" aria-haspopup="dialog" onClick={() => setSwitching(true)}>
                      {tp('change_model')}<ChevronDown size={14} />
                    </button>
                  )}
                />
                {switching && (
                  <ModelPicker models={choices} types={types} selected={selectedRoute.model_id}
                    price={route => renderCardPrice(route, true)} onClose={() => setSwitching(false)}
                    onPick={route => {
                      setSwitching(false);
                      if (route.model_id === selectedRoute.model_id) return;
                      const next = modelLinkParams(searchParams, route);
                      next.set('panel', showApi ? 'api' : 'pricing');
                      setSearchParams(next);
                    }}/>
                )}
                <section>
                  <div className="mp-price-heading">
                    <nav className="mp-tabs" aria-label={tp('model_details')}>
                      {(['pricing', 'api'] as const).map(panel => (
                        <button key={panel} type="button" aria-pressed={showApi === (panel === 'api')}
                          onClick={() => {
                            const next = new URLSearchParams(searchParams);
                            next.set('panel', panel);
                            setSearchParams(next, { replace: true });
                          }}>
                          {tp(panel === 'api' ? 'model_api' : 'pricing')}
                        </button>
                      ))}
                      <Link className="mp-log-link" to={modelLogsHref(selectedRoute.model_id)}>
                        {_t('menu.logs')}
                      </Link>
                    </nav>
                    {auxiliaryCurrencies.length > 0 && (
                      <Dropdown trigger={['click']} menu={{
                        items: [
                          { key: '', label: `${tp('default_currency', '默认货币')} (${currencySymbol})` },
                          ...auxiliaryCurrencies.map(curr => ({ key: curr.code, label: `${curr.code} (${curr.symbol})` }))
                        ],
                        style: { maxHeight: 176, overflowY: 'auto' },
                        onClick: ({ key }) => setSelectedCurrencyCode(key)
                      }}>
                        <Button size="small">{currencyLabel}<ChevronDown size={14} /></Button>
                      </Dropdown>
                    )}
                  </div>
                  {/* Keep a local draft while checking prices, but never carry it to another model. */}
                  <React.Activity mode={showApi ? 'visible' : 'hidden'}>
                    <ModelApi key={selectedRoute.model_id} model={selectedRoute} />
                  </React.Activity>
                  {!showApi && (
                  <div className="responsive-table-wrapper">
                    <div style={{ overflowX: 'auto' }}>
                      <table className="responsive-table">
                        <thead>
                          <tr>
                            <th scope="col">{tp('provider_col')}</th>
                            <th scope="col">{tp('billing_type_col', 'Billing Type')}</th>
                            <th scope="col">{tp('price_details_col', '价格明细')}</th>
                          </tr>
                        </thead>
                        <tbody>
                          {marketplaceVariants(selectedModel).map((variant, vIdx) => {
                            const selected = !!selectedVariantId && variant.model_id === selectedVariantId;
                            const billing = variant.billing_invalid ? null : variant.billing;
                            return (
                              <tr
                                key={variant.model_id || variant.id || vIdx}
                                id={selected ? 'mp-selected-variant' : undefined}
                                className={selected ? 'mp-selected-variant' : undefined}
                                aria-current={selected || undefined}
                              >
                                <td data-label={tp('provider_col')}>
                                  <div>
                                    <div className="mp-model-id">
                                      <span>{tp('model_id')}:</span>
                                      <code>{variant.model_id}</code>
                                      {variant.model_id && <CopyModelIdButton modelId={variant.model_id} />}
                                    </div>
                                    {(() => {
                                      const desc = localizedModelDescription(variant);
                                      if (!desc) return null;
                                      return (
                                        <div style={{ fontSize: 13, color: c.text2, lineHeight: 1.5, whiteSpace: 'pre-wrap' }}>
                                          {desc}
                                        </div>
                                      );
                                    })()}
                                  </div>
                                </td>
                                <td data-label={tp('billing_type_col', 'Billing Type')}>
                                  {billing ? <span className="mp-rate-label">{getBillingLabel(billing, tp)}</span> : tp('unconfigured', 'Unconfigured')}
                                </td>
                                <td data-label={tp('price_details_col', '价格明细')}>
                                  {renderUniversalPriceDetails(variant)}
                                </td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>
                  </div>
                  )}
                </section>
                {related.length > 0 && (
                  <details className="mp-topic mp-related">
                    <summary>{tp('related_models')}</summary>
                    <div className="mp-grid">
                      {related.map((item, index) => renderModel(item, index))}
                    </div>
                  </details>
                )}
              </div>
            ) : activeView === 'trending' ? (
              <div style={{ flex: 1, minWidth: 0, height: '100%' }}>
                <TrendingPage
                  config={trendingConfig}
                  searchQuery={trendingQuery}
                  setSearchQuery={setTrendingQuery}
                  models={groupedModels.length > 0 ? groupedModels : models}
                  providers={providers}
                  onSelectModel={setSelectedModel}
                  renderModel={renderModel}
                  onSelectProvider={(lab) => {
                    const labId = lab.id;
                    const matched = providers.find(p =>
                      (labId !== undefined && String(p.id) === String(labId)) ||
                      p.name?.toLowerCase() === (lab.name || lab.key || '').toLowerCase() ||
                      p.provider_type?.toLowerCase() === (lab.key || lab.name || '').toLowerCase()
                    );
                    const q = lab.name || lab.key || '';
                    patchMarketplaceParams({
                      tab: 'models',
                      type: null,
                      provider: matched ? matched.id : null,
                      q: matched ? null : (q || null),
                      closeModel: true,
                    });
                  }}
                  lobeIconSrc={lobeIconSrc}
                  handleLobeIconError={handleLobeIconError}
                  displayClassName={displayClassName}
                  onViewAllModels={(query) => {
                    const matched = query && providers.find(p => matchesProviderQuery(p, query));
                    patchMarketplaceParams({
                      tab: 'models',
                      type: null,
                      provider: matched ? matched.id : null,
                      q: matched ? null : (query || null),
                      closeModel: true,
                    });
                  }}
                />
              </div>
            ) : directoryLayout(
              <>
                {compact ? compactToolbar : toolbar}
                {activeOptions}
                {filteredModels.length > 0 ? (
                  <>
                    {renderSections()}
                    {visibleCount < filteredModels.length && <div ref={loadMoreRef} style={{ height: 48 }} />}
                  </>
                ) : (
                  <div className="mp-empty">
                    <Search size={30} strokeWidth={1.45} />
                    <h2>{hasActiveFilters ? tp('no_matching_models') : tp('no_models')}</h2>
                    <p>{hasActiveFilters ? tp('adjust_filters_hint') : tp('no_models_hint')}</p>
                    {hasActiveFilters && <Button onClick={clearFilters}>{tp('clear_all_filters')}</Button>}
                  </div>
                )}
              </>
            )}
        </div>
      </div>
    </PortalLayout>
  );
};

const translateBillingKey = (key: string, tp: any, nonChinese = false): string => {
  const translationKeys: Record<string, string> = {
    std: 'billing_key_std',
    pro: 'billing_key_pro',
    fast: 'billing_key_fast',
    standard: 'billing_key_standard',
    ai: 'billing_key_ai',
    text: 'billing_key_text',
    image: 'billing_key_image',
    ref: 'billing_key_ref',
    on: 'billing_key_on',
    off: 'billing_key_off',
    yes: 'billing_key_yes',
    no: 'billing_key_no',
    img2img: 'billing_key_img2img',
    ref_1_3: 'billing_key_ref_1_3',
    ref_4_7: 'billing_key_ref_4_7',
    ref_no_video: 'billing_key_ref_no_video',
    ref_video: 'billing_key_ref_video',
    dubbing: 'billing_key_dubbing',
    separate: 'billing_key_separate',
  };
  const delimiter = key.includes(' | ') ? ' | ' : '|';
  return key.split(delimiter)
    .map(part => {
      const rawPart = part.trim();
      const trimmed = rawPart.toLowerCase();
      if (translationKeys[trimmed]) return tp(translationKeys[trimmed]);
      if (nonChinese && CJK_PATTERN.test(rawPart)) return tp('specification', 'Specification');
      return rawPart;
    })
    .join(delimiter);
};

const safeParseJson = (str: any, fb: any = {}): any => {
  if (!str) return fb;
  try {
    const r = typeof str === 'string' ? JSON.parse(str) : str;
    return Array.isArray(fb) && !Array.isArray(r) ? fb : (r || fb);
  } catch {
    return fb;
  }
};

export default ModelMarketplace;
