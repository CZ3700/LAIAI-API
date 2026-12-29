import React, { useState, useEffect, useMemo, useRef } from 'react';
import {
  Row, Col, Tree, Input, Button, Switch, InputNumber,
  Form, Space, Empty, message, Popconfirm, Tooltip, Modal, Tag, Spin, Drawer, Grid
} from 'antd';
import {
  PlusOutlined, DeleteOutlined, SaveOutlined, ReloadOutlined,
  FolderOutlined, FileTextOutlined, ArrowUpOutlined, ArrowDownOutlined,
  SettingOutlined, SearchOutlined, FolderAddOutlined, FileAddOutlined, MenuOutlined
} from '@ant-design/icons';
import { MdEditor } from 'md-editor-rt';
import { docOutline } from './docOutline';
import { mergeDocumentTranslations, translateDocument, translationLanguages } from './docTranslation';
import 'md-editor-rt/lib/style.css';
import './DocsApi.css';
import request from '../../../utils/request';
import useAuthStore from '../../../store/auth';
import { isSuperAdminUser } from '../../../utils/roles';
import { LANG_NAME_MAP, resolveContentLang, uiLanguages } from '../../../utils/language';
import { useThemeStore } from '../../../store/theme';
import { useTranslation } from 'react-i18next';

interface DocNode {
  id: number;
  parent_id: number | null;
  title: string;
  is_dir: boolean;
  sort_order: number;
  is_active: boolean;
  slug?: string;
  category_id?: number | null;
  is_preset?: boolean;
  default_expanded?: boolean;
  children: DocNode[];
}

interface DocDetail {
  id: number;
  parent_id: number | null;
  title: string;
  content: string;
  is_dir: number;
  sort_order: number;
  is_active: number;
  created_at: string;
  updated_at: string;
  slug?: string;
  translations?: Record<string, { title: string; content?: string }>;
  category_id?: number | null;
  is_preset?: number;
}

interface DocCategory {
  id: number;
  name: string;
  sort_order: number;
  is_default?: number;
}

interface DocsManagerProps {
  apiPrefix?: string;
}

