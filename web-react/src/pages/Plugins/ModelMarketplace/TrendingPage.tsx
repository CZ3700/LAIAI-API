import React, { useEffect, useRef, useState } from 'react';
import { Button, Input, Select } from 'antd';
import { useTranslation } from 'react-i18next';
import { ChevronLeft, ChevronRight, Pause, Play, Search } from 'lucide-react';
import { isAlibaba, providerTerms } from '../../Portal/providerBrand';
import { usePortalCraftCopy } from '../../Portal/portalCraftCopy';
import { descriptionFor } from './modelDescriptions';

interface TrendingPageProps {
  config: any;
  searchQuery: string;
  setSearchQuery: (query: string) => void;
  models: any[];
  providers: any[];
  onSelectModel: (model: any) => void;
  renderModel: (model: any, index: number) => React.ReactNode;
  lobeIconSrc: (logo?: string | null, providerLogo?: string | null, fallbackName?: string | null) => string;
  handleLobeIconError: (e: React.SyntheticEvent<HTMLImageElement>) => void;
  onViewAllModels?: (searchQuery?: string) => void;
  onSelectProvider?: (provider: any) => void;
  displayClassName?: (name?: string, nameEn?: string, fallback?: string) => string;
}

const isVideoUrl = (url?: string): boolean => {
  if (!url) return false;
  const cleanUrl = url.split('?')[0].split('#')[0].toLowerCase();
  if (/\.(mp4|webm|ogg|mov|m3u8|m4v|flv)$/i.test(cleanUrl)) return true;
  if (url.startsWith('data:video/')) return true;
  if (url.includes('video/mp4') || url.includes('video/webm')) return true;
  return false;
};

function TopicRail({ children, brands = false }: { children: React.ReactNode; brands?: boolean }) {
  const { t: tp } = useTranslation('model_marketplace');
  const rail = useRef<HTMLDivElement>(null);
  const [canGoBack, setCanGoBack] = useState(false);
  const [canGoForward, setCanGoForward] = useState(false);

  const update = () => {
    const element = rail.current;
    if (!element) return;
    setCanGoBack(element.scrollLeft > 1);
    setCanGoForward(element.scrollWidth - element.clientWidth - element.scrollLeft > 1);
  };

  useEffect(() => {
    const element = rail.current;
    if (!element) return;
    update();
    const observer = new ResizeObserver(update);
    observer.observe(element);
    return () => observer.disconnect();
  }, [children]);

  return (
    <div className="mp-rail">
      <div className={brands ? 'mp-brands' : 'mp-rail-cards'} onScroll={update} ref={rail}>
        {children}
      </div>
      {canGoBack && (
        <button
          type="button"
          className="mp-previous"
          aria-label={tp('scroll_left')}
          onClick={() => rail.current?.scrollBy({ left: -rail.current.clientWidth * .8 })}
        >
          <ChevronLeft size={17} />
        </button>
      )}
      {canGoForward && (
        <button
          type="button"
          className="mp-next"
          aria-label={tp('scroll_right')}
          onClick={() => rail.current?.scrollBy({ left: rail.current.clientWidth * .8 })}
        >
          <ChevronRight size={17} />
        </button>
      )}
    </div>
  );
}

