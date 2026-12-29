import React, { useEffect, useMemo, useState } from 'react';
import { useLocation, useNavigate } from 'react-router-dom';
import { Avatar, Badge, ConfigProvider, Dropdown, Input, Popover, Radio, Tag, Tooltip, theme as antdTheme, type MenuProps } from 'antd';
import {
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
import HomeView from './views/HomeView';
import ImagesView from './views/ImagesView';
import VideosView from './views/VideosView';
import AudiosView from './views/AudiosView';
import ChatsView from './views/ChatsView';
import AssetsView from './views/AssetsView';
import ImageEditorView from './views/ImageEditorView';
import VideoEnhanceView from './views/VideoEnhanceView';
import SkillsView from './views/SkillsView';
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
    if (['images', 'image-edit', 'videos', 'video-enhance', 'audios', 'chats', 'skills', 'works', 'assets-all'].includes(activeRoute.key)) {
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

  const appLauncherContent = (
    <div style={{ width: 320, padding: 4 }}>
      <div style={{ fontSize: 12, fontWeight: 600, opacity: 0.6, marginBottom: 8 }}>推荐功能</div>
      <div className="pg26-app-grid">
        {[
          { key: 'images', label: navInfo('image', '图片').title, icon: <PictureOutlined />, to: '/playground-2026/images' },
          { key: 'videos', label: navInfo('video', '视频').title, icon: <VideoCameraOutlined />, to: '/playground-2026/videos' },
          { key: 'video-enhance', label: 'AI Super超画质', icon: <ThunderboltOutlined />, to: '/playground-2026/video-enhance', badge: 'NEW' },
          { key: 'image-edit', label: navInfo('image_edit', '图片编辑').title, icon: <EditOutlined />, to: '/playground-2026/images?view=edit' },
          { key: 'audios', label: navInfo('audio', '音频').title, icon: <AudioOutlined />, to: '/playground-2026/audios' },
          { key: 'chats', label: navInfo('chat', '聊天').title, icon: <MessageOutlined />, to: '/playground-2026/chats' },
          { key: 'skills', label: navInfo('skills', 'Skills 技能').title, icon: <BulbOutlined />, to: '/playground-2026/skills' },
          { key: 'assets-all', label: '资产素材库', icon: <FolderOpenOutlined />, to: '/playground-2026/assets/all' },
          { key: 'works', label: '作品', icon: <FolderOutlined />, to: '/playground-2026/assets/works' },
          { key: 'models', label: '模型广场', icon: <ShopOutlined />, to: '/home/models' },
          { key: 'docs', label: 'API 文档', icon: <BookOutlined />, to: '/docs/quickstart/doc0003' },
        ].map((item) => (
          <div key={item.key} className="pg26-app-tile" onClick={() => go(item.to)}>
            <span style={{ fontSize: 18 }}>{item.icon}</span>
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
              {item.label}
              {'badge' in item && item.badge && (
                <Tag color="blue" style={{ margin: 0, fontSize: 9, lineHeight: '14px', padding: '0 4px' }}>
                  {item.badge}
                </Tag>
              )}
            </span>
          </div>
        ))}
      </div>
      {(prefs.recent_modules || []).length > 0 && (
        <>
          <div style={{ fontSize: 12, fontWeight: 600, opacity: 0.6, margin: '12px 0 6px' }}>最近使用</div>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
            {(prefs.recent_modules || []).slice(0, 4).map((mk) => {
              const map: Record<string, { label: string; to: string }> = {
                images: { label: '图片', to: '/playground-2026/images' },
                videos: { label: '视频', to: '/playground-2026/videos' },
                audios: { label: '音频', to: '/playground-2026/audios' },
                chats: { label: '聊天', to: '/playground-2026/chats' },
                works: { label: '作品', to: '/playground-2026/assets/works' },
                'assets-all': { label: '资产素材库', to: '/playground-2026/assets/all' },
              };
              const def = map[mk];
              if (!def) return null;
              return (
                <button key={mk} className="pg26-chip" onClick={() => go(def.to)}>
                  {def.label}
                </button>
              );
            })}
          </div>
        </>
      )}
    </div>
  );

  const userMenuItems: MenuProps['items'] = [
    {
      key: 'header',
      disabled: true,
      label: (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 2, padding: '2px 0' }}>
          <strong style={{ color: 'inherit' }}>{user?.nickname || user?.username || user?.email || '用户'}</strong>
          <span style={{ fontSize: 12, opacity: 0.7 }}>
            {user?.user_group || '默认用户'} {user?.uid ? `· UID ${user.uid}` : ''}
          </span>
        </div>
      ),
    },
    { type: 'divider' },
    { key: 'profile', icon: <UserOutlined />, label: '我的资料', onClick: () => go('/profile') },
    { key: 'wallet', icon: <WalletOutlined />, label: '我的钱包', onClick: () => go('/wallet') },
    {
      key: 'theme',
      label: (
        <div onClick={(e) => e.stopPropagation()} style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <span>外观</span>
          <Radio.Group
            size="small"
            value={themeMode}
            onChange={(e) => setTheme(e.target.value)}
            optionType="button"
            options={[
              { label: '深色', value: 'dark' },
              { label: '浅色', value: 'light' },
            ]}
          />
        </div>
      ),
    },
    { key: 'console', icon: <DashboardOutlined />, label: '控制台', onClick: () => go('/dashboard') },
    { type: 'divider' },
    {
      key: 'logout',
      danger: true,
      icon: <LogoutOutlined />,
      label: '退出登录',
      onClick: () => {
        logout();
        navigate('/login');
      },
    },
  ];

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
    const isActive = activeRoute.key === key;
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
        <Popover key={key} placement="rightTop" trigger="hover" content={opts.hoverContent} arrow={false} mouseEnterDelay={0.18}>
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
                <div style={{ width: 210 }}>
                  <div style={{ fontSize: 11, opacity: 0.6, marginBottom: 6 }}>图片工具</div>
                  <div className="pg26-nav-item" onClick={() => go('/playground-2026/images')}>
                    <PictureOutlined /> <span>生成图片</span>
                  </div>
                  <div className="pg26-nav-item" onClick={() => go('/playground-2026/images?view=edit')}>
                    <EditOutlined /> <span>编辑图片</span>
                  </div>
                  {imageQuickModels.length > 0 && (
                    <>
                      <div style={{ fontSize: 11, opacity: 0.6, margin: '8px 0 4px' }}>快捷模型</div>
                      {imageQuickModels.map((m) => (
                        <div
                          key={m.mid}
                          className="pg26-nav-item"
                          style={{ height: 30, fontSize: 12 }}
                          onClick={() => {
                            setHandoff({ modelMid: m.mid });
                            go('/playground-2026/images');
                          }}
                        >
                          <span className="pg26-nav-label">{m.name}</span>
                        </div>
                      ))}
                    </>
                  )}
                </div>
              ),
            })}
          {navInfo('video', '视频').enabled &&
            renderNavItem('videos', navInfo('video', '视频').title, <VideoCameraOutlined />, '/playground-2026/videos', {
              hoverContent: (
                <div style={{ width: 220 }}>
                  <div style={{ fontSize: 11, opacity: 0.6, marginBottom: 6 }}>视频工具</div>
                  {VIDEO_TOOLS.map((vt) => (
                    <div
                      key={vt.key}
                      className="pg26-nav-item"
                      style={{ height: 30, fontSize: 12.5 }}
                      onClick={() => {
                        setHandoff({ videoMode: vt.key });
                        go('/playground-2026/videos');
                      }}
                    >
                      <span>{vt.label}</span>
                    </div>
                  ))}
                  {videoQuickModels.length > 0 && (
                    <>
                      <div style={{ fontSize: 11, opacity: 0.6, margin: '8px 0 4px' }}>快捷模型</div>
                      {videoQuickModels.map((m) => (
                        <div
                          key={m.mid}
                          className="pg26-nav-item"
                          style={{ height: 30, fontSize: 12 }}
                          onClick={() => {
                            setHandoff({ modelMid: m.mid });
                            go('/playground-2026/videos');
                          }}
                        >
                          <span className="pg26-nav-label">{m.name}</span>
                        </div>
                      ))}
                    </>
                  )}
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

          {(navInfo('image_edit', '图片编辑').enabled || navInfo('skills', 'Skills 技能').enabled) && (
            <>
              {(!collapsed || isMobile) && <div className="pg26-nav-group-title">工作室</div>}
              {navInfo('image_edit', '图片编辑').enabled &&
                renderNavItem('image-edit', navInfo('image_edit', '图片编辑').title, <EditOutlined />, '/playground-2026/images?view=edit')}
              {navInfo('skills', 'Skills 技能').enabled &&
                renderNavItem('skills', navInfo('skills', 'Skills 技能').title, <BulbOutlined />, '/playground-2026/skills')}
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

            <Popover placement="bottomRight" trigger="click" content={appLauncherContent}>
              <button className="pg26-header-btn" aria-label="应用切换">
                <AppstoreOutlined />
              </button>
            </Popover>

            <Dropdown menu={{ items: userMenuItems }} trigger={['click']} placement="bottomRight">
              <Avatar
                size={30}
                style={{ backgroundColor: '#3b82f6', cursor: 'pointer', flexShrink: 0 }}
              >
                {(user?.nickname || user?.username || user?.email || 'U').slice(0, 1).toUpperCase()}
              </Avatar>
            </Dropdown>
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
