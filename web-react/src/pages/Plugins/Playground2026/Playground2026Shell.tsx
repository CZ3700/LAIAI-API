import React, { useEffect, useMemo, useState } from 'react';
import { useLocation, useNavigate } from 'react-router-dom';
import { Avatar, Badge, ConfigProvider, Input, Popover, Segmented, Tag, Tooltip, theme as antdTheme } from 'antd';
import {
  ApartmentOutlined,
  AppstoreOutlined,
  AudioOutlined,
  BellOutlined,
  BookOutlined,
  BulbOutlined,
  DashboardOutlined,
  DeleteOutlined,
  EditOutlined,
  FolderAddOutlined,
  FolderOpenOutlined,
  FolderOutlined,
  HeartOutlined,
  HomeOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  MessageOutlined,
  PictureOutlined,
  PlusOutlined,
  ShopOutlined,
  ThunderboltOutlined,
  UploadOutlined,
  UserOutlined,
  VideoCameraOutlined,
  WalletOutlined,
} from '@ant-design/icons';
import { useThemeStore } from '../../../store/theme';
import useAuthStore from '../../../store/auth';
import useSettingsStore from '../../../store/settings';
import LaiaiBrandMark from '../../../components/LaiaiBrandMark';
import request from '../../../utils/request';
import { Playground2026Provider, usePlayground2026 } from './context/Playground2026Context';
import { formatBytesMB, pgApi } from './services/pg2026Api';
import { ProviderMark } from './components/StudioPopovers';
import HomeView from './views/HomeView';
import ImagesView from './views/ImagesView';
import VideosView from './views/VideosView';
import AudiosView from './views/AudiosView';
import ChatsView from './views/ChatsView';
import AssetsView from './views/AssetsView';
import ImageEditorView from './views/ImageEditorView';
import VideoEnhanceView from './views/VideoEnhanceView';
import SkillsView from './views/SkillsView';
import WorkflowsListView from './views/WorkflowsListView';
import WorkflowEditorView from './views/WorkflowEditorView';
import './playground2026.css';

const VIDEO_TOOLS = [
  { key: 'reference', label: '参考生视频' },
  { key: 'text2video', label: '文生视频' },
  { key: 'image2video', label: '图生视频' },
  { key: 'first_last_frame', label: '首尾帧生视频' },
  { key: 'edit', label: '编辑视频' },
  { key: 'extend', label: '延长视频' },
];