const DocsManager: React.FC<DocsManagerProps> = ({ apiPrefix = '/plugins/docs-api' }) => {
  const { t, i18n } = useTranslation('docs_api');
  const canUploadImage = useAuthStore(state => isSuperAdminUser(state.user));
  const { themeMode } = useThemeStore();
  const screens = Grid.useBreakpoint();
  const isMobile =
    typeof screens.md === 'boolean'
      ? !screens.md
      : typeof window !== 'undefined' && window.innerWidth < 768;
  const [mobileOutlineOpen, setMobileOutlineOpen] = useState(false);

  const editorRef = useRef<any>(null);

  const [treeData, setTreeData] = useState<DocNode[]>([]);
  const [flatDocs, setFlatDocs] = useState<any[]>([]);
  const [loading, setLoading] = useState(true);
  const [selectedKey, setSelectedKey] = useState<number | null>(null);
  const [editingDoc, setEditingDoc] = useState<DocDetail | null>(null);
  const [activeLang, setActiveLang] = useState('zh');
  const [publishing, setPublishing] = useState(false);
  const translation = useRef<AbortController | null>(null);
  const [translatedCount, setTranslatedCount] = useState<number | null>(null);
  const [translationFailed, setTranslationFailed] = useState(false);
  const translating = translatedCount !== null;
  useEffect(() => {
    setTranslationFailed(false);
    setTranslatedCount(null);
    return () => {
      translation.current?.abort();
      translation.current = null;
    };
  }, [editingDoc?.id, editingDoc?.title, editingDoc?.content, editingDoc?.is_dir]);

  const [searchQuery, setSearchQuery] = useState('');
  const [expandedKeys, setExpandedKeys] = useState<React.Key[]>();
  const [searchExpanded, setSearchExpanded] = useState<React.Key[]>();
  const [detailLoading, setDetailLoading] = useState(false);
  const mobileIndex = isMobile && !editingDoc && !detailLoading;
  const selectReqSeqRef = useRef(0);
  const treeReqSeqRef = useRef(0);

  // 模态框：创建新节点
  const [createModalVisible, setCreateModalVisible] = useState(false);
  const [createForm] = Form.useForm();
  const [createParentId, setCreateParentId] = useState<number | null>(null);
  const [createIsDir, setCreateIsDir] = useState<number>(0);

  // 分类管理
  const isSitePortalPro = false;
  const [categories, setCategories] = useState<DocCategory[]>([]);
  const [activeCategoryId, setActiveCategoryId] = useState<number | null>(null);
  const [categoryModalVisible, setCategoryModalVisible] = useState(false);
  const [categoryForm] = Form.useForm();
  const [editingCategory, setEditingCategory] = useState<DocCategory | null>(null);

  const colors = {
    background: 'var(--ui-panel)',
    foreground: 'var(--ui-ink)',
    card: 'var(--ui-panel)',
    cardMuted: 'var(--ui-canvas)',
    border: 'var(--ui-line)',
    input: 'var(--ui-panel)',
    muted: 'var(--ui-muted)',
    accent: 'var(--ui-tint)',
    primary: 'var(--ui-ink)',
    primaryText: 'var(--ui-panel)',
    ring: 'var(--ui-border)',
  };

  const styleSheet = {
    container: {
      display: 'flex',
      flexDirection: 'column' as const,
      gap: '12px',
      height: isMobile ? 'auto' : 'max(630px, calc(100dvh - 160px))',
      minHeight: isMobile ? 'calc(100dvh - 108px)' : undefined,
      color: colors.foreground,
      fontFamily: '-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif',
    },
    body: {
      display: 'flex',
      gap: 'clamp(12px, 1.7vw, 24px)',
      flex: 1,
      minHeight: 0,
    },
    sidebar: {
      width: isMobile ? '100%' : 'clamp(236px, 23vw, 320px)',
      flexShrink: 0,
      display: 'flex',
      flexDirection: 'column' as const,
      border: `1px solid ${colors.border}`,
      borderRadius: '8px',
      background: colors.card,
      padding: '12px 8px',
      height: isMobile ? 'calc(100dvh - 96px)' : '100%',
    },
    main: {
      flex: 1,
      display: 'flex',
      flexDirection: 'column' as const,
      border: `1px solid ${colors.border}`,
      borderRadius: '8px',
      background: colors.card,
      height: '100%',
      overflow: 'hidden',
    },
    input: {
      height: '36px',
      borderRadius: '6px',
      border: `1px solid ${colors.border}`,
      background: colors.input,
      color: colors.foreground,
      padding: '0 12px',
      fontSize: '14px',
      outline: 'none',
      width: '100%',
      transition: 'border-color 0.2s, box-shadow 0.2s',
    },
    buttonOutline: {
      height: '32px',
      borderRadius: '6px',
      border: `1px solid ${colors.border}`,
      background: 'transparent',
      color: colors.foreground,
      fontSize: '13px',
      fontWeight: 500,
      cursor: 'pointer',
      display: 'inline-flex',
      alignItems: 'center',
      justifyContent: 'center',
      gap: '6px',
      padding: '0 12px',
      transition: 'background 0.2s',
    },
    buttonPrimary: {
      height: '36px',
      borderRadius: '6px',
      background: colors.primary,
      color: colors.primaryText,
      border: 'none',
      fontSize: '14px',
      fontWeight: 500,
      cursor: 'pointer',
      display: 'inline-flex',
      alignItems: 'center',
      justifyContent: 'center',
      gap: '8px',
      padding: '0 16px',
      boxShadow: '0 1px 2px rgba(0,0,0,0.05)',
      transition: 'opacity 0.2s',
    },
    header: {
      display: 'flex',
      alignItems: 'center',
      justifyContent: 'space-between',
      flexWrap: 'wrap' as const,
      gap: isMobile ? '8px' : '12px',
      padding: isMobile ? '10px 12px' : '16px 20px',
      borderBottom: `1px solid ${colors.border}`,
    },
    metaRow: {
      display: 'flex',
      alignItems: 'center',
      gap: isMobile ? '10px' : '16px',
      padding: isMobile ? '10px 12px' : '12px 20px',
      background: colors.cardMuted,
      borderBottom: `1px solid ${colors.border}`,
      flexWrap: 'wrap' as const,
    },
    metaItem: {
      display: 'flex',
      alignItems: 'center',
      gap: '8px',
    },
    label: {
      fontSize: '13px',
      fontWeight: 500,
      color: colors.muted,
    },
    select: {
      height: '32px',
      borderRadius: '6px',
      border: `1px solid ${colors.border}`,
      background: colors.input,
      color: colors.foreground,
      padding: '0 8px',
      fontSize: '13px',
      outline: 'none',
      cursor: 'pointer',
    },
    editorWrapper: {
      flex: 1,
      display: 'flex',
      flexDirection: 'column' as const,
      height: isMobile ? 'auto' : 'calc(100% - 110px)',
      minHeight: isMobile ? '440px' : '220px',
      background: colors.background,
      overflow: 'hidden',
    }
  };

  useEffect(() => {
    fetchDocs();
    if (isSitePortalPro) {
      fetchCategories();
    }
  }, []);

  const dedupeCategories = (list: DocCategory[]) => {
    const seen = new Set<string>();
    return [...list]
      .sort((a, b) => a.id - b.id)
      .filter(c => {
        if (seen.has(c.name)) return false;
        seen.add(c.name);
        return true;
      })
      .sort((a, b) => a.sort_order - b.sort_order || a.id - b.id);
  };

  const fetchCategories = async () => {
    try {
      const res = await (request.get(`${apiPrefix}/docs/categories`) as any);
      if (res.categories) {
        const cats = dedupeCategories(res.categories);
        setCategories(cats);
        setActiveCategoryId(prev => {
          if (prev !== null && cats.some(c => c.id === prev)) {
            return prev;
          }
          const def = cats.find(c => c.is_default === 1);
          return def?.id ?? cats[0]?.id ?? null;
        });
      }
    } catch (error) {
      console.error(error);
    }
  };

  // 未设置 category_id 的旧文档，归入默认分类（优先 is_default，其次 API 参考）
  const defaultCategoryId = useMemo(() => {
    const def = categories.find(c => c.is_default === 1);
    if (def) return def.id;
    const apiRef = categories.find(c => c.name === 'API 参考' || c.name === 'API参考');
    return apiRef?.id ?? categories[0]?.id ?? null;
  }, [categories]);

  /** 收集某节点的全部子孙 id（用于禁止挂到自身子树） */
  const collectDescendantIds = (rootId: number): Set<number> => {
    const result = new Set<number>();
    const walk = (pid: number) => {
      flatDocs.forEach(d => {
        if (d.parent_id === pid && !result.has(d.id)) {
          result.add(d.id);
          walk(d.id);
        }
      });
    };
    walk(rootId);
    return result;
  };

  /** 解析文档所属分类：自身 category_id → 沿父级向上 → 默认分类 */
  const resolveDocCategoryId = (docId: number | null | undefined): number | null => {
    if (docId == null) return null;
    const visited = new Set<number>();
    let currentId: number | null = docId;
    while (currentId != null && !visited.has(currentId)) {
      visited.add(currentId);
      const doc = flatDocs.find(d => d.id === currentId);
      if (!doc) break;
      if (doc.category_id != null && doc.category_id !== undefined) {
        return doc.category_id;
      }
      currentId = doc.parent_id ?? null;
    }
    return defaultCategoryId;
  };

  /** 切换顶部分类时，若当前选中文档不在该分类下则清空编辑区 */
  const handleAdminCategoryChange = (categoryId: number) => {
    setActiveCategoryId(categoryId);
    if (selectedKey == null) return;
    const selectedCat = resolveDocCategoryId(selectedKey);
    const belongs =
      selectedCat === categoryId ||
      ((selectedCat == null || selectedCat === undefined) && categoryId === defaultCategoryId);
    if (!belongs) {
      selectReqSeqRef.current += 1;
      setSelectedKey(null);
      setEditingDoc(null);
    }
  };

  const [editorMountKey, setEditorMountKey] = useState(0);

  useEffect(() => {
    const nativeFs = () =>
      document.fullscreenElement || (document as Document & { webkitFullscreenElement?: Element }).webkitFullscreenElement;
    const leaveEditorFullscreen = () => {
      if (nativeFs()) return;
      const stuck = document.querySelector('.docs-api-system .md-editor.md-editor-fullscreen');
      if (!stuck) return;
      setEditorMountKey((key) => key + 1);
    };
    const onNativeFullscreenExit = () => {
      if (nativeFs()) return;
      window.setTimeout(leaveEditorFullscreen, 0);
    };
    const onEscape = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || nativeFs()) return;
      if (document.querySelector('.md-editor-modal-mask')) return;
      if (!document.querySelector('.docs-api-system .md-editor.md-editor-fullscreen')) return;
      e.preventDefault();
      leaveEditorFullscreen();
    };
    document.addEventListener('fullscreenchange', onNativeFullscreenExit);
    document.addEventListener('webkitfullscreenchange', onNativeFullscreenExit);
    window.addEventListener('keydown', onEscape, true);
    return () => {
      document.removeEventListener('fullscreenchange', onNativeFullscreenExit);
      document.removeEventListener('webkitfullscreenchange', onNativeFullscreenExit);
      window.removeEventListener('keydown', onEscape, true);
    };
  }, []);

  // 载入或切换文档时，默认开启单独预览模式
  useEffect(() => {
    if (editingDoc?.is_dir === 0 && editingDoc.content.trim()) {
      const timer = setTimeout(() => {
        if (editorRef.current) {
          editorRef.current.togglePreviewOnly(true);
        }
      }, 50);
      return () => clearTimeout(timer);
    }
  }, [editingDoc?.id, editorMountKey]);

  const fetchDocs = async () => {
    const reqSeq = ++treeReqSeqRef.current;
    try {
      setLoading(true);
      const res = await (request.get(`${apiPrefix}/docs`) as any);
      if (reqSeq !== treeReqSeqRef.current) return;
      if (res.tree) {
        setTreeData(res.tree);
        const flat: any[] = [];
        const traverse = (nodes: DocNode[]) => {
          nodes.forEach(n => {
            flat.push({
              id: n.id,
              parent_id: n.parent_id,
              title: n.title,
              is_dir: n.is_dir,
              sort_order: n.sort_order,
              is_active: n.is_active,
              slug: n.slug,
              category_id: n.category_id,
              is_preset: n.is_preset,
              default_expanded: n.default_expanded,
            });
            if (n.children) traverse(n.children);
          });
        };
        traverse(res.tree);
        setFlatDocs(flat);
      }
    } catch (error) {
      console.error(error);
    } finally {
      if (reqSeq === treeReqSeqRef.current) setLoading(false);
    }
  };

  const clearSelection = () => {
    selectReqSeqRef.current += 1;
    setSelectedKey(null);
    setEditingDoc(null);
    setDetailLoading(false);
  };

  const handleSelect = async (keys: any[]) => {
    if (isMobile) setMobileOutlineOpen(false);
    if (keys.length === 0) {
      clearSelection();
      return;
    }
    const docId = Number(keys[0]);
    const reqSeq = ++selectReqSeqRef.current;
    setSelectedKey(docId);
    // 先清空，避免切换时标题/内容残留上一篇
    setEditingDoc(null);
    setActiveLang('zh');
    setDetailLoading(true);
    try {
      const res = await (request.get(`${apiPrefix}/docs/${docId}`) as any);
      // 快速连点时丢弃过期响应，避免旧文档盖住新文档
      if (reqSeq !== selectReqSeqRef.current) return;
      if (res.doc) {
        const doc = res.doc;
        setEditingDoc({
          ...doc,
          category_id:
            doc.category_id != null && doc.category_id !== undefined
              ? doc.category_id
              : (isSitePortalPro ? resolveDocCategoryId(doc.parent_id) : doc.category_id),
        });
      }
    } catch (error) {
      if (reqSeq !== selectReqSeqRef.current) return;
      console.error(error);
    } finally {
      if (reqSeq === selectReqSeqRef.current) {
        setDetailLoading(false);
      }
    }
  };

  const handleSave = async () => {
    if (!editingDoc || publishing || translation.current) return;
    setPublishing(true);
    try {
      const resolvedCategoryId = isSitePortalPro
        ? (editingDoc.category_id ?? resolveDocCategoryId(editingDoc.parent_id) ?? null)
        : (editingDoc.category_id || null);
      const payload: Record<string, unknown> = {
        parent_id: editingDoc.parent_id,
        title: editingDoc.title,
        content: editingDoc.content,
        sort_order: editingDoc.sort_order,
        is_active: editingDoc.is_active,
        slug: editingDoc.slug || '',
        // 顶级节点写入分类；有父级时跟随父级所属分类
        category_id: editingDoc.parent_id ? null : resolvedCategoryId,
      };
      // 仅在已加载到翻译时提交，避免传 {} 触发后端清空 intl
      if (editingDoc.translations) {
        payload.translations = editingDoc.translations;
      }
      await request.put(`${apiPrefix}/docs/${editingDoc.id}`, payload);
      message.success(t('msg_save_success'));
      fetchDocs();
    } catch (error) {
      console.error(error);
    } finally {
      setPublishing(false);
    }
  };

  const handleAiTranslateAll = async () => {
    if (!editingDoc || publishing || translation.current) return;
    if (!editingDoc.title?.trim() && (editingDoc.is_dir || !editingDoc.content?.trim())) {
      message.warning(t('translate_warning'));
      return;
    }

    const controller = new AbortController();
    translation.current = controller;
    setTranslatedCount(0);
    setTranslationFailed(false);
    try {
      const updates = await translateDocument(editingDoc, async (text, lang) => {
        const data = await request.post<unknown, { translated: string }>(
          `${apiPrefix}/docs/translate`, { text, to_lang: lang },
          { signal: controller.signal, handleErrorInline: true },
        );
        return data.translated;
      }, controller.signal, setTranslatedCount);
      if (controller.signal.aborted) return;
      setEditingDoc(current => mergeDocumentTranslations(editingDoc, current, updates));
      message.success(t('translate_success'));
    } catch {
      if (!controller.signal.aborted) setTranslationFailed(true);
    } finally {
      if (translation.current === controller) {
        translation.current = null;
        setTranslatedCount(null);
      }
    }
  };

  const handleDelete = async (id: number) => {
    try {
      await request.delete(`${apiPrefix}/docs/${id}`);
      message.success(t('msg_delete_success'));
      if (selectedKey === id) {
        clearSelection();
      }
      fetchDocs();
    } catch (error) {
      console.error(error);
    }
  };

  const patchDefaultExpanded = (nodes: DocNode[], id: number, value: boolean): DocNode[] =>
    nodes.map(node => ({
      ...node,
      default_expanded: node.id === id ? value : node.default_expanded,
      children: node.children ? patchDefaultExpanded(node.children, id, value) : [],
    }));

  const handleToggleDefaultExpanded = async (id: number, checked: boolean) => {
    let previous: DocNode[] = [];
    setTreeData(current => {
      previous = current;
      return patchDefaultExpanded(current, id, checked);
    });
    setFlatDocs(current =>
      current.map(d => (d.id === id ? { ...d, default_expanded: checked } : d))
    );
    try {
      await request.put(`${apiPrefix}/docs/${id}/default-expanded`, {
        default_expanded: checked ? 1 : 0,
      });
    } catch (error) {
      console.error(error);
      setTreeData(previous);
      setFlatDocs(current =>
        current.map(d => (d.id === id ? { ...d, default_expanded: !checked } : d))
      );
      message.error(t('msg_default_expanded_failed', '设置默认展开失败'));
    }
  };

  const patchIsActive = (nodes: DocNode[], id: number, value: boolean): DocNode[] =>
    nodes.map(node => ({
      ...node,
      is_active: node.id === id ? value : node.is_active,
      children: node.children ? patchIsActive(node.children, id, value) : [],
    }));

  const handleToggleActive = async (item: DocNode | DocDetail, checked: boolean) => {
    let previous: DocNode[] = [];
    setTreeData(current => {
      previous = current;
      return patchIsActive(current, item.id, checked);
    });
    setFlatDocs(current =>
      current.map(d => (d.id === item.id ? { ...d, is_active: checked } : d))
    );
    setEditingDoc(prev =>
      prev && prev.id === item.id ? { ...prev, is_active: checked ? 1 : 0 } : prev
    );
    try {
      const detailRes = await (request.get(`${apiPrefix}/docs/${item.id}`) as any);
      const detail = detailRes?.doc;
      await request.put(`${apiPrefix}/docs/${item.id}`, {
        parent_id: detail?.parent_id ?? item.parent_id ?? null,
        title: detail?.title ?? item.title,
        content: detail?.content ?? '',
        sort_order: detail?.sort_order ?? item.sort_order ?? 10,
        is_active: checked ? 1 : 0,
        slug: detail?.slug ?? item.slug ?? '',
        category_id: detail?.category_id ?? item.category_id ?? null,
      });
      message.success(t('msg_update_success'));
    } catch (error) {
      console.error(error);
      setTreeData(previous);
      setFlatDocs(current =>
        current.map(d => (d.id === item.id ? { ...d, is_active: !checked } : d))
      );
      setEditingDoc(prev =>
        prev && prev.id === item.id ? { ...prev, is_active: !checked ? 1 : 0 } : prev
      );
    }
  };

  const refreshLibrary = async () => {
    clearSelection();
    setSearchQuery('');
    setExpandedKeys(undefined);
    setTreeData([]);
    setFlatDocs([]);
    await fetchDocs();
    if (isSitePortalPro) await fetchCategories();
  };

  const handleResetInitializeDocs = async () => {
    try {
      setLoading(true);
      await request.post(`${apiPrefix}/docs/import-default`);
      message.success(t('msg_reset_success'));
      await refreshLibrary();
    } catch (error) {
      console.error(error);
    } finally {
      setLoading(false);
    }
  };

  const handleClearAllDocs = async () => {
    try {
      setLoading(true);
      await request.post(`${apiPrefix}/docs/clear-all`);
      message.success(t('clear_success', '已成功清空所有数据'));
      await refreshLibrary();
    } catch (error: any) {
      console.error(error);
    } finally {
      setLoading(false);
    }
  };

  const openCreateModal = (parentId: number | null, isDir: number) => {
    setCreateParentId(parentId);
    setCreateIsDir(isDir);
    createForm.resetFields();
    const inheritedCat = parentId != null
      ? resolveDocCategoryId(parentId)
      : (activeCategoryId || undefined);
    createForm.setFieldsValue({
      is_dir: isDir,
      sort_order: 10,
      is_active: true,
      parent_id: parentId,
      category_id: inheritedCat ?? activeCategoryId ?? undefined,
    });
    setCreateModalVisible(true);
  };

  const handleUploadImg = async (
    files: File[],
    callback: (urls: Array<{ url: string; alt: string; title: string }>) => void,
  ) => {
    const uploaded: Array<{ url: string; alt: string; title: string }> = [];
    for (const file of files) {
      if (!file.type.startsWith('image/')) {
        message.error(t('msg_upload_img_type'));
        continue;
      }
      if (file.size > 5 * 1024 * 1024) {
        message.error(t('msg_upload_img_size'));
        continue;
      }
      const form = new FormData();
      form.append('file', file);
      form.append('slot', 'docs');
      try {
        const res = await request.post<unknown, { file_url?: string }>('/settings/upload', form, {
          skipErrorHandler: true,
        } as any);
        if (!res?.file_url) {
          message.error(t('msg_upload_img_fail'));
          continue;
        }
        const alt = file.name.replace(/\.[^.]+$/, '');
        uploaded.push({ url: res.file_url, alt, title: alt });
      } catch (error: any) {
        const serverMsg = error?.response?.data?.error?.message;
        message.error(serverMsg || t('msg_upload_img_storage'));
      }
    }
    if (uploaded.length > 0) callback(uploaded);
  };

  const handleCreateSubmit = async () => {
    try {
      const values = await createForm.validateFields();
      const parentId = createIsDir === 0
        ? (values.parent_id != null && values.parent_id !== '' ? Number(values.parent_id) : null)
        : createParentId;
      // 未选分类时保持 null，不再静默回落到当前 Tab。有上级目录时跟随该目录。
      const categoryId = parentId
        ? null
        : (values.category_id != null && values.category_id !== ''
          ? Number(values.category_id)
          : null);
      const created = await request.post<unknown, { doc: { id: number } }>(`${apiPrefix}/docs`, {
        parent_id: parentId,
        title: values.title,
        content: values.content || '',
        is_dir: createIsDir,
        sort_order: values.sort_order,
        is_active: values.is_active ? 1 : 0,
        slug: values.slug || '',
        category_id: categoryId,
      });
      message.success(t('msg_add_success'));
      setCreateModalVisible(false);
      void fetchDocs();
      if (isMobile && (!editingDoc || editingDoc.is_dir) && created?.doc?.id) {
        setSearchQuery('');
        void handleSelect([created.doc.id]);
      }
    } catch (error: any) {
      if (error?.errorFields) return;
      console.error(error);
    }
  };

  const onDrop = async (info: any) => {
    const dragId = Number(info.dragNode.key);
    const dropId = Number(info.node.key);
    const dropPos = info.node.pos.split('-');
    const dropPosition = info.dropPosition - Number(dropPos[dropPos.length - 1]);

    const dragNode = flatDocs.find(d => d.id === dragId);
    const dropNode = flatDocs.find(d => d.id === dropId);

    if (!dragNode || !dropNode) return;

    // 禁止拖入自身子孙节点，避免目录环
    const descendants = collectDescendantIds(dragId);
    if (dropId === dragId || descendants.has(dropId)) {
      message.warning(t('msg_drag_cycle'));
      return;
    }

    let nextParentId: number | null = dragNode.parent_id;
    if (dropPosition === 0) {
      if (!dropNode.is_dir) {
        message.warning(t('msg_drag_not_dir'));
        return;
      }
      nextParentId = dropId;
    } else {
      nextParentId = dropNode.parent_id;
    }

    const siblings = flatDocs
      .filter(d => d.parent_id === nextParentId && d.id !== dragId)
      .sort((a, b) => a.sort_order - b.sort_order || a.id - b.id);

    let insertAt = siblings.findIndex(s => s.id === dropId);
    if (insertAt < 0) insertAt = siblings.length;
    if (dropPosition === 0) {
      insertAt = siblings.length;
    } else if (dropPosition > 0) {
      insertAt += 1;
    }

    let nextSortOrder = (insertAt + 1) * 10;
    if (siblings.length > 0) {
      if (insertAt <= 0) {
        nextSortOrder = siblings[0].sort_order - 10;
      } else if (insertAt >= siblings.length) {
        nextSortOrder = siblings[siblings.length - 1].sort_order + 10;
      } else {
        const low = siblings[insertAt - 1].sort_order;
        const high = siblings[insertAt].sort_order;
        nextSortOrder = high - low > 1 ? Math.floor((low + high) / 2) : low + 1;
      }
    }

    try {
      const detailRes = await (request.get(`${apiPrefix}/docs/${dragId}`) as any);
      const detail = detailRes.doc;
      const content = detail?.content || '';
      const slug = detail?.slug || '';
      const nextCategoryId = nextParentId == null
        ? (detail?.category_id ?? dragNode.category_id ?? resolveDocCategoryId(dragId) ?? activeCategoryId ?? null)
        : null;

      await request.put(`${apiPrefix}/docs/${dragId}`, {
        parent_id: nextParentId,
        title: dragNode.title,
        content,
        sort_order: nextSortOrder,
        is_active: dragNode.is_active ? 1 : 0,
        slug,
        category_id: nextCategoryId,
      });

      // 排序间隙不足时，把同级重排为 10/20/30…（仅写 sort_order+原字段）
      if (siblings.length > 0 && insertAt > 0 && insertAt < siblings.length) {
        const low = siblings[insertAt - 1].sort_order;
        const high = siblings[insertAt].sort_order;
        if (high - low <= 1) {
          const ordered = [
            ...siblings.slice(0, insertAt),
            { ...dragNode, id: dragId },
            ...siblings.slice(insertAt),
          ];
          for (let i = 0; i < ordered.length; i++) {
            const node = ordered[i];
            const isDragged = node.id === dragId;
            if (isDragged) {
              await request.put(`${apiPrefix}/docs/${node.id}`, {
                parent_id: nextParentId,
                title: dragNode.title,
                content,
                sort_order: (i + 1) * 10,
                is_active: dragNode.is_active ? 1 : 0,
                slug,
                category_id: nextCategoryId,
              });
              continue;
            }
            const sibDetail = await (request.get(`${apiPrefix}/docs/${node.id}`) as any);
            await request.put(`${apiPrefix}/docs/${node.id}`, {
              parent_id: sibDetail.doc?.parent_id ?? node.parent_id,
              title: node.title,
              content: sibDetail.doc?.content || '',
              sort_order: (i + 1) * 10,
              is_active: node.is_active ? 1 : 0,
              slug: sibDetail.doc?.slug || node.slug || '',
              category_id: sibDetail.doc?.category_id ?? node.category_id ?? null,
            });
          }
        }
      }

      message.success(t('msg_drag_success'));
      if (editingDoc?.id === dragId) {
        setEditingDoc(prev => prev ? {
          ...prev,
          parent_id: nextParentId,
          sort_order: nextSortOrder,
          category_id: nextCategoryId,
        } : prev);
      }
      fetchDocs();
    } catch (error) {
      console.error(error);
    }
  };

  const renderTreeNodes = (data: DocNode[]): any[] => {
    return data
      .map(item => {
        const icon = item.is_dir 
          ? <FolderOutlined style={{ color: colors.muted, fontSize: '16px' }} /> 
          : <FileTextOutlined style={{ color: colors.muted, fontSize: '16px' }} />;

        const titleNode = (
          <div style={{ display: 'flex', alignItems: 'center', gap: '6px', width: '100%', minWidth: 0 }} className="tree-node-row">
            <span style={{ display: 'inline-flex', alignItems: 'center', flexShrink: 0 }}>
              {icon}
            </span>
            <Tag style={{ fontSize: '10px', padding: '0 4px', lineHeight: '16px', margin: 0, borderRadius: '3px', border: 'none', background: item.is_preset ? colors.cardMuted : colors.accent, color: item.is_preset ? colors.muted : 'var(--ui-accent)', flexShrink: 0 }}>
              {item.is_preset ? t('badge_preset') : t('badge_custom')}
            </Tag>
            <span style={{ 
              fontSize: '13.5px',
              textDecoration: item.is_active ? 'none' : 'line-through', 
              opacity: item.is_active ? 1 : 0.4,
              whiteSpace: 'nowrap',
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              flex: 1,
              minWidth: 0,
              color: colors.foreground
            }} title={item.title}>
              {item.title}
              {!isMobile && item.slug && (
                <span style={{ fontSize: '11px', color: colors.muted, marginLeft: '6px', fontStyle: 'italic', fontWeight: 'normal' }}>
                  ({item.slug})
                </span>
              )}
            </span>
            <Tooltip title={t('public_visible', '公开可见')}>
              <span onClick={e => e.stopPropagation()} style={{ display: 'inline-flex', flexShrink: 0 }}>
                <Switch
                  size="small"
                  aria-label={item.title + ' · ' + t('public_visible')}
                  checked={!!item.is_active}
                  onChange={(checked) => { void handleToggleActive(item, checked); }}
                />
              </span>
            </Tooltip>
            <Space size={2} className="tree-actions-btn" onClick={e => e.stopPropagation()}>
              {item.is_dir && (
                <Tooltip title={t('new_subdoc')}>
                  <Button
                    type="text"
                    size="small"
                    icon={<FileAddOutlined style={{ fontSize: '11px', color: colors.muted }} />}
                    aria-label={item.title + ' · ' + t('new_subdoc')}
                    onClick={(e) => { e.stopPropagation(); openCreateModal(item.id, 0); }}
                    style={{ width: '20px', height: '20px', display: 'flex', alignItems: 'center', justifyContent: 'center', borderRadius: '4px' }}
                  />
                </Tooltip>
              )}
              <Popconfirm
                title={t('delete_confirm_title')}
                onConfirm={(e) => { e?.stopPropagation(); handleDelete(item.id); }}
                onCancel={(e) => e?.stopPropagation()}
                okText={t('delete_btn')}
                cancelText={t('cancel_btn')}
              >
                <Button
                  type="text"
                  size="small"
                  icon={<DeleteOutlined style={{ fontSize: '11px', color: '#ef4444' }} />}
                  aria-label={item.title + ' · ' + t('delete_btn')}
                  onClick={(e) => e.stopPropagation()}
                  style={{ width: '20px', height: '20px', display: 'flex', alignItems: 'center', justifyContent: 'center', borderRadius: '4px' }}
                />
              </Popconfirm>
            </Space>
          </div>
        );

        return {
          key: String(item.id),
          title: titleNode,
          children: item.children ? renderTreeNodes(item.children) : [],
        };
      });
  };

  const displayTreeData = useMemo(() => {
    if (!isSitePortalPro || activeCategoryId === null) return treeData;
    return treeData.filter(node =>
      node.category_id === activeCategoryId ||
      ((node.category_id == null || node.category_id === undefined) &&
        activeCategoryId === defaultCategoryId)
    );
  }, [treeData, isSitePortalPro, activeCategoryId, defaultCategoryId]);

  /** 上级目录候选项：排除自身子孙；门户增强下再按当前分类过滤 */
  const parentDirOptions = useMemo(() => {
    if (!editingDoc) return [];
    const blocked = collectDescendantIds(editingDoc.id);
    blocked.add(editingDoc.id);
    let dirs = flatDocs.filter(d => d.is_dir && !blocked.has(d.id));
    if (!isSitePortalPro) return dirs;

    const selectedCat =
      editingDoc.category_id != null && editingDoc.category_id !== undefined
        ? editingDoc.category_id
        : (editingDoc.parent_id != null ? resolveDocCategoryId(editingDoc.parent_id) : defaultCategoryId);

    if (selectedCat == null) return dirs;

    return dirs.filter(d => {
      const cat =
        d.category_id != null && d.category_id !== undefined
          ? d.category_id
          : resolveDocCategoryId(d.parent_id);
      return cat === selectedCat || (cat == null && selectedCat === defaultCategoryId);
    });
  }, [editingDoc, flatDocs, isSitePortalPro, defaultCategoryId, categories]);

  const createDirOptions = useMemo(() => {
    const byId = new Map<number, { title: string; parent_id: number | null }>();
    flatDocs.forEach(doc => {
      byId.set(doc.id, { title: doc.title, parent_id: doc.parent_id ?? null });
    });
    const labelOf = (id: number) => {
      const parts: string[] = [];
      const seen = new Set<number>();
      let current: number | null = id;
      while (current != null && !seen.has(current)) {
        seen.add(current);
        const node = byId.get(current);
        if (!node) break;
        parts.unshift(node.title);
        current = node.parent_id;
      }
      return parts.join(' / ');
    };
    return flatDocs
      .filter(doc => doc.is_dir)
      .map(doc => ({ id: doc.id, label: labelOf(doc.id) }))
      .sort((a, b) => a.label.localeCompare(b.label, 'zh'));
  }, [flatDocs]);

  const outline = useMemo(() => docOutline(displayTreeData, searchQuery), [displayTreeData, searchQuery]);
  const searching = Boolean(searchQuery.trim());
  const formattedTreeData = renderTreeNodes(outline.tree);

  const systemClass = 'docs-api-system';

  const outlinePanelContent = (
    <>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '10px' }}>
        <span style={{ fontSize: '14px', fontWeight: 600, letterSpacing: '-0.01em' }}>{t('doc_outline')}</span>
        {!isSitePortalPro && (
          <Space size={4}>
            <Popconfirm
              title={t('reset_confirm_title')}
              description={t('reset_confirm_desc')}
              onConfirm={handleResetInitializeDocs}
              okText={t('reset_btn')}
              cancelText={t('cancel_btn')}
              okButtonProps={{ danger: true }}
            >
              <Tooltip title={t('reset_tooltip')}>
                <Button
                  type="text"
                  size="small"
                  danger
                  loading={loading}
                  icon={<ReloadOutlined style={{ fontSize: '14px' }} />}
                  aria-label={t('reset_tooltip')}
                />
              </Tooltip>
            </Popconfirm>
            <Popconfirm
              title={t('clear_confirm_title')}
              description={t('clear_confirm_desc')}
              onConfirm={handleClearAllDocs}
              okText={t('delete_btn')}
              cancelText={t('cancel_btn')}
              okButtonProps={{ danger: true }}
            >
              <Tooltip title={t('clear_tooltip')}>
                <Button
                  type="text"
                  size="small"
                  danger
                  loading={loading}
                  icon={<DeleteOutlined style={{ fontSize: '14px' }} />}
                  aria-label={t('clear_tooltip')}
                />
              </Tooltip>
            </Popconfirm>
          </Space>
        )}
      </div>

      <div className="docs-outline-create" style={{ display: 'flex', gap: '8px', marginBottom: '10px' }}>
        <button
          style={{ ...styleSheet.buttonOutline, flex: 1 }}
          onClick={() => openCreateModal(null, 1)}
        >
          <FolderAddOutlined /> {t('new_dir')}
        </button>
        <button
          style={{ ...styleSheet.buttonOutline, flex: 1 }}
          onClick={() => openCreateModal(null, 0)}
        >
          <FileAddOutlined /> {t('new_doc')}
        </button>
      </div>

      <div style={{ position: 'relative', marginBottom: '10px' }}>
        <SearchOutlined style={{ position: 'absolute', left: '10px', top: '11px', color: colors.muted, zIndex: 2 }} />
        <input
          className="shadcn-input"
          type="search"
          aria-label={t('search_placeholder')}
          style={{ ...styleSheet.input, paddingLeft: '30px' }}
          placeholder={t('search_placeholder')}
          value={searchQuery}
          onChange={(e) => { setSearchExpanded(undefined); setSearchQuery(e.target.value); }}
        />
      </div>

      <div className="docs-sidebar-scroll" style={{ flex: 1, overflowY: 'auto' }}>
        {loading && !treeData.length ? (
          <div role="status" style={{ textAlign: 'center', padding: '24px' }}><Spin size="small" /></div>
        ) : formattedTreeData.length === 0 ? (
          <Empty description={t(searching ? 'client_palette_no_results' : 'no_docs')} image={Empty.PRESENTED_IMAGE_SIMPLE} style={{ marginTop: '20px' }} />
        ) : (
          <Tree
            draggable
            blockNode
            selectable
            allowDrop={({ dropNode, dropPosition }) => {
              const target = flatDocs.find(d => d.id === Number(dropNode.key));
              if (dropPosition === 0 && target && !target.is_dir) return false;
              return true;
            }}
            onSelect={handleSelect}
            selectedKeys={selectedKey ? [String(selectedKey)] : []}
            onDrop={onDrop}
            treeData={formattedTreeData}
            expandedKeys={(searching ? searchExpanded : expandedKeys) ?? outline.open}
            onExpand={searching ? setSearchExpanded : setExpandedKeys}
            style={{ background: 'transparent', color: colors.foreground }}
          />
        )}
      </div>
    </>
  );

  return (
    <div style={styleSheet.container} className={systemClass}>

      {/* 二级分类：紧挨插件 Tab 下方，不放在左侧大纲内 */}
      {isSitePortalPro && (
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '12px' }}>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px', flex: 1, minWidth: 0 }}>
            {categories.map(c => (
              <button
                key={c.id}
                type="button"
                onClick={() => handleAdminCategoryChange(c.id)}
                style={{
                  border: `1px solid ${activeCategoryId === c.id ? colors.primary : colors.border}`,
                  background: activeCategoryId === c.id ? colors.primary : 'transparent',
                  color: activeCategoryId === c.id ? colors.primaryText : colors.muted,
                  borderRadius: '6px',
                  padding: '4px 12px',
                  fontSize: '13px',
                  cursor: 'pointer',
                  lineHeight: '22px',
                }}
              >
                {c.name}
              </button>
            ))}
          </div>
          <Space size={4}>
            <Popconfirm
              title={t('reset_confirm_title')}
              description={t('reset_confirm_desc')}
              onConfirm={handleResetInitializeDocs}
              okText={t('reset_btn')}
              cancelText={t('cancel_btn')}
              okButtonProps={{ danger: true }}
            >
              <Tooltip title={t('reset_tooltip')}>
                <Button
                  type="text"
                  size="small"
                  danger
                  loading={loading}
                  icon={<ReloadOutlined style={{ fontSize: '14px' }} />}
                  aria-label={t('reset_tooltip')}
                />
              </Tooltip>
            </Popconfirm>
            <Popconfirm
              title={t('clear_confirm_title')}
              description={t('clear_confirm_desc')}
              onConfirm={handleClearAllDocs}
              okText={t('delete_btn')}
              cancelText={t('cancel_btn')}
              okButtonProps={{ danger: true }}
            >
              <Tooltip title={t('clear_tooltip')}>
                <Button
                  type="text"
                  size="small"
                  danger
                  loading={loading}
                  icon={<DeleteOutlined style={{ fontSize: '14px' }} />}
                  aria-label={t('clear_tooltip')}
                />
              </Tooltip>
            </Popconfirm>
            <Tooltip title={t('cat_manage_btn')}>
              <Button
                type="text"
                size="small"
                icon={<SettingOutlined style={{ fontSize: '14px', color: colors.muted }} />}
                onClick={() => setCategoryModalVisible(true)}
                aria-label={t('cat_manage_btn')}
              />
            </Tooltip>
          </Space>
        </div>
      )}

      <div style={styleSheet.body}>
      {isMobile && !mobileIndex ? (
        <Drawer
          rootClassName="docs-api-system"
          aria-label={t('doc_outline')}
          placement="left"
          open={mobileOutlineOpen}
          onClose={() => setMobileOutlineOpen(false)}
          size={320}
          styles={{
            wrapper: { width: 'min(320px, 88vw)' },
            body: { padding: 12, display: 'flex', flexDirection: 'column', height: '100%' },
          }}
        >
          {outlinePanelContent}
        </Drawer>
      ) : (
        <nav style={styleSheet.sidebar} aria-label={t('doc_outline')}>
          {outlinePanelContent}
        </nav>
      )}

      {/* 右侧主编辑工作区 */}
      {!mobileIndex && <div style={styleSheet.main}>
        {detailLoading && !editingDoc ? (
          <div style={{ display: 'flex', flex: 1, alignItems: 'center', justifyContent: 'center', height: '100%' }}>
            <Spin tip={t('loading_doc')} />
          </div>
        ) : editingDoc ? (
          <div key={`doc-workspace-${editingDoc.id}`} style={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
            {/* 工作区 Header */}
            <div className="docs-edit-head" style={styleSheet.header}>
              <div style={{ display: 'flex', alignItems: 'center', gap: '8px', minWidth: 0, flex: 1 }}>
                {isMobile && (
                  <button
                    type="button"
                    style={{ ...styleSheet.buttonOutline, padding: '0 8px', flexShrink: 0 }}
                    onClick={() => setMobileOutlineOpen(true)}
                    aria-label={t('doc_outline')}
                  >
                    <MenuOutlined />
                  </button>
                )}
                {editingDoc.is_dir ? (
                  <FolderOutlined style={{ color: colors.muted, fontSize: '18px' }} />
                ) : (
                  <FileTextOutlined style={{ color: colors.muted, fontSize: '18px' }} />
                )}
                <Tag style={{ fontSize: '11px', lineHeight: '18px', margin: 0, borderRadius: '4px', border: 'none', background: editingDoc.is_preset ? colors.cardMuted : colors.accent, color: editingDoc.is_preset ? colors.muted : 'var(--ui-accent)', flexShrink: 0 }}>
                  {editingDoc.is_preset ? t('badge_preset') : t('badge_custom')}
                </Tag>
                <input
                  key={`doc-title-${editingDoc.id}-${activeLang}`}
                  value={activeLang === 'zh' ? editingDoc.title : (editingDoc.translations?.[activeLang]?.title || '')}
                  onChange={(e) => {
                    const nextTitle = e.target.value;
                    setEditingDoc(prev => {
                      if (!prev) return prev;
                      if (activeLang === 'zh') {
                        return { ...prev, title: nextTitle };
                      }
                      return {
                        ...prev,
                        translations: {
                          ...prev.translations,
                          [activeLang]: {
                            ...prev.translations?.[activeLang],
                            title: nextTitle,
                            content: prev.translations?.[activeLang]?.content || '',
                          }
                        }
                      };
                    });
                  }}
                  style={{
                    border: 'none',
                    background: 'transparent',
                    fontSize: '16px',
                    fontWeight: 600,
                    color: colors.foreground,
                    outline: 'none',
                    width: '100%',
                    maxWidth: '520px',
                  }}
                  placeholder={t('title_placeholder')}
                />
              </div>
              <button 
                style={styleSheet.buttonPrimary} 
                disabled={publishing || translating}
                aria-busy={publishing}
                onClick={handleSave}
              >
                {publishing ? <ReloadOutlined spin /> : <SaveOutlined />} {t('save_publish')}
              </button>
            </div>

            {/* 精简属性行 */}
            <div className="docs-edit-meta" style={styleSheet.metaRow}>
              {/* 文档分类（门户增强）：先选分类，再选该分类下的上级目录 */}
              {isSitePortalPro && (
                <div style={styleSheet.metaItem}>
                  <span style={styleSheet.label}>{t('doc_category')}:</span>
                  <select
                    style={{ ...styleSheet.select, minWidth: '140px' }}
                    value={
                      editingDoc.category_id != null && editingDoc.category_id !== undefined
                        ? editingDoc.category_id
                        : (resolveDocCategoryId(editingDoc.parent_id) ?? '')
                    }
                    onChange={(e) => {
                      const nextCat = e.target.value ? Number(e.target.value) : null;
                      setEditingDoc(prev => {
                        if (!prev) return prev;
                        let nextParent = prev.parent_id;
                        if (nextParent != null) {
                          const parentCat = resolveDocCategoryId(nextParent);
                          if (parentCat !== nextCat) nextParent = null;
                        }
                        return { ...prev, category_id: nextCat, parent_id: nextParent };
                      });
                    }}
                  >
                    <option value="">{t('uncategorized')}</option>
                    {categories.map(c => (
                      <option key={c.id} value={c.id}>{c.name}</option>
                    ))}
                  </select>
                </div>
              )}

              {/* 上级目录：门户增强下仅列出当前分类对应的目录 */}
              <div style={styleSheet.metaItem}>
                <span style={styleSheet.label}>{t('parent_dir')}:</span>
                <select
                  style={{ ...styleSheet.select, minWidth: '180px' }}
                  value={editingDoc.parent_id || ''}
                  onChange={(e) => {
                    const val = e.target.value ? Number(e.target.value) : null;
                    setEditingDoc(prev => {
                      if (!prev) return prev;
                      if (!isSitePortalPro || val == null) {
                        return { ...prev, parent_id: val };
                      }
                      const inheritedCat = resolveDocCategoryId(val);
                      return {
                        ...prev,
                        parent_id: val,
                        category_id: inheritedCat ?? prev.category_id ?? null,
                      };
                    });
                  }}
                >
                  <option value="">
                    {isSitePortalPro ? t('parent_root_current_cat') : t('parent_root')}
                  </option>
                  {parentDirOptions.map(d => (
                    <option key={d.id} value={d.id}>{d.title}</option>
                  ))}
                </select>
              </div>

              {/* 排序权重 */}
              <div style={styleSheet.metaItem}>
                <span style={styleSheet.label}>{t('sort_order')}:</span>
                <InputNumber
                  min={0}
                  size="small"
                  value={editingDoc.sort_order}
                  onChange={(val) => setEditingDoc(prev => prev ? { ...prev, sort_order: val || 0 } : prev)}
                  style={{ width: '70px', borderRadius: '4px', border: `1px solid ${colors.border}`, background: colors.input, color: colors.foreground }}
                />
              </div>

              {/* 路由别名 (slug) */}
              <div style={styleSheet.metaItem}>
                <span style={styleSheet.label}>{t('slug')}:</span>
                <Input
                  size="small"
                  value={editingDoc.slug || ''}
                  onChange={(e) => {
                    const slug = e.target.value;
                    setEditingDoc(prev => prev ? { ...prev, slug } : prev);
                  }}
                  placeholder={t('slug_placeholder')}
                  style={{ width: '130px', borderRadius: '4px', border: `1px solid ${colors.border}`, background: colors.input, color: colors.foreground }}
                />
              </div>

              {/* 启用状态 */}
              <div style={styleSheet.metaItem}>
                <span style={styleSheet.label}>{t('public_visible')}:</span>
                <Switch
                  size="small"
                  checked={editingDoc.is_active === 1}
                  onChange={(checked) => { void handleToggleActive(editingDoc, checked); }}
                />
              </div>
            </div>

            {/* 语言页签选项卡 */}
            <div style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              flexWrap: 'wrap',
              gap: '8px',
              padding: isMobile ? '8px 12px' : '8px 20px',
              borderBottom: `1px solid ${colors.border}`,
              background: colors.card,
            }}>
              <div className="docs-languages">
                {uiLanguages.map(lang => {
                  const isActive = activeLang === lang;
                  return (
                    <button
                      key={lang}
                      aria-pressed={isActive}
                      onClick={() => setActiveLang(lang)}
                      style={{
                        padding: '6px 12px',
                        whiteSpace: 'nowrap',
                        borderRadius: '4px',
                        fontSize: '13px',
                        fontWeight: 500,
                        cursor: 'pointer',
                        border: 'none',
                        background: isActive ? colors.accent : 'transparent',
                        color: isActive ? colors.foreground : colors.muted,
                        transition: 'all 0.2s',
                      }}
                    >
                      {lang === 'zh' ? t('lang_zh_default') : LANG_NAME_MAP[lang]}
                    </button>
                  );
                })}
              </div>

              {translating ? (
                <div className="docs-translation-status">
                  <span role="status">{t('translate_loading')} {translatedCount} / {translationLanguages.length}</span>
                  <Button onClick={() => translation.current?.abort()}>{t('cancel_btn')}</Button>
                </div>
              ) : activeLang === 'zh' && (
                <Button disabled={publishing} onClick={handleAiTranslateAll}>
                  {t('ai_translate_btn')}
                </Button>
              )}
              {translationFailed && <span role="alert" className="docs-translation-error">{t('translate_error')}</span>}
            </div>

            {/* 编辑与预览面板 (集成 md-editor-rt) */}
            {editingDoc.is_dir === 0 ? (
              <div style={styleSheet.editorWrapper}>
                <MdEditor
                  language={resolveContentLang(i18n.language).startsWith('zh') ? 'zh-CN' : 'en-US'}
                  key={`doc-editor-${editingDoc.id}-${activeLang}-${editorMountKey}`}
                  ref={editorRef}
                  modelValue={activeLang === 'zh' ? editingDoc.content : (editingDoc.translations?.[activeLang]?.content || '')}
                  onChange={(val) => {
                    const docId = editingDoc.id;
                    const lang = activeLang;
                    setEditingDoc(prev => {
                      // 切换文档时忽略旧编辑器实例的迟到 onChange，避免标题被上一篇覆盖
                      if (!prev || prev.id !== docId) return prev;
                      if (lang === 'zh') {
                        return { ...prev, content: val };
                      }
                      return {
                        ...prev,
                        translations: {
                          ...prev.translations,
                          [lang]: {
                            ...prev.translations?.[lang],
                            title: prev.translations?.[lang]?.title || '',
                            content: val,
                          }
                        }
                      };
                    });
                  }}
                  theme={themeMode === 'dark' ? 'dark' : 'light'}
                  previewTheme="github"
                  preview={!isMobile}
                  toolbars={[
                    'bold',
                    'underline',
                    'italic',
                    '-',
                    'strikeThrough',
                    'title',
                    'sub',
                    'sup',
                    'quote',
                    'unorderedList',
                    'orderedList',
                    'task',
                    '-',
                    'codeRow',
                    'code',
                    'link',
                    'image',
                    'table',
                    '-',
                    'revoke',
                    'next',
                    '=',
                    'pageFullscreen',
                    'fullscreen',
                    'preview',
                    'previewOnly',
                    'htmlPreview',
                    'catalog'
                  ]}
                  style={{ height: '100%', border: 'none', background: 'transparent' }}
                  placeholder={t('editor_placeholder')}
                  noUploadImg={!canUploadImage}
                  onUploadImg={canUploadImage ? handleUploadImg : undefined}
                />
              </div>
            ) : (
              <div style={{ flex: 1, display: 'flex', flexDirection: 'column', background: colors.background, padding: isMobile ? '16px' : '40px', overflowY: 'auto' }}>
                <div style={{ maxWidth: '600px', margin: '0 auto', width: '100%' }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '12px', marginBottom: '24px', borderBottom: `1px solid ${colors.border}`, paddingBottom: '16px' }}>
                    <FolderOutlined style={{ fontSize: '32px', color: colors.muted }} />
                    <div>
                      <h3 style={{ fontSize: '16px', fontWeight: 600, color: colors.foreground, margin: 0 }}>{t('cat_settings')}</h3>
                      <p style={{ fontSize: '13px', color: colors.muted, margin: '4px 0 0 0' }}>{t('cat_settings_desc')}</p>
                    </div>
                  </div>

                  <div style={{ display: 'flex', flexDirection: 'column', gap: '20px' }}>
                    {/* 分类名称编辑 */}
                    <div>
                      <label style={{ ...styleSheet.label, display: 'block', marginBottom: '8px' }}>{t('cat_name')}</label>
                      <Input
                        value={activeLang === 'zh' ? editingDoc.title : (editingDoc.translations?.[activeLang]?.title || '')}
                        onChange={(e) => {
                          if (activeLang === 'zh') {
                            setEditingDoc({ ...editingDoc, title: e.target.value });
                          } else {
                            setEditingDoc({
                              ...editingDoc,
                              translations: {
                                ...editingDoc.translations,
                                [activeLang]: {
                                  ...editingDoc.translations?.[activeLang],
                                  title: e.target.value,
                                  content: editingDoc.translations?.[activeLang]?.content || '',
                                }
                              }
                            });
                          }
                        }}
                        placeholder={t('form_title_dir_placeholder2')}
                        className="shadcn-input"
                        style={{ height: '36px', borderRadius: '6px', border: `1px solid ${colors.border}`, background: colors.input, color: colors.foreground }}
                      />
                    </div>

                    {/* 路由别名编辑 */}
                    <div>
                      <label style={{ ...styleSheet.label, display: 'block', marginBottom: '8px' }}>{t('form_slug_label')}</label>
                      <Input
                        value={editingDoc.slug || ''}
                        onChange={(e) => setEditingDoc({ ...editingDoc, slug: e.target.value })}
                        placeholder={t('slug_dir_placeholder')}
                        className="shadcn-input"
                        style={{ height: '36px', borderRadius: '6px', border: `1px solid ${colors.border}`, background: colors.input, color: colors.foreground }}
                      />
                      <span style={{ fontSize: '12px', color: colors.muted, display: 'block', marginTop: '6px' }}>
                        {t('slug_dir_desc')}
                      </span>
                    </div>

                    <div style={{ display: 'flex', flexWrap: 'wrap', gap: '16px', marginTop: '12px' }}>
                      <div style={{ flex: 1 }}>
                        <label style={{ ...styleSheet.label, display: 'block', marginBottom: '8px' }}>{t('sort_order')}</label>
                        <InputNumber
                          min={0}
                          value={editingDoc.sort_order}
                          onChange={(val) => setEditingDoc({ ...editingDoc, sort_order: val || 0 })}
                          style={{ width: '100%', borderRadius: '6px', border: `1px solid ${colors.border}`, background: colors.input, color: colors.foreground }}
                        />
                      </div>
                      <div style={{ display: 'flex', flexDirection: 'column', justifyContent: 'center', minWidth: '120px' }}>
                        <label style={{ ...styleSheet.label, display: 'block', marginBottom: '8px' }}>{t('public_visible')}</label>
                        <div style={{ display: 'flex', alignItems: 'center', height: '32px' }}>
                          <Switch
                            checked={editingDoc.is_active === 1}
                            onChange={(checked) => { void handleToggleActive(editingDoc, checked); }}
                          />
                          <span style={{ marginLeft: '8px', fontSize: '13px', color: colors.muted }}>{t('direct_public')}</span>
                        </div>
                      </div>
                      <div style={{ display: 'flex', flexDirection: 'column', justifyContent: 'center', minWidth: '120px' }}>
                        <label style={{ ...styleSheet.label, display: 'block', marginBottom: '8px' }}>{t('default_expanded_tip', '用户端默认展开')}</label>
                        <div style={{ display: 'flex', alignItems: 'center', height: '32px' }}>
                          <Switch
                            checked={!!flatDocs.find(d => d.id === editingDoc.id)?.default_expanded}
                            onChange={(checked) => { void handleToggleDefaultExpanded(editingDoc.id, checked); }}
                          />
                        </div>
                      </div>
                    </div>

                    {/* 提示信息 */}
                    {isMobile ? (
                      <Button icon={<FileAddOutlined />} onClick={() => openCreateModal(editingDoc.id, 0)}>{t('new_subdoc')}</Button>
                    ) : <div style={{ marginTop: '24px', padding: '16px', borderRadius: '8px', background: colors.cardMuted, border: `1px solid ${colors.border}` }}>
                      <h4 style={{ fontSize: '13px', fontWeight: 600, color: colors.foreground, margin: '0 0 6px 0' }}>{t('tips_title')}</h4>
                      <p style={{ fontSize: '12px', color: colors.muted, margin: 0, lineHeight: 1.6 }}>
                        {t('tips_desc')}
                      </p>
                    </div>}
                  </div>
                </div>
              </div>
            )}
          </div>
        ) : (
          <div style={{ display: 'flex', flex: 1, alignItems: 'center', justifyContent: 'center', height: '100%', padding: '40px' }}>
            <Empty
              description={
                <div style={{ color: colors.muted }}>
                  <h3 style={{ fontSize: '16px', fontWeight: 600, color: colors.foreground, margin: 0 }}>{t('system_title')}</h3>
                  <p style={{ fontSize: '13px', margin: '8px 0 0 0' }}>{t('system_desc')}</p>
                </div>
              }
            />
          </div>
        )}
      </div>}
      </div>

      {/* 模态框：新建分类/文档 */}
      <Modal
        title={createIsDir === 1 ? t('create_dir_title') : t('create_doc_title')}
        open={createModalVisible}
        onOk={handleCreateSubmit}
        onCancel={() => setCreateModalVisible(false)}
        okButtonProps={{ style: { background: colors.primary, color: colors.primaryText, border: 'none' } }}
        cancelText={t('cancel')}
        okText={t('create')}
      >
        <Form form={createForm} layout="vertical" style={{ marginTop: '16px' }}>
          <Form.Item
            name="title"
            label={t('form_title')}
            rules={[{ required: true, message: t('form_title_required') }]}
          >
            <Input 
              placeholder={createIsDir === 1 ? t('form_title_dir_placeholder') : t('form_title_doc_placeholder')} 
              className="shadcn-input"
              style={{ height: '36px', borderRadius: '6px' }}
            />
          </Form.Item>
          <Form.Item
            name="slug"
            label={t('form_slug_label')}
            extra={createIsDir === 1 ? t('form_slug_help_dir') : t('form_slug_help_doc')}
            rules={[{ required: true, whitespace: true, message: t('form_slug_required', '请填写路由英文名') }]}
          >
            <Input 
              placeholder={t('form_slug_placeholder')} 
              className="shadcn-input"
              style={{ height: '36px', borderRadius: '6px' }}
            />
          </Form.Item>
          {createIsDir === 0 && (
            <Form.Item
              name="parent_id"
              label={t('parent_dir')}
              extra={t('form_parent_help', '选择后，文章会放在该目录下')}
              getValueProps={(value) => ({ value: value == null || value === '' ? '' : String(value) })}
              getValueFromEvent={(e: React.ChangeEvent<HTMLSelectElement>) => {
                const v = e.target.value;
                return v ? Number(v) : null;
              }}
            >
              <select style={{ ...styleSheet.select, width: '100%', height: '36px' }}>
                <option value="">{t('parent_root')}</option>
                {createDirOptions.map(dir => (
                  <option key={dir.id} value={dir.id}>{dir.label}</option>
                ))}
              </select>
            </Form.Item>
          )}
          {isSitePortalPro && (
            <Form.Item
              name="category_id"
              label={t('doc_category')}
              extra={createParentId ? t('doc_category_inherit_help') : t('doc_category_select_help')}
              getValueFromEvent={(e: React.ChangeEvent<HTMLSelectElement>) => {
                const v = e.target.value;
                return v ? Number(v) : undefined;
              }}
            >
              <select
                style={{ ...styleSheet.select, width: '100%' }}
                disabled={!!createParentId}
              >
                <option value="">{t('uncategorized')}</option>
                {categories.map(c => (
                  <option key={c.id} value={c.id}>{c.name}</option>
                ))}
              </select>
            </Form.Item>
          )}
          <Row gutter={16}>
            <Col span={12}>
              <Form.Item
                name="sort_order"
                label={t('form_sort_order_label')}
                initialValue={10}
              >
                <InputNumber min={0} style={{ width: '100%', borderRadius: '6px' }} />
              </Form.Item>
            </Col>
            <Col span={12}>
              <Form.Item
                name="is_active"
                label={t('form_status_label')}
                valuePropName="checked"
                initialValue={true}
              >
                <Switch />
              </Form.Item>
              <span style={{ fontSize: '13px', color: colors.muted, marginTop: '-8px', display: 'block' }}>
                {t('form_status_help')}
              </span>
            </Col>
          </Row>
        </Form>
      </Modal>

      {/* 模态框：管理分类 (Site Portal Pro) */}
      <Modal
        title={t('cat_modal_title')}
        open={categoryModalVisible}
        onCancel={() => {
          setCategoryModalVisible(false);
          setEditingCategory(null);
          categoryForm.resetFields();
        }}
        footer={null}
        width={500}
      >
        <div style={{ marginBottom: '16px' }}>
          <Form
            form={categoryForm}
            layout="inline"
            onFinish={async (values) => {
              try {
                const payload = {
                  name: values.name,
                  sort_order: Number(values.sort_order ?? 10),
                };
                if (editingCategory) {
                  await request.put(`${apiPrefix}/docs/categories/${editingCategory.id}`, payload);
                  message.success(t('msg_update_success'));
                } else {
                  await request.post(`${apiPrefix}/docs/categories`, payload);
                  message.success(t('msg_create_success'));
                }
                setEditingCategory(null);
                categoryForm.resetFields();
                fetchCategories();
              } catch (e) {
                console.error(e);
              }
            }}
          >
            <Form.Item name="name" rules={[{ required: true, message: t('cat_name_required') }]}>
              <Input placeholder={t('cat_name_placeholder')} style={{ width: '180px' }} />
            </Form.Item>
            <Form.Item name="sort_order" initialValue={10}>
              <InputNumber min={0} placeholder={t('cat_sort_placeholder')} style={{ width: '120px' }} />
            </Form.Item>
            <Form.Item>
              <Button type="primary" htmlType="submit">
                {editingCategory ? t('cat_save_edit') : t('cat_add_new')}
              </Button>
              {editingCategory && (
                <Button type="link" onClick={() => { setEditingCategory(null); categoryForm.resetFields(); }}>{t('cancel')}</Button>
              )}
            </Form.Item>
          </Form>
        </div>
        <div style={{ maxHeight: '300px', overflowY: 'auto' }}>
          {categories.length === 0 ? (
            <Empty description={t('no_categories')} image={Empty.PRESENTED_IMAGE_SIMPLE} />
          ) : (
            <ul style={{ listStyle: 'none', padding: 0, margin: 0 }}>
              {categories.map(c => (
                <li key={c.id} style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', padding: '8px', borderBottom: `1px solid ${colors.border}` }}>
                  <span style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                    {c.name}
                    {c.is_default === 1 && <Tag color="green" style={{ margin: 0 }}>{t('cat_default_badge')}</Tag>}
                    <small style={{ color: colors.muted }}>({t('sort_order')}: {c.sort_order})</small>
                  </span>
                  <Space>
                    {c.is_default !== 1 && (
                      <Button type="link" size="small" onClick={async () => {
                        try {
                          await request.post(`${apiPrefix}/docs/categories/${c.id}/set-default`);
                          message.success(t('msg_set_default_success'));
                          fetchCategories();
                        } catch (e) {
                          console.error(e);
                        }
                      }}>{t('cat_set_default')}</Button>
                    )}
                    <Button type="link" size="small" onClick={() => {
                      setEditingCategory(c);
                      categoryForm.setFieldsValue({ name: c.name, sort_order: c.sort_order });
                    }}>{t('edit_btn')}</Button>
                    <Popconfirm title={t('cat_delete_confirm')} onConfirm={async () => {
                      try {
                        await request.delete(`${apiPrefix}/docs/categories/${c.id}`);
                        message.success(t('msg_delete_success'));
                        fetchCategories();
                      } catch (e) {
                        console.error(e);
                      }
                    }}>
                      <Button type="link" size="small" danger>{t('delete_btn')}</Button>
                    </Popconfirm>
                  </Space>
                </li>
              ))}
            </ul>
          )}
        </div>
      </Modal>
    </div>
  );
};

export default DocsManager;