const TrendingPage: React.FC<TrendingPageProps> = ({
  config,
  searchQuery,
  setSearchQuery,
  models,
  providers,
  onSelectModel,
  renderModel,
  lobeIconSrc,
  handleLobeIconError,
  onViewAllModels,
  onSelectProvider,
  displayClassName
}) => {
  const { t: tp } = useTranslation('model_marketplace');
  const { lang, copy: { home } } = usePortalCraftCopy();
  const localizeProviderName = (name?: string, nameEn?: string) =>
    displayClassName ? displayClassName(name, nameEn, name || '') : (name || '');
  const localizeSectionTitle = (title?: string) => {
    if (!title) return '';
    if (title === '模型厂家') return tp('model_providers', '模型厂家');
    if (title === 'Seedance 2.0 专题') return tp('fallback_seedance_title', 'Seedance 2.0 专题');
    if (title === 'Grok Imagine 专题') return tp('fallback_grok_title', 'Grok Imagine 专题');
    return displayClassName ? displayClassName(title, undefined, title) : title;
  };
  const localizeSectionDesc = (desc?: string) => {
    if (!desc) return '';
    if (desc === '探索为平台提供强大底层支持的顶尖AI服务商') return tp('fallback_labs_desc', desc);
    if (desc === '字节跳动推出的全新 SOTA 级视频生成模型，即刻体验惊艳的视听合一生成能力。') return tp('fallback_seedance_desc', desc);
    if (desc === '由 xAI 强力驱动的高品质视频、图像与自然语音生成模型系列。') return tp('fallback_grok_desc', desc);
    return desc;
  };
  const [currentHeroIndex, setCurrentHeroIndex] = useState(0);
  const [paused, setPaused] = useState(false);
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const video = useRef<HTMLVideoElement>(null);
  const [reduceMotion, setReduceMotion] = useState(() => window.matchMedia('(prefers-reduced-motion: reduce)').matches);

  useEffect(() => {
    const media = window.matchMedia('(prefers-reduced-motion: reduce)');
    const update = () => setReduceMotion(media.matches);
    media.addEventListener('change', update);
    return () => media.removeEventListener('change', update);
  }, []);

  const [searchHistory, setSearchHistory] = useState<string[]>(() => {
    try {
      const saved = localStorage.getItem('mp_trending_search_history');
      const entries = saved ? JSON.parse(saved) : [];
      return Array.isArray(entries) ? entries.filter(item => typeof item === 'string').slice(0, 8) : [];
    } catch (e) {
      return [];
    }
  });

  const handleAddSearchHistory = (keyword: string) => {
    if (!keyword.trim()) return;
    const trimmed = keyword.trim();
    const filtered = searchHistory.filter(item => item !== trimmed);
    const updated = [trimmed, ...filtered].slice(0, 8);
    setSearchHistory(updated);
    try {
      localStorage.setItem('mp_trending_search_history', JSON.stringify(updated));
    } catch (e) {}
  };

  const handleClearSearchHistory = () => {
    setSearchHistory([]);
    try {
      localStorage.removeItem('mp_trending_search_history');
    } catch (e) {}
  };

  const validModels = React.useMemo(() => models.filter(m => m.name || m.original_id || m.model_id), [models]);

  // Only render slides and models from this site's public catalogue.
  const slides = Array.isArray(config?.hero_slides) && config.hero_slides.length
    ? config.hero_slides
    : config?.hero?.title ? [config.hero] : [];
  const activeSlide = slides[currentHeroIndex] || slides[0];
  const videoUrl = isVideoUrl(activeSlide?.bg_image) ? activeSlide.bg_image : undefined;
  const isSearchActive = searchQuery.trim().length > 0;
  const activeHeroTryModel = (() => {
    if (!activeSlide) return null;
    const rawTryId = String(activeSlide.try_model_id || '');
    if (rawTryId) {
      const tryId = rawTryId.replace(/^orig:/, '');
      const found = models.find(m =>
        m.mid === tryId ||
        m.id?.toString() === tryId ||
        m.original_id === tryId ||
        m.model_id === tryId ||
        m.name === tryId ||
        (m.original_id && m.original_id.toLowerCase() === tryId.toLowerCase()) ||
        (m.model_id && m.model_id.toLowerCase() === tryId.toLowerCase()) ||
        (m.name && m.name.toLowerCase() === tryId.toLowerCase()) ||
        (m.mid && m.mid.toLowerCase() === tryId.toLowerCase()) ||
        (m.variants && m.variants.some((v: any) => (v.original_id || v.model_id || '').toLowerCase() === tryId.toLowerCase()))
      );
      if (found) return found;
      // Partial match fallback if try_model_id contains or is contained in model identifiers
      const partialMatch = models.find(m =>
        (m.original_id && m.original_id.toLowerCase().includes(tryId.toLowerCase())) ||
        (m.model_id && m.model_id.toLowerCase().includes(tryId.toLowerCase())) ||
        (m.name && m.name.toLowerCase().includes(tryId.toLowerCase()))
      );
      if (partialMatch) return partialMatch;
    }

    // Smart fallback by slide title keywords if try_model_id is empty or unmatched
    const titleLower = (activeSlide.title || '').toLowerCase();
    if (titleLower.includes('kling') || titleLower.includes('可灵')) {
      const foundKling = models.find(m => (m.original_id || m.model_id || m.name || '').toLowerCase().includes('kling'));
      if (foundKling) return foundKling;
    }
    if (titleLower.includes('seedance')) {
      const foundSeedance = models.find(m => (m.original_id || m.model_id || m.name || '').toLowerCase().includes('seedance'));
      if (foundSeedance) return foundSeedance;
    }
    if (titleLower.includes('flux')) {
      const foundFlux = models.find(m => (m.original_id || m.model_id || m.name || '').toLowerCase().includes('flux'));
      if (foundFlux) return foundFlux;
    }

    return null;
  })();

  useEffect(() => {
    const clip = video.current;
    if (!clip) return;
    if (paused || reduceMotion) clip.pause();
    else void clip.play().catch(() => {});
  }, [videoUrl, paused, reduceMotion, isSearchActive]);

  useEffect(() => {
    if (slides.length < 2 || paused || hovered || focused || reduceMotion || isSearchActive) return;
    const timer = window.setTimeout(() => setCurrentHeroIndex(index => (index + 1) % slides.length), 7000);
    return () => window.clearTimeout(timer);
  }, [slides.length, currentHeroIndex, paused, hovered, focused, reduceMotion, isSearchActive]);

  const [perSectionLimit, setPerSectionLimit] = useState<number | string>(16);

  // Section 1: Trending (Latest updated/added models)
  const limitNum = perSectionLimit === 'all' ? validModels.length : Number(perSectionLimit);
  const trendingModels = validModels.slice(0, limitNum);

  const customSections = Array.isArray(config?.sections) ? config.sections : [];

  const searchableModels = React.useMemo(() => {
    const map = new Map<string, any>();
    validModels.forEach(m => {
      const key = m.mid || m.original_id || m.name || m.id?.toString();
      if (key) map.set(key, m);
    });
    return Array.from(map.values());
  }, [validModels]);

  const matchSearchModel = (m: any, query: string): boolean => {
    if (!query) return true;
    const q = query.trim().toLowerCase();
    if (!q) return true;

    const keywords = q.split(/\s+/).filter(Boolean);

    const name = (m.name || '').toLowerCase();
    const origId = (m.original_id || '').toLowerCase();
    const mid = (m.mid || '').toLowerCase();
    const provider = providerTerms(m).join(' ').toLowerCase();
    const category = (m.category || m.type_name || '').toLowerCase();
    const desc = (m.description || m.model_description || '').toLowerCase();
    const tagsList = Array.isArray(m.tags) ? m.tags.join(' ').toLowerCase() : '';

    const fullText = [
      name, origId, mid, m.model_id, provider, category, desc, tagsList, m.description_en, m.type_name_en,
      descriptionFor(m, lang),
      localizeProviderName(m.provider_name, m.provider_name_en),
      displayClassName?.(m.type_name || m.category, m.type_name_en, ''),
    ].join(' ').toLowerCase();

    return keywords.every(kw => {
      if (fullText.includes(kw)) return true;

      // Category / Tag Aliases for recommendation pills
      if (kw.includes('图生视频') || kw.includes('视频')) {
        if (category.includes('video') || category.includes('视频') || tagsList.includes('视频') || name.includes('video') || name.includes('kling') || name.includes('seedance') || name.includes('sora') || name.includes('runway') || name.includes('luma') || name.includes('hailuo') || name.includes('pika') || name.includes('hunyuan') || name.includes('grok')) return true;
      }
      if (kw.includes('flux') || kw.includes('图像') || kw.includes('文生图') || kw.includes('画质')) {
        if (name.includes('flux') || category.includes('image') || category.includes('图') || tagsList.includes('flux') || tagsList.includes('画质') || desc.includes('flux')) return true;
      }
      if (kw.includes('3d') || kw.includes('3维')) {
        if (fullText.includes('3d') || fullText.includes('mesh') || fullText.includes('tripo') || fullText.includes('rodin')) return true;
      }
      if (kw.includes('音乐') || kw.includes('音频') || kw.includes('语音') || kw.includes('audio') || kw.includes('music') || kw.includes('tts')) {
        if (category.includes('audio') || category.includes('speech') || category.includes('语音') || category.includes('音乐') || tagsList.includes('音乐') || tagsList.includes('语音') || name.includes('suno') || name.includes('udio') || name.includes('tts') || name.includes('elevenlabs')) return true;
      }
      if (kw.includes('抠图') || kw.includes('去背景') || kw.includes('微调') || kw.includes('试衣')) {
        if (fullText.includes(kw) || tagsList.includes(kw)) return true;
      }
      return false;
    });
  };

  const searchResults = isSearchActive
    ? searchableModels.filter(m => matchSearchModel(m, searchQuery))
    : [];

  const handleInputChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    setSearchQuery(e.target.value);
  };

  const handleClearSearch = () => {
    setSearchQuery('');
  };

  const renderProviders = (items: any[]) => (
    <TopicRail brands>
      {items.map(provider => (
        <button
          type="button"
          key={provider.id || provider.name}
          onClick={() => onSelectProvider?.(provider)}
        >
          <img
            src={lobeIconSrc(provider.logo, undefined, provider.name)}
            alt=""
            onError={handleLobeIconError}
          />
          {localizeProviderName(provider.name, provider.name_en)}
        </button>
      ))}
    </TopicRail>
  );

  const renderSectionTopic = (sec: any, secIdx: number) => {
    let itemsToRender: any[] = [];

    if (sec.type === 'models' || sec.type === 'groups') {
      if (Array.isArray(sec.items) && sec.items.length > 0) {
        const origItems = sec.items
          .filter((it: string) => typeof it === 'string' && it.startsWith('orig:'))
          .map((it: string) => it.replace('orig:', '').toLowerCase());

        const groupItems = sec.items
          .filter((it: string) => typeof it === 'string' && it.startsWith('group:'))
          .map((it: string) => it.replace('group:', ''));

        const directItems = sec.items.filter((it: string) => typeof it !== 'string' || (!it.startsWith('group:') && !it.startsWith('orig:')));

        itemsToRender = validModels.filter(m => {
          const mOrigId = (m.original_id || m.model_id || '').toLowerCase();
          const mMid = (m.mid || m.id?.toString() || '').toLowerCase();

          // 1. Original ID group match (orig: prefix or exact original_id)
          if (origItems.length > 0) {
            const isOrigMatch = origItems.some((o: string) =>
              mOrigId === o ||
              mMid === o ||
              (m.variants && m.variants.some((v: any) => (v.original_id || v.model_id || '').toLowerCase() === o))
            );
            if (isOrigMatch) return true;
          }

          // 2. Direct ID or Name match
          const directMatch = directItems.includes(m.mid) ||
            directItems.includes(m.id?.toString()) ||
            directItems.includes(m.original_id) ||
            directItems.includes(m.model_id) ||
            directItems.includes(m.name);
          if (directMatch) return true;

          // 3. Capability group / category match
          if (groupItems.length > 0) {
            const cat = (m.type_name || m.category || '').toLowerCase();
            return groupItems.some((g: string) => {
              const gLower = g.toLowerCase();
              return cat.includes(gLower) || gLower.includes(cat);
            });
          }

          return false;
        });
      }
      if (!sec.items?.length) {
        const series = String(sec.title || '').match(/seedance|grok/i)?.[0];
        itemsToRender = series ? validModels.filter(m => matchSearchModel(m, series)) : validModels.slice(0, 6);
      }
    } else {
      itemsToRender = sec.items?.length
        ? providers.filter(p => sec.items.includes(String(p.id)) || sec.items.includes(p.name) ||
          (isAlibaba(p.name) && sec.items.some((value: unknown) => typeof value === 'string' && isAlibaba(value))))
        : providers;
    }
    if (!itemsToRender.length) return null;
    return (
      <section key={sec.id || secIdx} className="mp-topic">
        <h2>{localizeSectionTitle(sec.title)}</h2>
        {sec.description && <p>{localizeSectionDesc(sec.description)}</p>}
        {sec.type === 'models' || sec.type === 'groups'
          ? <TopicRail>{itemsToRender.slice(0, limitNum).map((model, index) => renderModel(model, index))}</TopicRail>
          : renderProviders(itemsToRender)}
      </section>
    );
  };

  return (
    <div className="mp-trending">
      <div className="mp-toolbar">
        <Input
          className="mp-search"
          prefix={<Search size={17} />}
          aria-label={tp('search_placeholder_trending')}
          placeholder={tp('search_placeholder_trending')}
          value={searchQuery}
          onChange={handleInputChange}
          onPressEnter={() => handleAddSearchHistory(searchQuery)}
          allowClear
        />
        <Button
          onClick={() => {
            handleAddSearchHistory(searchQuery);
            onViewAllModels?.(searchQuery);
          }}
        >
          {tp('view_all_models')}
        </Button>
      </div>
      {searchHistory.length > 0 && (
        <div className="mp-selection">
          <span>{tp('search_history')}</span>
          {searchHistory.map(keyword => (
            <button
              key={keyword}
              type="button"
              onClick={() => {
                setSearchQuery(keyword);
                handleAddSearchHistory(keyword);
              }}
            >
              {keyword}
            </button>
          ))}
          <button type="button" className="mp-reset" onClick={handleClearSearchHistory}>{tp('clear_history')}</button>
        </div>
      )}
      {isSearchActive ? (
        <section className="mp-topic">
          <div className="mp-topic-head">
            <h2>{tp('search_results')} · {searchResults.length}</h2>
            <Button onClick={handleClearSearch}>{tp('clear_search')}</Button>
          </div>
          {searchResults.length > 0
            ? <div className="mp-grid">{searchResults.map((model, index) => renderModel(model, index))}</div>
            : <p>{tp('no_search_results_for', { query: searchQuery })}</p>}
        </section>
      ) : (
        <>
          {activeSlide && (
            <section
              className="mp-feature"
              onMouseEnter={() => setHovered(true)}
              onMouseLeave={() => setHovered(false)}
              onFocus={() => setFocused(true)}
              onBlur={() => setFocused(false)}
            >
              <div>
                <div key={currentHeroIndex} className="mp-feature-body">
                  {activeSlide.category && <span>{displayClassName?.(activeSlide.category) || activeSlide.category}</span>}
                  <h2>{activeSlide.title}</h2>
                  {activeSlide.description && <p>{activeSlide.description}</p>}
                  {activeHeroTryModel && <Button type="primary" onClick={() => onSelectModel(activeHeroTryModel)}>{tp('pricing')}</Button>}
                  {activeSlide.docs_url && <Button href={activeSlide.docs_url} target="_blank" rel="noopener noreferrer">{tp('view_docs')}</Button>}
                </div>
                {(slides.length > 1 || (videoUrl && !reduceMotion)) && (
                  <div className="mp-slide-nav">
                    {slides.length > 1 && slides.map((slide: any, index: number) => (
                      <button
                        type="button"
                        key={slide.id || index}
                        aria-label={slide.title || String(index + 1)}
                        aria-pressed={slide === activeSlide}
                        onClick={() => setCurrentHeroIndex(index)}
                      />
                    ))}
                    {!reduceMotion && (
                      <button type="button" aria-label={paused ? home.play : home.pause} onClick={() => setPaused(!paused)}>
                        {paused ? <Play size={14} /> : <Pause size={14} />}
                      </button>
                    )}
                  </div>
                )}
              </div>
              {videoUrl
                ? <video ref={video} src={videoUrl} loop muted playsInline aria-hidden />
                : activeSlide.bg_image && <img src={activeSlide.bg_image} alt="" />}
            </section>
          )}
          {providers.length > 0 && renderProviders(providers)}
          <section className="mp-topic">
            <div className="mp-topic-head">
              <h2>{tp('popular_models')}</h2>
              <label>
                {tp('per_section')}
                <Select
                  aria-label={tp('per_section')}
                  value={perSectionLimit}
                  onChange={setPerSectionLimit}
                  options={[
                    ...[8, 12, 16, 24, 32].map(value => ({ value, label: String(value) })),
                    { value: 'all', label: tp('filter_all') },
                  ]}
                />
              </label>
            </div>
            {trendingModels.length > 0
              ? <TopicRail>{trendingModels.map((model, index) => renderModel(model, index))}</TopicRail>
              : <p>{tp('no_models')}</p>}
          </section>
          {customSections.length > 0
            ? customSections.map(renderSectionTopic)
            : ['Seedance 2.0 专题', 'Grok Imagine 专题'].map((title, index) =>
              renderSectionTopic({ type: 'models', title }, index))}

        </>
      )}
    </div>
  );
};

export default TrendingPage;
