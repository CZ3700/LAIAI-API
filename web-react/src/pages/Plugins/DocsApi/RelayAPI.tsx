import React, { useState, useEffect, useMemo } from 'react';
import { getAnnouncementLabel, getAnnouncementDisplayTime } from '../../../utils/announcement';
import { applyDocsContentVars, buildDocHref, formatPresetDocTitle, formatPresetCategoryName } from '../../../utils/docsContentVars';
import { usePublicAnnouncements } from '../ModelMarketplace/usePublicAnnouncements';
import { Link, useNavigate, useParams, useLocation } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Popover, Badge, message, Spin, Empty, Drawer, Grid, Modal } from 'antd';
import {
  PanelLeft, Bell, Folder, FileText, ChevronRight, Search, Copy, Check,
  Terminal, Rocket, BookOpen, Settings, Code, Sparkles, AlertTriangle,
  XCircle, CheckCircle2, ListTree, ClipboardList, Palette
} from 'lucide-react';
import ReactMarkdown from 'react-markdown';
import rehypeHighlight from 'rehype-highlight';
import remarkGfm from 'remark-gfm';
import { docExamples, headingId, snippetLanguage } from './docExamples';
import { searchDocs } from './docSearch';
import './docsReader.css';

import request from '../../../utils/request';
import { resolveContentLang } from '../../../utils/language';
import PortalLayout from '../../Portal/PortalLayout';
import { usePortalConsole } from '../../Portal/usePortalConsole';
import { usePortalCraftCopy } from '../../Portal/portalCraftCopy';
import useSettingsStore from '../../../store/settings';
import { formatApiDateTime } from '../../../utils/timedisplay';
import { copyToClipboard } from '../../../utils/clipboard';

interface DocTreeNode {
  id: number;
  parent_id: number | null;
  title: string;
  is_dir: boolean;
  sort_order: number;
  is_active: boolean;
  slug?: string;
  category_id?: number | null;
  default_expanded?: boolean;
  children: DocTreeNode[];
}

function treeHasExpandFlag(nodes: DocTreeNode[]): boolean {
  for (const node of nodes) {
    if (typeof node.default_expanded === 'boolean') return true;
    if (node.children?.length && treeHasExpandFlag(node.children)) return true;
  }
  return false;
}

function isQuickstartDir(node: DocTreeNode): boolean {
  const slug = (node.slug || '').toLowerCase();
  if (slug === 'quickstart') return true;
  const title = node.title.toLowerCase();
  return title.includes('快速开始') || title.includes('quick start') || title.includes('quickstart');
}

/** 用户端侧栏默认展开的目录。有配置时按配置；旧接口没有该字段时只展开快速开始。 */
function sidebarDefaultOpenKeys(nodes: DocTreeNode[]): string[] {
  const keys: string[] = [];
  const useFlag = treeHasExpandFlag(nodes);
  const walk = (list: DocTreeNode[], ancestors: string[]) => {
    for (const node of list) {
      if (!node.is_dir) continue;
      const key = `dir-${node.id}`;
      const chain = [...ancestors, key];
      const open = useFlag ? !!node.default_expanded : isQuickstartDir(node);
      if (open) keys.push(...chain);
      if (node.children?.length) walk(node.children, chain);
    }
  };
  walk(nodes, []);
  return Array.from(new Set(keys));
}

// ----------------------------------------------------
// 递归提取 React 节点纯文本，避免代码块高亮标签被 String() 强转导致 [object Object]
const extractText = (node: any): string => {
  if (node == null) return '';
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(extractText).join('');
  if (node.props?.children) return extractText(node.props.children);
  return '';
};

function CopyButton({ value, markdown = false }: { value: string; markdown?: boolean }) {
  const { t } = useTranslation('docs_api');
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timeout = window.setTimeout(() => setCopied(false), 1900);
    return () => window.clearTimeout(timeout);
  }, [copied]);

  const copy = async () => {
    if (await copyToClipboard(value)) setCopied(true);
    else message.error(t('msg_copy_failed'));
  };
  const label = copied ? t('copied') : t(markdown ? 'copy_md' : 'copy');

  return (
    <button type="button" className="doc-copy" aria-label={label} title={label}
      data-copied={copied} onClick={copy}>
      {copied ? <Check size={15} /> : <Copy size={15} />}
      <span aria-live="polite">{label}</span>
    </button>
  );
}

function ExampleTabs({ items, markdownComponents }: {
  items: { title: string; content: string }[];
  markdownComponents: React.ComponentProps<typeof ReactMarkdown>['components'];
}) {
  const [current, setCurrent] = useState(0);
  if (!items.length) return null;
  return (
    <div className="doc-tabs">
      <div className="doc-tab-list">
        {items.map((item, index) => (
          <button key={index} type="button" aria-pressed={index === current} onClick={() => setCurrent(index)}>
            {item.title}
          </button>
        ))}
      </div>
      <ReactMarkdown key={current} components={markdownComponents} remarkPlugins={[remarkGfm]} rehypePlugins={[rehypeHighlight]}>
        {items[current]?.content || ''}
      </ReactMarkdown>
    </div>
  );
}

// ----------------------------------------------------
// 辅助函数：解析多块自定义容器类型 (Cards, Steps, Tabs)
// ----------------------------------------------------
const parseMarkdownBlocks = (text: string) => {
  const sections: { type: string; content: string }[] = [];
  const lines = text.split('\n');
  let currentType = 'markdown';
  let currentContent: string[] = [];

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (line.trim().startsWith(':::')) {
      if (currentContent.length > 0) {
        sections.push({ type: currentType, content: currentContent.join('\n') });
        currentContent = [];
      }

      const typeMatch = line.match(/^:::\s*(\w+)/);
      if (typeMatch && currentType === 'markdown') {
        currentType = typeMatch[1];
      } else {
        currentType = 'markdown';
      }
    } else {
      currentContent.push(line);
    }
  }

  if (currentContent.length > 0) {
    sections.push({ type: currentType, content: currentContent.join('\n') });
  }

  return sections;
};