const ShellInner: React.FC = () => {
  const location = useLocation();
  const navigate = useNavigate();
  const { themeMode, setTheme } = useThemeStore();
  const { user, logout } = useAuthStore();
  const { settings } = useSettingsStore();
  const isLight = themeMode === 'light';
  const siteName = settings?.site?.name || 'LAIAI';

  const {
    albums,
    storageStats,
    prefs,
    navModules,
    refreshAlbums,
    refreshStorageStats,
    bumpAssetsVersion,
    modelsByType,
    setHandoff,
    recordRecentModule,
  } = usePlayground2026();

  const navInfo = (id: string, fallback: string) => {
    const found = navModules.find((m) => (m.id as string) === id);
    return {
      enabled: found ? found.enabled !== false : true,
      title: found?.title?.trim() || fallback,
    };
  };

  const [isMobile, setIsMobile] = useState(() => window.innerWidth <= 768);
  const [collapsed, setCollapsed] = useState(false);
  const [mobileOpen, setMobileOpen] = useState(false);
  const [creatingAlbum, setCreatingAlbum] = useState(false);
  const [newAlbumName, setNewAlbumName] = useState('');
  const [announcements, setAnnouncements] = useState<any[]>([]);
  const [uploadingQuick, setUploadingQuick] = useState(false);
  const fileInputRef = React.useRef<HTMLInputElement>(null);

  useEffect(() => {
    const onResize = () => {
      const m = window.innerWidth <= 768;
      setIsMobile(m);
      if (!m) setMobileOpen(false);
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setMobileOpen(false);
    };
    window.addEventListener('resize', onResize, { passive: true });
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('resize', onResize);
      window.removeEventListener('keydown', onKeyDown);
    };
  }, []);

  useEffect(() => {
    (request.get('/announcements/public') as Promise<any>)
      .then((res) => {
        const list = Array.isArray(res?.data) ? res.data : Array.isArray(res) ? res : [];
        setAnnouncements(list);
      })
      .catch(() => {});
  }, []);

  // Derive active module & breadcrumb from URL pathname without unmounting shell
  const pathname = location.pathname;
  const search = location.search;
  const activeRoute = useMemo(() => {
    const viewParam = new URLSearchParams(search).get('view');
    if (pathname.includes('/playground-2026/video-enhance')) {
      return { key: 'video-enhance', label: navInfo('video_enhance', 'AI Super超画质').title };
    }
    if (pathname.includes('/playground-2026/skills')) {
      return { key: 'skills', label: navInfo('skills', 'Skills 技能').title };
    }
    const wfMatch = pathname.match(/\/playground-2026\/workflows\/(\d+)/);
    if (wfMatch) {
      return { key: 'workflow-editor', workflowId: Number(wfMatch[1]), label: '工作流画布' };
    }
    if (pathname.includes('/playground-2026/workflows')) {
      return { key: 'workflows', label: navInfo('workflow', '工作流').title };
    }
    if (pathname.includes('/playground-2026/images')) {
      if (viewParam === 'edit') {
        return { key: 'image-edit', label: navInfo('image_edit', '图片编辑').title };
      }
      return { key: 'images', label: navInfo('image', '图片').title };
    }
    if (pathname.includes('/playground-2026/videos')) return { key: 'videos', label: navInfo('video', '视频').title };
    if (pathname.includes('/playground-2026/audios')) return { key: 'audios', label: navInfo('audio', '音频').title };
    if (pathname.includes('/playground-2026/chats')) return { key: 'chats', label: navInfo('chat', '聊天').title };
    if (pathname.includes('/playground-2026/assets/works')) return { key: 'works', label: '作品' };
    if (pathname.includes('/playground-2026/assets/favorites')) return { key: 'favorites', label: '收藏夹' };
    const albMatch = pathname.match(/\/playground-2026\/assets\/albums\/(\d+)/);
    if (albMatch) {
      const albId = Number(albMatch[1]);
      const found = albums.find((a) => a.id === albId);
      return { key: `album-${albId}`, albumId: albId, label: found?.name || '分类' };
    }
    if (pathname.includes('/playground-2026/assets/')) return { key: 'assets-all', label: '资产素材库' };
    return { key: 'home', label: navInfo('home', '首页').title };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pathname, search, albums, navModules]);

  useEffect(() => {
    if (['images', 'image-edit', 'videos', 'video-enhance', 'audios', 'chats', 'skills', 'workflows', 'works', 'assets-all'].includes(activeRoute.key)) {
      recordRecentModule(activeRoute.key);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRoute.key]);

  const go = (to: string) => {
    navigate(to);
    if (isMobile) setMobileOpen(false);
  };

  const handleCreateAlbum = async () => {
    const trimmed = newAlbumName.trim();
    if (!trimmed) {
      setCreatingAlbum(false);
      return;
    }
    try {
      const created = await pgApi.createAlbum(trimmed);
      setNewAlbumName('');
      setCreatingAlbum(false);
      await refreshAlbums();
      if (created?.id) go(`/playground-2026/assets/albums/${created.id}`);
    } catch {
      // handled globally
    }
  };

  const handleQuickUpload = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files || []);
    e.target.value = '';
    if (files.length === 0) return;
    setUploadingQuick(true);
    try {
      for (const file of files) {
        await pgApi.uploadFile(file);
      }
      await refreshStorageStats();
      bumpAssetsVersion();
      go('/playground-2026/assets/all');
    } catch {
      // handled
    } finally {
      setUploadingQuick(false);
    }
  };

  const customAlbums = useMemo(() => albums.filter((a) => a.is_system !== 1), [albums]);
  const videoQuickModels = useMemo(() => modelsByType('video').slice(0, 4), [modelsByType]);
  const imageQuickModels = useMemo(() => modelsByType('image').slice(0, 4), [modelsByType]);

  const pctUsed = useMemo(() => {
    const q = storageStats.quota_bytes || 100 * 1024 * 1024;
    return Math.min(100, Math.round((storageStats.used_bytes / q) * 100));
  }, [storageStats]);

  const [userPopOpen, setUserPopOpen] = useState(false);
  const [appsPopOpen, setAppsPopOpen] = useState(false);
  const appLauncherContent = (
    <div className="pg26-theme-scope pg26-apps-pop" data-pg-theme={isLight ? 'light' : 'dark'}>
      <div style={{ fontSize: 12, fontWeight: 600, color: 'var(--pg-text-muted)', marginBottom: 10 }}>推荐功能</div>
      <div className="pg26-app-grid">
        {[
          { key: 'images', label: navInfo('image', '图片').title, icon: <PictureOutlined />, bg: 'linear-gradient(135deg,#2563eb,#06b6d4)', to: '/playground-2026/images' },
          { key: 'videos', label: navInfo('video', '视频').title, icon: <VideoCameraOutlined />, bg: 'linear-gradient(135deg,#7c3aed,#ec4899)', to: '/playground-2026/videos' },
          { key: 'video-enhance', label: 'AI Super', icon: <ThunderboltOutlined />, bg: 'linear-gradient(135deg,#6366f1,#3b82f6)', to: '/playground-2026/video-enhance', badge: 'NEW' },
          { key: 'image-edit', label: navInfo('image_edit', '图片编辑').title, icon: <EditOutlined />, bg: 'linear-gradient(135deg,#0ea5e9,#10b981)', to: '/playground-2026/images?view=edit' },
          { key: 'audios', label: navInfo('audio', '音频').title, icon: <AudioOutlined />, bg: 'linear-gradient(135deg,#f59e0b,#ef4444)', to: '/playground-2026/audios' },
          { key: 'chats', label: navInfo('chat', '聊天').title, icon: <MessageOutlined />, bg: 'linear-gradient(135deg,#10b981,#14b8a6)', to: '/playground-2026/chats' },
          { key: 'skills', label: 'Skills', icon: <BulbOutlined />, bg: 'linear-gradient(135deg,#eab308,#f97316)', to: '/playground-2026/skills' },
          { key: 'workflows', label: navInfo('workflow', '工作流').title, icon: <ApartmentOutlined />, bg: 'linear-gradient(135deg,#8b5cf6,#3b82f6)', to: '/playground-2026/workflows' },
          { key: 'assets-all', label: '资产库', icon: <FolderOpenOutlined />, bg: 'linear-gradient(135deg,#475569,#334155)', to: '/playground-2026/assets/all' },
          { key: 'works', label: '作品', icon: <FolderOutlined />, bg: 'linear-gradient(135deg,#64748b,#475569)', to: '/playground-2026/assets/works' },
          { key: 'models', label: '模型广场', icon: <ShopOutlined />, bg: 'linear-gradient(135deg,#334155,#0f172a)', to: '/home/models' },
          { key: 'docs', label: 'API文档', icon: <BookOutlined />, bg: 'linear-gradient(135deg,#0284c7,#1d4ed8)', to: '/docs/quickstart/doc0003' },
        ].map((item) => (
          <div
            key={item.key}
            className="pg26-app-tile"
            onClick={() => {
              setAppsPopOpen(false);
              go(item.to);
            }}
          >
            <span className="pg26-app-badge" style={{ background: item.bg, color: '#fff', position: 'relative' }}>
              {item.icon}
              {'badge' in item && item.badge && (
                <span style={{ position: 'absolute', top: -5, right: -8, fontSize: 9, fontWeight: 700, padding: '1px 4px', borderRadius: 6, background: '#3b82f6', color: '#fff', lineHeight: '12px' }}>
                  {item.badge}
                </span>
              )}
            </span>
            <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', maxWidth: '100%' }}>
              {item.label}
            </span>
          </div>
        ))}
      </div>
      {(prefs.recent_modules || []).length > 0 && (
        <>
          <div style={{ fontSize: 12, fontWeight: 600, color: 'var(--pg-text-muted)', margin: '12px 0 8px' }}>最近使用</div>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
            {(prefs.recent_modules || []).slice(0, 4).map((mk) => {
              const map: Record<string, { label: string; to: string }> = {
                images: { label: '图片', to: '/playground-2026/images' },
                videos: { label: '视频', to: '/playground-2026/videos' },
                audios: { label: '音频', to: '/playground-2026/audios' },
                chats: { label: '聊天', to: '/playground-2026/chats' },
                skills: { label: 'Skills 技能', to: '/playground-2026/skills' },
                workflows: { label: '工作流', to: '/playground-2026/workflows' },
                works: { label: '作品', to: '/playground-2026/assets/works' },
                'assets-all': { label: '资产素材库', to: '/playground-2026/assets/all' },
              };
              const def = map[mk];
              if (!def) return null;
              return (
                <button
                  key={mk}
                  type="button"
                  className="pg26-chip"
                  style={{ height: 28, fontSize: 12 }}
                  onClick={() => {
                    setAppsPopOpen(false);
                    go(def.to);
                  }}
                >
                  {def.label}
                </button>
              );
            })}
          </div>
        </>
      )}
    </div>
  );

  const userCardContent = (
    <div className="pg26-theme-scope pg26-user-card" data-pg-theme={isLight ? 'light' : 'dark'}>
      <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
        <Avatar size={40} style={{ background: 'linear-gradient(135deg,#2563eb,#06b6d4)', flexShrink: 0, fontWeight: 700 }}>
          {(user?.nickname || user?.username || user?.email || 'U').slice(0, 1).toUpperCase()}
        </Avatar>
        <div style={{ minWidth: 0, flex: 1 }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
            <strong style={{ fontSize: 14.5, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
              {user?.nickname || user?.username || user?.email || '用户'}
            </strong>
            <span style={{ fontSize: 10.5, padding: '1px 6px', borderRadius: 999, background: 'var(--pg-surface)', border: '1px solid var(--pg-border)', color: 'var(--pg-text-secondary)', flexShrink: 0 }}>
              {user?.user_group || '默认用户'}
            </span>
          </div>
          {user?.uid && <div style={{ fontSize: 11.5, color: 'var(--pg-text-muted)', marginTop: 1, fontVariantNumeric: 'tabular-nums' }}>UID {user.uid}</div>}
        </div>
      </div>

      <button
        type="button"
        className="pg26-chip"
        style={{ width: '100%', justifyContent: 'center', height: 34, maxWidth: 'none' }}
        onClick={() => {
          setUserPopOpen(false);
          go('/profile');
        }}
      >
        <UserOutlined /> 我的资料
      </button>

      <div style={{ padding: 10, borderRadius: 12, border: '1px solid var(--pg-border-strong)', background: 'var(--pg-surface)', display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 6 }}>
        <button
          type="button"
          className="pg26-chip"
          style={{ justifyContent: 'center', height: 30, background: 'var(--pg-bg-elev)' }}
          onClick={() => {
            setUserPopOpen(false);
            go('/wallet');
          }}
        >
          <WalletOutlined /> 我的钱包
        </button>
        <button
          type="button"
          className="pg26-chip"
          style={{ justifyContent: 'center', height: 30, background: 'var(--pg-bg-elev)' }}
          onClick={() => {
            setUserPopOpen(false);
            go('/dashboard');
          }}
        >
          <DashboardOutlined /> 控制台
        </button>
      </div>

      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', padding: '4px 6px' }}>
        <span style={{ fontSize: 13, color: 'var(--pg-text-secondary)' }}>外观</span>
        <Segmented
          size="small"
          value={themeMode}
          onChange={(v) => setTheme(v as 'dark' | 'light')}
          options={[
            { label: '深色', value: 'dark' },
            { label: '浅色', value: 'light' },
          ]}
        />
      </div>

      <div style={{ borderTop: '1px solid var(--pg-border)', paddingTop: 6 }}>
        <button
          type="button"
          className="pg26-user-menu-row is-danger"
          onClick={() => {
            setUserPopOpen(false);
            logout();
            navigate('/login');
          }}
        >
          <LogoutOutlined /> 退出登录
        </button>
      </div>
    </div>
  );

  const renderNavItem = (
    key: string,
    label: string,
    icon: React.ReactNode,
    to: string,
    opts?: {
      hoverContent?: React.ReactNode;
      actions?: React.ReactNode;
    },
  ) => {
    const isActive =
      activeRoute.key === key || (key === 'workflows' && activeRoute.key === 'workflow-editor');
    const node = (
      <div
        className={`pg26-nav-item ${isActive ? 'is-active' : ''}`}
        onClick={() => go(to)}
      >
        <span className="pg26-nav-icon">{icon}</span>
        {(!collapsed || isMobile) && <span className="pg26-nav-label">{label}</span>}
        {(!collapsed || isMobile) && opts?.actions && (
          <span className="pg26-nav-actions" onClick={(e) => e.stopPropagation()}>
            {opts.actions}
          </span>
        )}
      </div>
    );
    if (!isMobile && opts?.hoverContent) {
      return (
        <Popover key={key} placement="rightTop" trigger="hover" content={opts.hoverContent} arrow={false} mouseEnterDelay={0.14} classNames={{ root: 'pg26-pop-reset' }}>
          {node}
        </Popover>
      );
    }
    if (!isMobile && collapsed) {
      return (
        <Tooltip key={key} title={label} placement="right">
          {node}
        </Tooltip>
      );
    }
    return <React.Fragment key={key}>{node}</React.Fragment>;
  };

  return (
    <div className="pg26-shell" data-pg-theme={isLight ? 'light' : 'dark'}>
      <input
        ref={fileInputRef}
        type="file"
        multiple
        accept="image/*,video/*,audio/*"
        style={{ display: 'none' }}
        onChange={handleQuickUpload}
      />
      <div
        className={`pg26-drawer-backdrop ${isMobile && mobileOpen ? 'is-open' : ''}`}
        onClick={() => setMobileOpen(false)}
      />

      {/* Left Sidebar */}
      <aside className={`pg26-sidebar ${collapsed && !isMobile ? 'is-collapsed' : ''} ${isMobile && mobileOpen ? 'is-mobile-open' : ''}`}>
        <div className="pg26-brand" onClick={() => go('/home')}>
          <LaiaiBrandMark size={26} />
          {(!collapsed || isMobile) && <span className="pg26-brand-word">{siteName}</span>}
        </div>

        <div className="pg26-nav-scroll">
          {renderNavItem('home', navInfo('home', '首页').title, <HomeOutlined />, '/playground-2026/home')}

          {(!collapsed || isMobile) && <div className="pg26-nav-group-title">AI 创作中心</div>}
          {navInfo('image', '图片').enabled &&
            renderNavItem('images', navInfo('image', '图片').title, <PictureOutlined />, '/playground-2026/images', {
              hoverContent: (
                <div className="pg26-theme-scope pg26-flyout" data-pg-theme={isLight ? 'light' : 'dark'}>
                  <div style={{ fontSize: 16, fontWeight: 600 }}>图片工具</div>
                  <div className="pg26-flyout-grid">
                    <div>
                      <div style={{ fontSize: 11, fontWeight: 600, color: 'var(--pg-text-muted)', marginBottom: 6 }}>功能</div>
                      <div className="pg26-flyout-row" onClick={() => go('/playground-2026/images')}>
                        <span className="pg26-flyout-icon"><PictureOutlined /></span>
                        <div>
                          <div style={{ fontSize: 13.5, fontWeight: 600 }}>生成图片</div>
                          <div style={{ fontSize: 11.5, color: 'var(--pg-text-muted)' }}>文生图、参考图编辑与融合</div>
                        </div>
                      </div>
                      <div className="pg26-flyout-row" onClick={() => go('/playground-2026/images?view=edit')}>
                        <span className="pg26-flyout-icon"><EditOutlined /></span>
                        <div>
                          <div style={{ fontSize: 13.5, fontWeight: 600 }}>编辑图片</div>
                          <div style={{ fontSize: 11.5, color: 'var(--pg-text-muted)' }}>新建画布、标记与局部调整</div>
                        </div>
                      </div>
                    </div>
                    <div>
                      <div style={{ fontSize: 11, fontWeight: 600, color: 'var(--pg-text-muted)', marginBottom: 6 }}>模型</div>
                      {imageQuickModels.length === 0 ? (
                        <div style={{ fontSize: 12, color: 'var(--pg-text-muted)', padding: '10px 8px' }}>暂无图片模型</div>
                      ) : (
                        imageQuickModels.map((m) => (
                          <div
                            key={m.mid}
                            className="pg26-flyout-row"
                            onClick={() => {
                              setHandoff({ modelMid: m.mid });
                              go('/playground-2026/images');
                            }}
                          >
                            <ProviderMark name={m.provider_name} modelId={m.model_id} size={22} />
                            <div style={{ minWidth: 0 }}>
                              <div style={{ fontSize: 13, fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{m.name}</div>
                              <div style={{ fontSize: 11, color: 'var(--pg-text-muted)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{m.model_id}</div>
                            </div>
                          </div>
                        ))
                      )}
                    </div>
                  </div>
                </div>
              ),
            })}
          {navInfo('video', '视频').enabled &&
            renderNavItem('videos', navInfo('video', '视频').title, <VideoCameraOutlined />, '/playground-2026/videos', {
              hoverContent: (
                <div className="pg26-theme-scope pg26-flyout" data-pg-theme={isLight ? 'light' : 'dark'}>
                  <div style={{ fontSize: 16, fontWeight: 600 }}>视频工具</div>
                  <div className="pg26-flyout-grid">
                    <div>
                      <div style={{ fontSize: 11, fontWeight: 600, color: 'var(--pg-text-muted)', marginBottom: 6 }}>功能</div>
                      {VIDEO_TOOLS.map((vt) => (
                        <div
                          key={vt.key}
                          className="pg26-flyout-row"
                          style={{ minHeight: 38, padding: '4px 8px' }}
                          onClick={() => {
                            setHandoff({ videoMode: vt.key });
                            go('/playground-2026/videos');
                          }}
                        >
                          <span className="pg26-flyout-icon" style={{ width: 28, height: 28, borderRadius: 8 }}><VideoCameraOutlined style={{ fontSize: 13 }} /></span>
                          <span style={{ fontSize: 13, fontWeight: 600 }}>{vt.label}</span>
                        </div>
                      ))}
                    </div>
                    <div>
                      <div style={{ fontSize: 11, fontWeight: 600, color: 'var(--pg-text-muted)', marginBottom: 6 }}>模型</div>
                      {videoQuickModels.length === 0 ? (
                        <div style={{ fontSize: 12, color: 'var(--pg-text-muted)', padding: '10px 8px' }}>暂无视频模型</div>
                      ) : (
                        videoQuickModels.map((m) => (
                          <div
                            key={m.mid}
                            className="pg26-flyout-row"
                            onClick={() => {
                              setHandoff({ modelMid: m.mid });
                              go('/playground-2026/videos');
                            }}
                          >
                            <ProviderMark name={m.provider_name} modelId={m.model_id} size={22} />
                            <div style={{ minWidth: 0 }}>
                              <div style={{ fontSize: 13, fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{m.name}</div>
                              <div style={{ fontSize: 11, color: 'var(--pg-text-muted)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{m.model_id}</div>
                            </div>
                          </div>
                        ))
                      )}
                    </div>
                  </div>
                </div>
              ),
            })}
          {navInfo('audio', '音频').enabled &&
            renderNavItem('audios', navInfo('audio', '音频').title, <AudioOutlined />, '/playground-2026/audios')}
          {navInfo('chat', '聊天').enabled &&
            renderNavItem('chats', navInfo('chat', '聊天').title, <MessageOutlined />, '/playground-2026/chats')}
          {navInfo('video_enhance', 'AI Super超画质').enabled &&
            renderNavItem(
              'video-enhance',
              navInfo('video_enhance', 'AI Super超画质').title,
              <ThunderboltOutlined />,
              '/playground-2026/video-enhance',
              {
                actions: (
                  <Tag color="blue" style={{ margin: 0, fontSize: 10, lineHeight: '16px', padding: '0 5px' }}>
                    NEW
                  </Tag>
                ),
              },
            )}

          {(navInfo('image_edit', '图片编辑').enabled || navInfo('skills', 'Skills 技能').enabled || navInfo('workflow', '工作流').enabled) && (
            <>
              {(!collapsed || isMobile) && <div className="pg26-nav-group-title">工作室</div>}
              {navInfo('image_edit', '图片编辑').enabled &&
                renderNavItem('image-edit', navInfo('image_edit', '图片编辑').title, <EditOutlined />, '/playground-2026/images?view=edit')}
              {navInfo('skills', 'Skills 技能').enabled &&
                renderNavItem('skills', navInfo('skills', 'Skills 技能').title, <BulbOutlined />, '/playground-2026/skills')}
              {navInfo('workflow', '工作流').enabled &&
                renderNavItem('workflows', navInfo('workflow', '工作流').title, <ApartmentOutlined />, '/playground-2026/workflows')}
            </>
          )}

          {(!collapsed || isMobile) && <div className="pg26-nav-group-title">资产库</div>}
          {renderNavItem('works', '作品', <FolderOutlined />, '/playground-2026/assets/works')}
          {renderNavItem('assets-all', '资产素材库', <FolderOpenOutlined />, '/playground-2026/assets/all', {
            actions: (
              <>
                <Tooltip title={uploadingQuick ? '上传中...' : '上传文件'}>
                  <button
                    className="pg26-icon-btn-sm"
                    onClick={() => fileInputRef.current?.click()}
                    disabled={uploadingQuick}
                  >
                    <UploadOutlined style={{ fontSize: 12 }} />
                  </button>
                </Tooltip>
                <Tooltip title="新建分类">
                  <button
                    className="pg26-icon-btn-sm"
                    onClick={() => {
                      setCreatingAlbum(true);
                      setNewAlbumName('');
                    }}
                  >
                    <FolderAddOutlined style={{ fontSize: 12 }} />
                  </button>
                </Tooltip>
              </>
            ),
          })}
          {creatingAlbum && (!collapsed || isMobile) && (
            <div style={{ padding: '4px 10px' }}>
              <Input
                size="small"
                autoFocus
                placeholder="分类名称"
                value={newAlbumName}
                onChange={(e) => setNewAlbumName(e.target.value)}
                onPressEnter={handleCreateAlbum}
                onBlur={handleCreateAlbum}
              />
            </div>
          )}
          {renderNavItem('favorites', '收藏夹', <HeartOutlined />, '/playground-2026/assets/favorites')}
          {(!collapsed || isMobile) &&
            customAlbums.map((alb) =>
              renderNavItem(
                `album-${alb.id}`,
                alb.name,
                <PlusOutlined style={{ fontSize: 11, opacity: 0.6 }} />,
                `/playground-2026/assets/albums/${alb.id}`,
                {
                  actions: (
                    <Tooltip title="删除分类">
                      <button
                        className="pg26-icon-btn-sm"
                        onClick={async () => {
                          await pgApi.deleteAlbum(alb.id);
                          await refreshAlbums();
                          if (activeRoute.key === `album-${alb.id}`) go('/playground-2026/assets/all');
                        }}
                      >
                        <DeleteOutlined style={{ fontSize: 11 }} />
                      </button>
                    </Tooltip>
                  ),
                },
              ),
            )}
        </div>

        {/* Bottom Quota Card */}
        {(!collapsed || isMobile) && (
          <div className="pg26-quota-card" onClick={() => go('/playground-2026/assets/all')}>
            <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12, color: 'var(--pg-text-secondary)' }}>
              <span>存储空间</span>
              <span>
                {formatBytesMB(storageStats.used_bytes)} / {formatBytesMB(storageStats.quota_bytes)} MB
              </span>
            </div>
            <div className="pg26-quota-bar">
              <div className="pg26-quota-fill" style={{ width: `${pctUsed}%` }} />
            </div>
          </div>
        )}
      </aside>

      {/* Main Content */}
      <div className="pg26-main">
        <header className="pg26-header">
          <div className="pg26-header-left">
            <Tooltip title={isMobile ? '展开侧栏' : collapsed ? '展开侧栏' : '收起侧栏'}>
              <button
                className="pg26-header-btn"
                onClick={() => (isMobile ? setMobileOpen((v) => !v) : setCollapsed((v) => !v))}
              >
                {isMobile || collapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
              </button>
            </Tooltip>
            <div className="pg26-breadcrumb">
              <span className="pg26-breadcrumb-root">创作中心2026</span>
              <span className="pg26-breadcrumb-sep">/</span>
              <strong>{activeRoute.label}</strong>
            </div>
          </div>

          <div className="pg26-header-right">
            <Popover
              placement="bottomRight"
              trigger="click"
              content={
                <div style={{ width: 280 }}>
                  <div style={{ fontWeight: 600, marginBottom: 8 }}>通知</div>
                  {announcements.length === 0 ? (
                    <div style={{ fontSize: 12.5, opacity: 0.65, padding: '12px 0' }}>
                      平台重要公告及更新内容将在这里展示。
                    </div>
                  ) : (
                    <div style={{ display: 'flex', flexDirection: 'column', gap: 8, maxHeight: 260, overflowY: 'auto' }}>
                      {announcements.slice(0, 6).map((a: any) => (
                        <div key={a.id} style={{ padding: '6px 8px', borderRadius: 8, background: 'rgba(128,128,128,0.08)' }}>
                          <div style={{ fontWeight: 600, fontSize: 13 }}>{a.title}</div>
                          <div style={{ fontSize: 12, opacity: 0.72, marginTop: 2 }}>
                            {String(a.content || '').replace(/<[^>]+>/g, '').slice(0, 90)}
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              }
            >
              <button className="pg26-header-btn" aria-label="通知">
                <Badge count={announcements.length} size="small" offset={[4, -2]}>
                  <BellOutlined style={{ color: 'var(--pg-text-secondary)' }} />
                </Badge>
              </button>
            </Popover>

            <Popover
              open={appsPopOpen}
              onOpenChange={setAppsPopOpen}
              placement="bottomRight"
              trigger="click"
              arrow={false}
              classNames={{ root: 'pg26-pop-reset' }}
              content={appLauncherContent}
            >
              <button type="button" className="pg26-header-btn" aria-label="应用切换">
                <AppstoreOutlined />
              </button>
            </Popover>

            <Popover
              open={userPopOpen}
              onOpenChange={setUserPopOpen}
              placement="bottomRight"
              trigger="click"
              arrow={false}
              classNames={{ root: 'pg26-pop-reset' }}
              content={userCardContent}
            >
              <Avatar
                size={32}
                style={{ background: 'linear-gradient(135deg,#2563eb,#06b6d4)', cursor: 'pointer', flexShrink: 0, fontWeight: 700 }}
              >
                {(user?.nickname || user?.username || user?.email || 'U').slice(0, 1).toUpperCase()}
              </Avatar>
            </Popover>
          </div>
        </header>

        <main className="pg26-workspace">
          {activeRoute.key === 'home' && <HomeView />}
          {activeRoute.key === 'images' && <ImagesView />}
          {activeRoute.key === 'image-edit' && <ImageEditorView />}
          {activeRoute.key === 'videos' && <VideosView />}
          {activeRoute.key === 'video-enhance' && <VideoEnhanceView />}
          {activeRoute.key === 'audios' && <AudiosView />}
          {activeRoute.key === 'chats' && <ChatsView />}
          {activeRoute.key === 'skills' && <SkillsView />}
          {activeRoute.key === 'workflows' && <WorkflowsListView />}
          {activeRoute.key === 'workflow-editor' && activeRoute.workflowId && (
            <WorkflowEditorView workflowId={activeRoute.workflowId} />
          )}
          {activeRoute.key === 'works' && <AssetsView mode="work" />}
          {activeRoute.key === 'assets-all' && <AssetsView mode="upload" />}
          {activeRoute.key === 'favorites' && <AssetsView mode="favorites" />}
          {activeRoute.albumId && <AssetsView mode="album" albumId={activeRoute.albumId} albumName={activeRoute.label} />}
        </main>
      </div>
    </div>
  );
};

const Playground2026Shell: React.FC = () => {
  const { themeMode } = useThemeStore();
  return (
    <ConfigProvider
      theme={{
        algorithm: themeMode === 'light' ? antdTheme.defaultAlgorithm : antdTheme.darkAlgorithm,
        token: {
          colorPrimary: '#3b82f6',
          borderRadius: 10,
        },
      }}
    >
      <Playground2026Provider>
        <ShellInner />
      </Playground2026Provider>
    </ConfigProvider>
  );
};

export default Playground2026Shell;