// 解析 Cards 内容块中的卡片
const parseCards = (content: string) => {
  const items: { title: string; desc: string; href: string; icon: string }[] = [];
  const cardBlocks = content.split('###').slice(1);

  for (const block of cardBlocks) {
    const lines = block.split('\n');
    const titleLine = lines[0].trim();
    let desc = '';
    let href = '';
    let icon = '';

    const linkMatch = block.match(/\[.*?\]\((.*?)\)/);
    if (linkMatch) {
      href = linkMatch[1];
    }

    const cleanBlock = block.replace(/\[.*?\]\(.*?\)/g, '');
    const descLines = cleanBlock.split('\n').slice(1).map(l => l.trim()).filter(l => l.length > 0);
    desc = descLines.join(' ');

    const iconMatch = titleLine.match(/\{icon:\s*(\w+)\}/);
    let title = titleLine;
    if (iconMatch) {
      icon = iconMatch[1];
      title = titleLine.replace(/\{icon:\s*(\w+)\}/, '').trim();
    }

    items.push({ title, desc, href, icon });
  }

  return items;
};

// 解析 Tabs 中的子选项卡
const parseTabs = (content: string) => {
  const tabs: { title: string; content: string }[] = [];
  const tabBlocks = content.split(/^[ \t]*===[ \t]*/m).slice(1);

  for (const block of tabBlocks) {
    const lines = block.split('\n');
    const title = lines[0].trim();
    const tabContent = lines.slice(1).join('\n').trim();
    tabs.push({ title, content: tabContent });
  }

  return tabs;
};

const cardIcons: Record<string, typeof FileText> = {
  rocket: Rocket, quickstart: Rocket, api: Code, code: Code, settings: Settings, config: Settings,
  book: BookOpen, guide: BookOpen, terminal: Terminal, cli: Terminal,
};

// ----------------------------------------------------
// 主组件 RelayAPI
// ----------------------------------------------------
/** API 教程（docs_api）与高级门户文档（site_portal_pro）数据源隔离，互不抢读 */
const DOCS_API_PREFIX = '/plugins/docs-api';
const SITE_PORTAL_PRO_PREFIX = '/plugins/site-portal-pro';

export interface RelayAPIProps {
  /** 未传时固定走 docs_api 的 /docs；门户文档走 /home-pro/devdocs */
  apiPrefix?: string;
  baseRoute?: string;
}

const RelayAPI: React.FC<RelayAPIProps> = ({ apiPrefix, baseRoute }) => {
  const resolvedApiPrefix = apiPrefix ?? DOCS_API_PREFIX;
  const isSitePortalPro = resolvedApiPrefix === SITE_PORTAL_PRO_PREFIX;
  const navigate = useNavigate();
  const { id } = useParams<{ id?: string }>();
  const { hash } = useLocation();
  const { consolePath } = usePortalConsole();
  const { copy } = usePortalCraftCopy();
  const { settings } = useSettingsStore();
  const { t: _t, i18n } = useTranslation();
  const { t: docsT } = useTranslation('docs_api');

  const screens = Grid.useBreakpoint();
  const [collapsed, setCollapsed] = useState(() => {
    try {
      return localStorage.getItem('docs_api_sidebar_collapsed') === 'true';
    } catch {
      return false;
    }
  });
  const [openTreeDrawer, setOpenTreeDrawer] = useState(false);
  const [openOutlineDrawer, setOpenOutlineDrawer] = useState(false);
  const { announcements, unreadCount, announcementsDrawerVisible, setAnnouncementsDrawerVisible } = usePublicAnnouncements();
  const toggleTree = () => {
    if (!screens.lg) {
      setOpenTreeDrawer(true);
      return;
    }
    setCollapsed(!collapsed);
    try {
      localStorage.setItem('docs_api_sidebar_collapsed', String(!collapsed));
    } catch {
      // This preference is optional in private browsing.
    }
  };

  // 动态文档状态
  const [treeData, setTreeData] = useState<DocTreeNode[]>([]);
  const contentLang = resolveContentLang(i18n.language);
  const treeUrl = `${resolvedApiPrefix}/public/tree?lang=${contentLang}`;
  const [loadedTreeUrl, setLoadedTreeUrl] = useState('');
  const loading = loadedTreeUrl !== treeUrl;
  const [pluginEnabled, setPluginEnabled] = useState(true);
  const [forbidden, setForbidden] = useState(false);
  const [docDetail, setDocDetail] = useState<any>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [expandedMenuKeys, setExpandedMenuKeys] = useState<string[]>([]);
  const [activeAnchor, setActiveAnchor] = useState<string>('');

  // 分类状态
  const [categories, setCategories] = useState<any[]>([]);
  const [activeCategoryId, setActiveCategoryId] = useState<number | null>(null);

  // 查找某个文档 ID 的父级 slug
  const findParentSlug = (nodes: DocTreeNode[], targetId: number): string | null => {
    for (const node of nodes) {
      if (node.children && node.children.length > 0) {
        if (node.children.some(child => child.id === targetId)) {
          return node.slug || null;
        }
        const found = findParentSlug(node.children, targetId);
        if (found !== null) {
          return found;
        }
      }
    }
    return null;
  };

  // 转换数据库 ID 为 URL 别名 (例如 15 -> doc0015)
  const idToSlug = (docId: number): string => {
    return `doc${String(docId).padStart(4, '0')}`;
  };

  // 从 URL 别名或原始数字中提取数据库 ID
  const slugToId = (slug?: string): number | null => {
    if (!slug) return null;
    const match = slug.match(/^doc(\d{4,})$/);
    if (match) {
      return parseInt(match[1], 10);
    }
    const num = parseInt(slug, 10);
    return isNaN(num) ? null : num;
  };

  const selectedDocId = useMemo(() => {
    return slugToId(id);
  }, [id]);

  const basePath = useMemo(() => {
    if (baseRoute) return baseRoute;
    const path = window.location.pathname;
    if (path.includes('/docs')) {
      const idx = path.indexOf('/docs');
      return path.substring(0, idx) + '/docs';
    }
    return '/docs';
  }, [baseRoute]);

  const cleanTitle = (title: string, slug?: string): string =>
    formatPresetDocTitle(title, slug, docsT);

  const currentDocTitle = useMemo(() => {
    if (docDetail?.title) {
      return cleanTitle(docDetail.title, docDetail.slug);
    }
    if (selectedDocId && treeData.length > 0) {
      const findNode = (nodes: DocTreeNode[]): DocTreeNode | null => {
        for (const n of nodes) {
          if (n.id === selectedDocId) return n;
          if (n.children && n.children.length > 0) {
            const found = findNode(n.children);
            if (found) return found;
          }
        }
        return null;
      };
      const node = findNode(treeData);
      if (node) return cleanTitle(node.title, node.slug);
    }
    return '';
  }, [docDetail?.title, docDetail?.slug, selectedDocId, treeData, i18n.language]);

  useEffect(() => {
    const displaySiteName = settings?.site?.name || settings?.site?.title || 'LAIAI';
    document.title = [currentDocTitle, copy.nav.docs, displaySiteName].filter(Boolean).join(' · ');
  }, [currentDocTitle, copy.nav.docs, settings?.site?.name, settings?.site?.title]);

  const findFirstArticle = (nodes: DocTreeNode[]): DocTreeNode | null => {
    for (const node of nodes) {
      if (!node.is_dir) {
        return node;
      }
      if (node.children && node.children.length > 0) {
        const found = findFirstArticle(node.children);
        if (found) return found;
      }
    }
    return null;
  };

  const isDocInTree = (nodes: DocTreeNode[], targetId: number): boolean => {
    for (const node of nodes) {
      if (!node.is_dir && node.id === targetId) return true;
      if (node.children && node.children.length > 0 && isDocInTree(node.children, targetId)) {
        return true;
      }
    }
    return false;
  };

  const cleanTreeTitles = (nodes: DocTreeNode[]): DocTreeNode[] => {
    return nodes.map(node => ({
      ...node,
      title: cleanTitle(node.title, node.slug),
      children: node.children ? cleanTreeTitles(node.children) : []
    }));
  };

  // 拉取文档树（按路由绑定的 apiPrefix，不再跨插件回退）
  useEffect(() => {
    let stale = false;
    setLoadedTreeUrl('');
    setForbidden(false);
    setPluginEnabled(true);
    setTreeData([]);
    const fetchDocTree = async () => {
      try {
        const res: any = await request.get(treeUrl);
        if (stale) return;
        if (res && res.tree) {
          const cleanedTree = cleanTreeTitles(res.tree);
          setTreeData(cleanedTree);
          setExpandedMenuKeys(sidebarDefaultOpenKeys(cleanedTree));
        }

        if (isSitePortalPro) {
          try {
            const catRes = await request.get(`${resolvedApiPrefix}/public/docs/categories`, {
              skipErrorHandler: true,
            } as any) as any;
            if (stale) return;
            if (catRes && catRes.categories) {
              // 同名分类只保留 id 最小的一条，避免「API 参考」重复展示
              const seen = new Set<string>();
              const cats = [...catRes.categories]
                .sort((a: any, b: any) => a.id - b.id)
                .filter((c: any) => {
                  if (seen.has(c.name)) return false;
                  seen.add(c.name);
                  return true;
                })
                .sort((a: any, b: any) => {
                  const aDef = a.is_default === 1 ? 1 : 0;
                  const bDef = b.is_default === 1 ? 1 : 0;
                  if (aDef !== bDef) return bDef - aDef;
                  return a.sort_order - b.sort_order || a.id - b.id;
                });
              setCategories(cats);
              if (cats.length > 0) {
                const defCat = cats.find((c: any) => c.is_default === 1) || cats[0];
                setActiveCategoryId(defCat.id);
              }
            }
          } catch (catErr) {
            if (stale) return;
            console.warn('加载文档分类失败', catErr);
            setCategories([]);
            setActiveCategoryId(null);
          }
        }
      } catch (error: any) {
        if (stale) return;
        const status = error?.response?.status || error?.status;
        if (status === 403) {
          setForbidden(true);
        } else {
          setPluginEnabled(false);
        }
      } finally {
        if (!stale) setLoadedTreeUrl(treeUrl);
      }
    };
    fetchDocTree();
    return () => { stale = true; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [treeUrl]);

  // 切换语言或页面后，忽略上一份目录和正文的迟到响应。
  useEffect(() => {
    setDocDetail(null);
    if (loading || !selectedDocId || !isDocInTree(treeData, selectedDocId)) {
      setDetailLoading(false);
      return;
    }
    let stale = false;
    const fetchDocContent = async () => {
      try {
        setDetailLoading(true);
        const res: any = await request.get(
          `${resolvedApiPrefix}/public/docs/${selectedDocId}?lang=${contentLang}`,
        );
        if (!stale && res?.doc) {
          setDocDetail({
            ...res.doc,
            title: cleanTitle(res.doc.title, res.doc.slug),
          });
        }
      } catch {
        if (!stale) message.error(docsT('client_msg_fetch_content_failed'));
      } finally {
        if (!stale) setDetailLoading(false);
      }
    };
    fetchDocContent();
    return () => { stale = true; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedDocId, resolvedApiPrefix, contentLang, loading, treeData]);

  // 查找选中文档的所有级目录 ID
  const findParentDirIds = (nodes: DocTreeNode[], targetId: number, currentParents: string[] = []): string[] => {
    for (const node of nodes) {
      if (node.id === targetId) {
        return currentParents;
      }
      if (node.is_dir && node.children) {
        const found = findParentDirIds(node.children, targetId, [...currentParents, `dir-${node.id}`]);
        if (found.length > 0) {
          return found;
        }
      }
    }
    return [];
  };

  // 当选择文档改变时，自动展开其父级目录
  useEffect(() => {
    if (selectedDocId && treeData.length > 0) {
      const parentIds = findParentDirIds(treeData, selectedDocId);
      if (parentIds.length > 0) {
        setExpandedMenuKeys(prev => {
          const unique = new Set([...prev, ...parentIds]);
          return Array.from(unique);
        });
      }
    }
  }, [selectedDocId, treeData]);

  // 当选中文档改变时，同步分类状态（例如直接访问某文档 URL）
  useEffect(() => {
    if (selectedDocId && treeData.length > 0 && categories.length > 0) {
      // 沿父链向上解析 category_id（子文档通常自身为空，需继承根目录分类）
      const resolveCategoryId = (targetId: number): number | null => {
        const byId = new Map<number, DocTreeNode>();
        const index = (nodes: DocTreeNode[]) => {
          nodes.forEach(n => {
            byId.set(n.id, n);
            if (n.children?.length) index(n.children);
          });
        };
        index(treeData);
        const visited = new Set<number>();
        let current: number | null = targetId;
        while (current != null && !visited.has(current)) {
          visited.add(current);
          const node = byId.get(current);
          if (!node) break;
          if (node.category_id != null && node.category_id !== undefined) {
            return node.category_id;
          }
          current = node.parent_id ?? null;
        }
        const defCat = categories.find(c => c.is_default === 1)
          || categories.find(c => c.name === 'API 参考' || c.name === 'API参考')
          || categories[0];
        return defCat?.id ?? null;
      };
      const catId = resolveCategoryId(selectedDocId);
      if (catId) {
        setActiveCategoryId(catId);
      }
    }
  }, [selectedDocId, treeData, categories]);

  const errorCodesHref = useMemo(
    () => buildDocHref(treeData, 'error-codes', basePath),
    [treeData, basePath],
  );

  const processedContent = useMemo(() => {
    if (!docDetail?.content) return '';
    let content = docDetail.content;
    const domain = window.location.host;
    const protocol = window.location.protocol;
    const baseUrl = `${protocol}//${domain}`;

    content = applyDocsContentVars(content, {
      domain,
      baseUrl,
      error_codes_href: errorCodesHref,
    });

    return content;
  }, [docDetail, errorCodesHref]);

  const announcementContent = (
    <div className="doc-notices">
      <strong>{_t('header.notifications', '通知')}</strong>
      {announcements.map(item => (
        <section key={item.id}>
          <b>{item.is_pinned === 1 && <em>{_t('common.pinned', '置顶')}</em>}{getAnnouncementLabel(item.title)}</b>
          <time>{formatApiDateTime(getAnnouncementDisplayTime(item), 'YYYY-MM-DD HH:mm')}</time>
          <div dangerouslySetInnerHTML={{ __html: getAnnouncementLabel(item.content) }} />
        </section>
      ))}
    </div>
  );

  const articleHref = (docId: number) => {
    const parentSlug = findParentSlug(treeData, docId);
    return [basePath, parentSlug, idToSlug(docId)].filter(Boolean).join('/');
  };

  const [openSearch, setOpenSearch] = useState(false);
  const [searchFocusIndex, setSearchFocusIndex] = useState(0);

  const defaultCategoryId = useMemo(() => {
    const defCat = categories.find(c => c.is_default === 1);
    if (defCat) return defCat.id;
    const apiRef = categories.find(c => c.name === 'API 参考' || c.name === 'API参考');
    return apiRef?.id ?? categories[0]?.id ?? null;
  }, [categories]);

  const handleCategoryChange = (categoryId: number) => {
    setActiveCategoryId(categoryId);
    const categoryDocs = treeData.filter(node =>
      node.category_id === categoryId ||
      ((node.category_id == null || node.category_id === undefined) && categoryId === defaultCategoryId)
    );
    const firstArticle = findFirstArticle(categoryDocs);
    if (firstArticle) {
      navigate(articleHref(firstArticle.id));
    } else {
      navigate(basePath);
    }
  };

  const filteredTree = useMemo(() => {
    let sourceData = treeData;
    // 有二级分类时按分类过滤根节点；无 category_id 的旧文档归入「API 参考」
    if (isSitePortalPro && categories.length > 0 && activeCategoryId !== null) {
      sourceData = treeData.filter(node =>
        node.category_id === activeCategoryId ||
        ((node.category_id == null || node.category_id === undefined) &&
          activeCategoryId === defaultCategoryId)
      );
    }
    return sourceData;
  }, [treeData, activeCategoryId, isSitePortalPro, categories.length, defaultCategoryId]);

  // 如果 URL 里没有带 ID（或当前 ID 所在分类已隐藏），且 filteredTree 已加载，则自动跳转到第一篇文章
  useEffect(() => {
    if (loading || forbidden || !pluginEnabled) return;
    const isUnavailable = !id || !selectedDocId || !isDocInTree(treeData, selectedDocId);
    if (isUnavailable) {
      if (filteredTree.length > 0) {
        const firstArticle = findFirstArticle(filteredTree);
        if (firstArticle) {
          navigate(articleHref(firstArticle.id), { replace: true });
          return;
        }
      }
      if (id) {
        navigate(basePath, { replace: true });
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id, selectedDocId, loading, forbidden, pluginEnabled, filteredTree, treeData, basePath, navigate]);

  const handleSelectSearchNode = (doc: { id: number; is_dir: boolean }) => {
    if (doc.is_dir) {
      const findDir = (nodes: DocTreeNode[]): DocTreeNode | null => {
        for (const n of nodes) {
          if (n.id === doc.id) return n;
          if (n.children?.length) {
            const found = findDir(n.children);
            if (found) return found;
          }
        }
        return null;
      };
      const dirNode = findDir(treeData);
      setExpandedMenuKeys(prev => Array.from(new Set([...prev, `dir-${doc.id}`])));
      const firstArt = dirNode?.children ? findFirstArticle(dirNode.children) : null;
      if (firstArt) {
        navigate(articleHref(firstArt.id));
      }
    } else {
      navigate(articleHref(doc.id));
    }
    setOpenSearch(false);
  };

  const visibleArticles = useMemo(() => {
    const list: DocTreeNode[] = [];
    const collect = (nodes: DocTreeNode[]) => {
      for (const n of nodes) {
        if (!n.is_dir) {
          list.push(n);
        }
        if (n.children?.length) {
          collect(n.children);
        }
      }
    };
    collect(filteredTree);
    return list;
  }, [filteredTree]);

  const { prevArticle, nextArticle } = useMemo(() => {
    if (!selectedDocId || visibleArticles.length === 0) {
      return { prevArticle: null, nextArticle: null };
    }
    const idx = visibleArticles.findIndex(a => a.id === selectedDocId);
    if (idx === -1) {
      return { prevArticle: null, nextArticle: null };
    }
    return {
      prevArticle: idx > 0 ? visibleArticles[idx - 1] : null,
      nextArticle: idx < visibleArticles.length - 1 ? visibleArticles[idx + 1] : null,
    };
  }, [selectedDocId, visibleArticles]);

  const flatList = useMemo(() => searchDocs(treeData, searchQuery), [treeData, searchQuery]);

  const breadcrumbs = useMemo(() => {
    if (!selectedDocId || treeData.length === 0) return [];
    const path: string[] = [];
    const findPath = (nodes: DocTreeNode[], targetId: number, currentPath: string[]): boolean => {
      for (const node of nodes) {
        if (node.id === targetId) {
          path.push(...currentPath, node.title);
          return true;
        }
        if (node.children && node.children.length > 0) {
          if (findPath(node.children, targetId, [...currentPath, node.title])) {
            return true;
          }
        }
      }
      return false;
    };
    findPath(treeData, selectedDocId, []);
    return path;
  }, [treeData, selectedDocId]);

  interface TocItem {
    text: string;
    level: number;
    anchor: string;
  }
  const { tocList, hasH1 } = useMemo(() => {
    let hasH1 = false;
    const lines = processedContent.split('\n');
    const list: TocItem[] = [];
    let inFence = false;
    lines.forEach((line: string) => {
      if (/^\s*(```|~~~)/.test(line)) {
        inFence = !inFence;
        return;
      }
      if (inFence) return;
      if (/^#\s+/.test(line)) hasH1 = true;
      const match = line.match(/^(##|###)\s+(.+)$/);
      if (match) {
        const level = match[1].length;
        const text = match[2]
          .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
          .replace(/[`*_~]/g, '')
          .trim();
        const anchor = headingId(text);
        list.push({ text, level, anchor });
      }
    });
    return { tocList: list, hasH1 };
  }, [processedContent]);

  // The portal scrolls as a single document. Its sticky header also sets
  // the scroll margin on article headings, including direct hash links.
  useEffect(() => {
    if (!hash || !docDetail || detailLoading) return;
    let id = hash.slice(1);
    try { id = decodeURIComponent(id); } catch { /* Keep malformed fragments literal. */ }
    document.getElementById(id)?.scrollIntoView({ block: 'start' });
  }, [hash, docDetail, detailLoading]);

  useEffect(() => {
    if (!tocList.length || detailLoading) return;
    const onScroll = () => {
      const end = document.documentElement.scrollHeight - window.innerHeight;
      let current = tocList[0].anchor;
      for (const item of tocList) {
        const el = document.getElementById(item.anchor);
        if (!el) continue;
        if (el.getBoundingClientRect().top > 150) break;
        current = el.id;
      }
      if (end > 1 && window.scrollY >= end - 1) current = tocList[tocList.length - 1].anchor;
      setActiveAnchor(current);
    };
    onScroll();
    window.addEventListener('scroll', onScroll, { passive: true });
    window.addEventListener('resize', onScroll);
    return () => {
      window.removeEventListener('scroll', onScroll);
      window.removeEventListener('resize', onScroll);
    };
  }, [tocList, detailLoading]);

  const launchSearch = () => {
    setSearchQuery('');
    setSearchFocusIndex(0);
    setOpenSearch(true);
  };
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.isComposing || !(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 'k') return;
      if (openSearch) {
        event.preventDefault();
        setOpenSearch(false);
        return;
      }
      if (document.querySelector('.ant-modal-wrap:not([style*="display: none"]), .ant-drawer-open')) return;
      event.preventDefault();
      launchSearch();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [openSearch]);

  const getSidebarIcon = (title: string, slug?: string) => {
    const sizeClass = 'w-3.5 h-3.5 shrink-0';
    const colorClass = 'transition-colors';
    const s = (slug || '').toLowerCase();
    if (s === 'quickstart') return <Rocket className={`${sizeClass} ${colorClass}`} />;
    if (s === 'examples') return <Sparkles className={`${sizeClass} ${colorClass}`} />;
    if (s === 'openai' || s === 'volcengine-ark' || s === 'ali-kling' || s === 'google-anthropic' || s === 'site-api') {
      return <Code className={`${sizeClass} ${colorClass}`} />;
    }
    if (s === 'errors') return <AlertTriangle className={`${sizeClass} ${colorClass}`} />;
    if (s === 'best-practices' || s === 'deploy-install') return <BookOpen className={`${sizeClass} ${colorClass}`} />;
    const t = title.toLowerCase();
    if (t.includes('example') || t.includes('示例') || t.includes('範例') || t.includes('コード例') || t.includes('예제') || t.includes('ví dụ')) return <Sparkles className={`${sizeClass} ${colorClass}`} />;
    if (t.includes('form') || t.includes('表单')) return <ClipboardList className={`${sizeClass} ${colorClass}`} />;
    if (t.includes('query') || t.includes('api') || t.includes('code') || t.includes('开发') || t.includes('代码') || t.includes('relay') || t.includes('协议') || t.includes('協議') || t.includes('openai')) return <Code className={`${sizeClass} ${colorClass}`} />;
    if (t.includes('icon') || t.includes('图标') || t.includes('paint') || t.includes('color') || t.includes('style') || t.includes('设计') || t.includes('样式')) return <Palette className={`${sizeClass} ${colorClass}`} />;
    if (t.includes('setting') || t.includes('config') || t.includes('配置') || t.includes('设置')) return <Settings className={`${sizeClass} ${colorClass}`} />;
    if (t.includes('guide') || t.includes('doc') || t.includes('指南') || t.includes('文档') || t.includes('入门') || t.includes('实践') || t.includes('實踐')) return <BookOpen className={`${sizeClass} ${colorClass}`} />;
    if (t.includes('quick') || t.includes('start') || t.includes('快速') || t.includes('クイック') || t.includes('빠른')) return <Rocket className={`${sizeClass} ${colorClass}`} />;
    return <Folder className={`${sizeClass} ${colorClass}`} />;
  };

  const hasSelectedDescendant = (node: DocTreeNode): boolean => {
    if (!selectedDocId || !node.children?.length) return false;
    return node.children.some((child) => child.id === selectedDocId || hasSelectedDescendant(child));
  };

  const renderSidebarTree = (nodes: DocTreeNode[], level = 0): React.ReactNode =>
    nodes.map(node => {
      const icon = level === 0 && getSidebarIcon(node.title, node.slug);
      if (!node.is_dir) {
        return (
          <Link key={node.id} to={articleHref(node.id)} className="doc-leaf"
            aria-current={selectedDocId === node.id ? 'page' : undefined}
            onClick={() => setOpenTreeDrawer(false)}>
            {icon}<span>{node.title}</span>
          </Link>
        );
      }
      const key = 'dir-' + node.id;
      const open = expandedMenuKeys.includes(key);
      return (
        <div key={key} className="doc-branch">
          <button type="button" data-current={hasSelectedDescendant(node)} aria-expanded={open}
            onClick={() => setExpandedMenuKeys(keys => open ? keys.filter(k => k !== key) : [...keys, key])}>
            {icon}<span>{node.title}</span><ChevronRight size={14} />
          </button>
          {open && !!node.children?.length && <div className="doc-subtree">{renderSidebarTree(node.children, level + 1)}</div>}
        </div>
      );
    });

  const examples = useMemo(() => docExamples(processedContent), [processedContent]);
  const showExamples = !!screens.xl && pluginEnabled && !forbidden && !loading && !detailLoading && examples.length > 0;
  const [exampleIndex, setExampleIndex] = useState(0);
  const example = examples[exampleIndex] ?? examples[0];
  useEffect(() => { setExampleIndex(0); }, [examples]);
  useEffect(() => {
    if (!showExamples || !activeAnchor) return;
    const index = examples.findIndex(item => headingId(item.heading) === activeAnchor);
    if (index >= 0) setExampleIndex(index);
  }, [activeAnchor, examples, showExamples]);

  // Keep the highlighted Markdown mounted while scrolling and filtering the index.
  const article = useMemo(() => {
    if (loading || detailLoading) return <div className="doc-state"><Spin /></div>;
    if (!docDetail) return <Empty description={docsT(treeData.length ? 'client_empty_desc' : 'no_docs')} image={Empty.PRESENTED_IMAGE_SIMPLE} />;

    const markdownComponents = {
      h1: ({ children, node, ...props }: any) => {
        const rawText = extractText(children).trim();
        const resolvedH1 =
          docDetail?.slug && docDetail.slug !== 'codex-claude-guide' && rawText
            ? cleanTitle(rawText, docDetail.slug)
            : null;
        return <h1 {...props}>{resolvedH1 || children}</h1>;
      },
      h2: ({ children, node, ...props }: any) => {
        const text = extractText(children);
        const anchor = headingId(text);
        const endpoint = /^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+(\/\S*|https?:\/\/\S+)$/.exec(text.trim());
        if (endpoint) {
          return (
            <h2 id={anchor} {...props} className="doc-endpoint">
              <strong>{endpoint[1]}</strong><span>{endpoint[2]}</span>
              <CopyButton value={endpoint[2]} />
            </h2>
          );
        }
        return <h2 id={anchor} {...props}>{children}</h2>;
      },
      h3: ({ children, node, ...props }: any) => {
        const text = extractText(children);
        const anchor = headingId(text);
        return <h3 id={anchor} {...props}>{children}</h3>;
      },
      a: ({ href, children, node, ...props }: any) => {
        const isExternal = typeof href === 'string' && /^https?:\/\//i.test(href);
        const isInternal = typeof href === 'string' && href.startsWith('/');
        return (
          <a
            href={href}
            target={isExternal ? '_blank' : undefined}
            rel={isExternal ? 'noopener noreferrer' : undefined}
            onClick={(e) => {
              if (isInternal && !e.metaKey && !e.ctrlKey) {
                e.preventDefault();
                navigate(href);
              }
            }}
            {...props}
          >
            {children}
          </a>
        );
      },
      table: ({ children, node, ...props }: any) => (
        <div className="docs-table-wrap" tabIndex={0}><table {...props}>{children}</table></div>
      ),
      pre: ({ children, node }: any) => {
        const code = React.Children.toArray(children)[0];
        const language = React.isValidElement<{ className?: string }>(code)
          ? /language-([^\s]+)/.exec(code.props.className || '')?.[1]
          : '';
        const value = extractText(children).replace(/\n$/, '');
        const index = showExamples ? examples.findIndex(item =>
          item.line === node?.position?.start?.line && item.code === value) : -1;
        if (index >= 0) {
          return (
            <div className="doc-sample-row">
              <button type="button" aria-controls="doc-sample" onClick={() => {
                setExampleIndex(index);
                document.getElementById('doc-sample')?.focus({ preventScroll: true });
              }}>
                <Terminal size={15} />{examples[index].language}
              </button>
              <CopyButton value={value} />
            </div>
          );
        }
        return (
          <div className="doc-example">
            <div className="doc-example-bar">
              <span>{snippetLanguage(language || '', value)}</span>
              <CopyButton value={value} />
            </div>
            <pre tabIndex={0}>{children}</pre>
          </div>
        );
      },
      blockquote: ({ children }: any) => {
        const textContent = extractText(children).trim();

        let type = 'info';
        let cleanText = textContent;
        if (textContent.startsWith('[!NOTE]') || textContent.startsWith('[!INFO]') || textContent.startsWith('[!TIP]')) {
          type = 'info';
          cleanText = textContent.replace(/^\[!(NOTE|INFO|TIP)\]\s*/i, '');
        } else if (textContent.startsWith('[!WARNING]') || textContent.startsWith('[!IMPORTANT]')) {
          type = 'warning';
          cleanText = textContent.replace(/^\[!(WARNING|IMPORTANT)\]\s*/i, '');
        } else if (textContent.startsWith('[!CAUTION]') || textContent.startsWith('[!DANGER]') || textContent.startsWith('[!FAILURE]')) {
          type = 'danger';
          cleanText = textContent.replace(/^\[!(CAUTION|DANGER|FAILURE)\]\s*/i, '');
        } else if (textContent.startsWith('[!SUCCESS]')) {
          type = 'success';
          cleanText = textContent.replace(/^\[!SUCCESS\]\s*/i, '');
        } else {
          return <blockquote>{children}</blockquote>;
        }

        const callouts = {
          info: { icon: BookOpen, title: docsT('callout_note') },
          warning: { icon: AlertTriangle, title: docsT('callout_warning') },
          danger: { icon: XCircle, title: docsT('callout_danger') },
          success: { icon: CheckCircle2, title: docsT('callout_success') },
        };
        const { icon: Icon, title } = callouts[type as keyof typeof callouts];
        return (
          <aside className="doc-callout" data-kind={type}>
            <strong><Icon size={15} />{title}</strong>
            {cleanText}
          </aside>
        );
      }
    };

    const blocks = parseMarkdownBlocks(processedContent);

    return (
      <article className="docs-content-article" key={docDetail.id}>
        {!hasH1 && docDetail.title && <h1>{currentDocTitle || docDetail.title}</h1>}
        {blocks.map((block, idx) => {
          if (block.type === 'markdown') {
            return (
              <ReactMarkdown key={idx} components={markdownComponents} remarkPlugins={[remarkGfm]} rehypePlugins={[rehypeHighlight]}>
                {block.content}
              </ReactMarkdown>
            );
          }
          if (block.type === 'steps') {
            return (
              <div key={idx} className="docs-steps-container">
                <ReactMarkdown key={idx} components={markdownComponents} remarkPlugins={[remarkGfm]} rehypePlugins={[rehypeHighlight]}>
                  {block.content}
                </ReactMarkdown>
              </div>
            );
          }
          if (block.type === 'cards') {
            const cardItems = parseCards(block.content);
            return (
              <div key={idx} className="doc-link-list">
                {cardItems.map((card, cidx) => {
                  const Icon = cardIcons[card.icon.toLowerCase()] || FileText;
                  return (
                    <a key={cidx} href={card.href} target={card.href.startsWith('http') ? '_blank' : '_self'}
                      rel="noopener noreferrer">
                      <Icon size={16} />
                      <span>{card.title}{card.desc && <small>{card.desc}</small>}</span>
                    </a>
                  );
                })}
              </div>
            );
          }
          if (block.type === 'tabs') {
            const tabItems = parseTabs(block.content);
            return (
              <ExampleTabs
                key={idx}
                items={tabItems}
                markdownComponents={markdownComponents}
              />
            );
          }
          return null;
        })}
        {(prevArticle || nextArticle) && (
          <div className="doc-pagination">
            {prevArticle && (
              <Link to={articleHref(prevArticle.id)} rel="prev">
                <small>← {docsT('prev_doc')}</small>
                {prevArticle.title}
              </Link>
            )}
            {nextArticle && (
              <Link to={articleHref(nextArticle.id)} rel="next">
                <small>{docsT('next_doc')} →</small>
                {nextArticle.title}
              </Link>
            )}
          </div>
        )}
      </article>
    );
  }, [loading, detailLoading, docDetail, processedContent, hasH1, currentDocTitle, treeData, basePath, prevArticle, nextArticle, docsT, navigate, showExamples, examples]);

  const activeIndex = tocList.findIndex(item => item.anchor === activeAnchor);
  const outline = (
    <nav className="doc-outline" aria-label={docsT('client_toc_title')}>
      {tocList.map((item, index) => {
        const x = item.level === 3 ? 20 : 8;
        const from = tocList[index - 1]?.level === 3 ? 20 : 8;
        const selected = index === activeIndex;
        const last = index === tocList.length - 1;
        const segment = index === 0 ? 'M' + x + ' 5' : 'M' + from + ' 0 C' + from + ' 10 ' + x + ' 6 ' + x + ' 16';
        const path = segment + ' V' + (last ? 16 : 32);
        return (
          <button key={index} type="button" title={item.text}
            aria-current={selected ? 'location' : undefined}
            style={{ paddingLeft: x + 13 }}
            onClick={() => {
              setOpenOutlineDrawer(false);
              document.getElementById(item.anchor)?.scrollIntoView({
                behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth',
              });
            }}>
            <svg width="24" height="32" fill="none" aria-hidden>
              <path d={path} stroke="var(--ui-border)" />
              {index <= activeIndex && (
                <path className={selected ? 'doc-toc-draw' : undefined} pathLength={1}
                  d={selected ? segment + ' V16' : path} stroke="var(--ui-accent)" strokeWidth="1.5" />
              )}
              {selected && <circle cx={x} cy={16} r="2.8" fill="var(--ui-accent)" />}
            </svg>
            {item.text}
          </button>
        );
      })}
    </nav>
  );
  const tree = (
    <nav className="doc-tree" aria-label={docsT('doc_outline')}>
      {categories.length > 0 && (
        <div className="doc-tab-list">
          {categories.map(cat => (
            <button key={cat.id} type="button" aria-pressed={activeCategoryId === cat.id}
              onClick={() => handleCategoryChange(cat.id)}>
              {formatPresetCategoryName(cat.name, docsT)}
            </button>
          ))}
        </div>
      )}
      {renderSidebarTree(filteredTree)}
      <div className="doc-related">
        <Link to="/home/models?tab=models">{copy.nav.models}</Link>
        <Link to="/apikeys">{copy.home.steps[0][0]}</Link>
      </div>
    </nav>
  );
  const hasOutline = pluginEnabled && !forbidden && tocList.length > 0;
  const dialogTitle = docsT('doc_outline');
  const searchTitle = docsT('search_placeholder').replace(/\.{3}$/, '');
  const compact = !screens.lg;
  const treeOpen = compact ? openTreeDrawer : !collapsed;

  return (
    <PortalLayout activeKey="docs">
      <div className="ed-wrap doc-reader" data-folded={collapsed} data-outline={hasOutline} data-examples={showExamples}>
        <div className="doc-catalogue">
          <div className="doc-tools">
            <button type="button" className="doc-tool" aria-label={dialogTitle} title={dialogTitle}
              aria-expanded={treeOpen} onClick={toggleTree}>
              <PanelLeft size={17} />{compact && <span>{dialogTitle}</span>}
            </button>
            <button type="button" className="doc-tool doc-find" aria-keyshortcuts="Meta+k Control+k"
              title={searchTitle} aria-label={searchTitle} onClick={launchSearch}>
              <Search size={16} />
              {!compact && !collapsed && <>
                <span>{searchTitle}</span>
                <kbd>{/Mac|iPhone|iPad/.test(navigator.platform) ? '⌘' : 'Ctrl'} K</kbd>
              </>}
            </button>
            {compact && hasOutline && (
              <button type="button" className="doc-tool doc-open-outline" aria-label={docsT('client_toc_title')}
                onClick={() => setOpenOutlineDrawer(true)}>
                <ListTree size={17} /><span>{docsT('client_toc_title')}</span>
              </button>
            )}
            {announcements.length > 0 && (
              <Popover content={announcementContent} trigger="click" placement="bottomLeft" arrow={false}
                open={announcementsDrawerVisible} onOpenChange={setAnnouncementsDrawerVisible}>
                <button className="doc-tool" type="button" aria-label={_t('header.notifications')}>
                  <Badge dot={unreadCount > 0} color="var(--ui-accent)"><Bell size={16} /></Badge>
                </button>
              </Popover>
            )}
          </div>
          {!compact && !collapsed && tree}
        </div>

        <div id="docs-main-content">
          {forbidden || !pluginEnabled ? (
            <div className="doc-state">
              {forbidden ? <AlertTriangle /> : <BookOpen />}
              <h1>{forbidden ? docsT('client_restricted') : docsT('client_plugin_disabled')}</h1>
              <p>{forbidden ? docsT('client_restricted_desc') : docsT('client_plugin_disabled_desc')}</p>
              <Link className="ed-btn-primary" to={isSitePortalPro ? '/home-pro' : consolePath}>
                {docsT('client_back_to_dashboard')}
              </Link>
            </div>
          ) : (
            <>
              <div className="doc-byline">
                <span>{breadcrumbs.slice(0, -1).join('  /  ') || copy.nav.docs}</span>
                {processedContent && !detailLoading && <CopyButton key={selectedDocId} value={processedContent} markdown />}
                {hasOutline && !compact && !screens.xl && (
                  <button type="button" className="doc-tool" aria-label={docsT('client_toc_title')}
                    title={docsT('client_toc_title')} onClick={() => setOpenOutlineDrawer(true)}>
                    <ListTree size={17} />
                  </button>
                )}
              </div>
              {article}
            </>
          )}
        </div>

        {screens.xl && (hasOutline || showExamples) && (
          <aside className="doc-toc">
            {hasOutline && <><h2>{docsT('client_toc_title')}</h2>{outline}</>}
            {showExamples && (
              <section id="doc-sample" tabIndex={-1} aria-label={docsT('preset_slugs.examples')}>
                <div className="doc-example">
                  <div className="doc-example-bar">
                    {examples.length > 1 ? (
                      <select aria-label={docsT('preset_slugs.examples')} value={examples.indexOf(example)}
                        onChange={event => setExampleIndex(Number(event.target.value))}>
                        {examples.map((item, i) => (
                          <option key={item.line} value={i}>{i + 1}. {item.language}{item.heading && ' · ' + item.heading}</option>
                        ))}
                      </select>
                    ) : <span>{example.language}{example.heading && ' · ' + example.heading}</span>}
                    <CopyButton key={selectedDocId + ':' + example.line} value={example.code} />
                  </div>
                  <ReactMarkdown key={example.line} rehypePlugins={[rehypeHighlight]}
                    components={{ pre: ({ children }) => <pre tabIndex={0}>{children}</pre> }}>
                    {example.source}
                  </ReactMarkdown>
                </div>
              </section>
            )}
          </aside>
        )}
      </div>

      <Modal className="ed-model-search doc-search" title={searchTitle} open={openSearch}
        onCancel={() => setOpenSearch(false)} destroyOnHidden footer={null} width={560}
        afterOpenChange={open => { if (open) document.getElementById('doc-query')?.focus(); }}>
        <div className="ed-search-input">
          <Search size={18} />
          <input id="doc-query" role="combobox" aria-label={searchTitle} aria-expanded={openSearch}
            aria-controls="doc-options" aria-activedescendant={flatList.length ? 'doc-option-' + searchFocusIndex : undefined}
            value={searchQuery} placeholder={docsT('client_palette_placeholder')} autoComplete="off"
            onChange={event => {
              document.getElementById('doc-options')?.scrollTo({ top: 0 });
              setSearchFocusIndex(0);
              setSearchQuery(event.target.value);
            }}
            onKeyDown={event => {
              if (event.nativeEvent.isComposing || !flatList.length) return;
              if (event.key === 'Enter' && flatList[searchFocusIndex]) {
                event.preventDefault();
                handleSelectSearchNode(flatList[searchFocusIndex]);
              } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
                event.preventDefault();
                const next = (searchFocusIndex + (event.key === 'ArrowDown' ? 1 : -1) + flatList.length) % flatList.length;
                setSearchFocusIndex(next);
                document.getElementById('doc-option-' + next)?.scrollIntoView({ block: 'nearest' });
              }
            }} />
        </div>
        <div className="ed-results">
          {!flatList.length && <div role="status" className="ed-search-empty">{docsT('client_palette_no_results')}</div>}
          <div id="doc-options" role="listbox" aria-label={searchTitle}>
            {flatList.map((doc, index) => (
              <button type="button" role="option" id={'doc-option-' + index} key={doc.id}
                aria-selected={searchFocusIndex === index} tabIndex={-1}
                onClick={() => handleSelectSearchNode(doc)}
                onMouseMove={() => setSearchFocusIndex(index)}>
                {doc.is_dir ? <Folder size={16} /> : <FileText size={16} />}
                <span>{doc.title}{doc.route && <small>{doc.route}</small>}</span>
              </button>
            ))}
          </div>
        </div>
      </Modal>

      <Drawer title={dialogTitle} placement="left" size={300} open={compact && openTreeDrawer}
        onClose={() => setOpenTreeDrawer(false)}>
        {tree}
      </Drawer>
      <Drawer title={docsT('client_toc_title')} placement="right" size={285} open={openOutlineDrawer}
        onClose={() => setOpenOutlineDrawer(false)}>
        {outline}
      </Drawer>
    </PortalLayout>
  );
};

export default RelayAPI;
