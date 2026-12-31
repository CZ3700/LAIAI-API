import { lazy, Suspense, useEffect, useMemo, useState } from 'react';
import { Button, Spin } from 'antd';
import {
  AudioLines, Blocks, BookOpen, Boxes, Clapperboard, Folder, FolderCog, FolderOpen,
  Heart, Image, ImagePlus, MessagesSquare, Palette, PanelsTopLeft, WandSparkles, Workflow,
} from 'lucide-react';
import { Navigate, useLocation } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import DashboardLayout from '../../../layouts/DashboardLayout';
import type { Destination } from '../../../layouts/consoleNavigation';
import { resolveContentLang } from '../../../utils/language';
import { useThemeStore } from '../../../store/theme';
import {
  enabledUserNavModules, resolveNavTitle, studioDestination, userNavModuleDef, type UserNavModuleId,
} from '../components/scheme/userNavModules';
import { Playground2026Provider, usePlayground2026 } from './context/Playground2026Context';
import { modelTool } from './services/mediaPayload';
import { FolderManager, StorageMeter } from './shell/Folders';
import { flushStudioDraft } from './workflows/draftWriter';
import './playground2026.css';

const HomeView = lazy(() => import('./views/HomeView'));
const ImagesView = lazy(() => import('./views/ImagesView'));
const ImageEditorView = lazy(() => import('./views/ImageEditorView'));
const VideosView = lazy(() => import('./views/VideosView'));
const VideoEnhanceView = lazy(() => import('./views/VideoEnhanceView'));
const AudiosView = lazy(() => import('./views/AudiosView'));
const ChatsView = lazy(() => import('./views/ChatsView'));
const SkillsView = lazy(() => import('./views/SkillsView'));
const WorkflowsListView = lazy(() => import('./views/WorkflowsListView'));
const WorkflowEditorView = lazy(() => import('./views/WorkflowEditorView'));
const AssetsView = lazy(() => import('./views/AssetsView'));

const tools = {
  home: Palette, image: Image, video: Clapperboard, video_enhance: WandSparkles,
  audio: AudioLines, chat: MessagesSquare, image_edit: ImagePlus, skills: Blocks, workflow: Workflow,
} satisfies Record<UserNavModuleId, typeof Palette>;

const assets = '/playground-2026/assets/';
const manageFolders = 'studio:folders';
const recentKeys = {
  home: '', image: 'images', video: 'videos', video_enhance: 'video-enhance', audio: 'audios',
  chat: 'chats', image_edit: 'image-edit', skills: 'skills', workflow: 'workflows',
};

function Loading() {
  const { t } = useTranslation('studio');
  return <div className="studio-status" role="status" aria-label={t('shell.loading')}><Spin delay={120} /></div>;
}

function ActiveView({ route }: { route: ReturnType<typeof studioDestination> }) {
  const { albums, albumsState, recordRecentModule } = usePlayground2026();
  const { t } = useTranslation('studio');
  const recent = route.id ? recentKeys[route.id]
    : route.path === assets + 'works' ? 'works' : route.path === assets + 'all' ? 'assets-all' : '';

  useEffect(() => {
    if (recent) recordRecentModule(recent);
  }, [recent, recordRecentModule]);

  switch (route.id) {
    case 'home': return <HomeView />;
    case 'image': return <ImagesView />;
    case 'image_edit': return <ImageEditorView />;
    case 'video': return <VideosView />;
    case 'video_enhance': return <VideoEnhanceView />;
    case 'audio': return <AudiosView />;
    case 'chat': return <ChatsView />;
    case 'skills': return <SkillsView />;
    case 'workflow': return route.workflowId
      ? <WorkflowEditorView key={route.workflowId} workflowId={route.workflowId} />
      : <WorkflowsListView />;
  }
  if (route.albumId) {
    const album = albums.find(item => item.id === route.albumId);
    if (!album && albumsState === 'loading') return <Loading />;
    if (!album && albumsState === 'ready') {
      return (
        <div className="studio-status">
          <p>{t('shell.folderMissing')}</p>
          <Button href={assets + 'all'}>{t('shell.uploads')}</Button>
        </div>
      );
    }
    return <AssetsView key={route.key} mode="album" albumId={route.albumId} albumName={album?.name} />;
  }
  const mode = route.path === assets + 'works' ? 'work' : route.path === assets + 'favorites' ? 'favorites' : 'upload';
  return <AssetsView key={route.key} mode={mode} />;
}

function ShellInner() {
  const { t, i18n } = useTranslation('studio');
  const lang = resolveContentLang(i18n.language);
  const location = useLocation();
  const { themeMode } = useThemeStore();
  const {
    albums, models, navModules, openTool, loadingConfig, configError, catalogUnavailable, reloadConfig,
    prefs, updatePrefs, albumsState, prefsState, skillsState, storageState, pendingState, linkingVideo,
  } = usePlayground2026();
  const [foldersOpen, setFoldersOpen] = useState(false);
  const folders = useMemo(() => albums.filter(album => !album.is_system), [albums]);
  const route = studioDestination(location.pathname, location.search, navModules);
  const ready = !loadingConfig && !configError;
  const modules = useMemo(() => ready ? enabledUserNavModules(navModules).map(mod => {
    const Icon = tools[mod.id];
    return {
      key: userNavModuleDef(mod.id).path, icon: <Icon />, label: resolveNavTitle(mod, t, lang),
    };
  }) : [], [ready, navModules, lang, t]);

  const items = useMemo(() => [
    ...modules,
    {
      key: 'library', label: t('shell.library'), type: 'group' as const,
      children: [
        { key: assets + 'works', icon: <PanelsTopLeft />, label: t('shell.works') },
        { key: assets + 'all', icon: <FolderOpen />, label: t('shell.uploads') },
        { key: assets + 'favorites', icon: <Heart />, label: t('shell.favorites') },
      ],
    },
    {
      key: 'folders', type: 'group' as const, label: t('shell.folders'),
      children: [
        { key: manageFolders, icon: <FolderCog />, label: t('shell.organize') },
        ...folders.map(album => ({ key: assets + 'albums/' + album.id, icon: <Folder />, label: album.name })),
      ],
    },
  ], [folders, modules, t]);

  // Preserve the old quick model switcher in the shared, keyboard-accessible search.
  const targets = useMemo(() => {
    const entries = new Map<string, { item: Destination; path: string; mid: string }>();
    for (const mod of modules) {
      for (const model of models) {
        const tool = modelTool(model);
        if (!tool || userNavModuleDef(tool).path !== mod.key) continue;
        const key = 'studio:model:' + model.mid;
        const Icon = tools[tool];
        const item = {
          key, label: model.name || model.model_id, icon: <Icon />, section: mod.label,
          keywords: [model.model_id, model.provider_name].filter(Boolean).join(' '),
        };
        entries.set(key, { path: mod.key, mid: model.mid, item });
      }
    }
    return entries;
  }, [models, modules]);
  const shortcuts = [
    { key: '/home/models', icon: <Boxes />, label: t('shell.models') },
    { key: '/docs', icon: <BookOpen />, label: t('shell.docs') },
    ...Array.from(targets.values(), entry => entry.item),
  ];
  const onAction = (key: string) => {
    if (key === manageFolders) {
      setFoldersOpen(true);
      return true;
    }
    const model = targets.get(key);
    if (!model) return false;
    openTool(model.path, { modelMid: model.mid });
    return true;
  };
  const failures = [
    [catalogUnavailable ? 'error' : 'ready', t('shell.models')],
    [prefsState, t('shell.prefs')], [albumsState, t('shell.folders')], [skillsState, t('shell.skills')],
    [storageState, t('shell.storage')], [pendingState, t('shell.pending')],
  ].filter(([state]) => state === 'error').map(([, label]) => label);

  const area = (
    <div className="pg26-shell" data-pg-theme={themeMode}>
      {loadingConfig ? <Loading /> : configError ? (
        <div className="studio-status" role="alert">
          <p>{t('shell.configError')}</p>
          <Button type="primary" onClick={reloadConfig}>{t('shell.retry')}</Button>
        </div>
      ) : route.redirect ? (
        <Navigate to={route.redirect + location.hash} replace state={location.state} />
      ) : (
        <>
          {(linkingVideo || failures.length > 0) && (
            <div className="studio-retry" role="status">
              <span>{linkingVideo ? t('media.taskLinkFailed') : [t('shell.partial'), ...failures].join(' · ')}</span>
              {failures.length > 0 && <Button type="link" size="small" onClick={reloadConfig}>{t('shell.retry')}</Button>}
            </div>
          )}
          <div className="pg26-workspace">
            <Suspense fallback={<Loading />}><ActiveView route={route} /></Suspense>
          </div>
        </>
      )}
      {foldersOpen && <FolderManager folders={folders} currentId={route.albumId} close={() => setFoldersOpen(false)} />}
    </div>
  );

  return (
    <DashboardLayout mode="user" workspace={{
      title: t('shell.title'), items, currentKey: route.key, shortcuts, onAction, beforeLeave: flushStudioDraft,
      compact: prefs.sidebar_collapsed, onCompactChange: value => { void updatePrefs({ sidebar_collapsed: value }); },
      footer: <StorageMeter />, children: area,
    }} />
  );
}

export default function Playground2026Shell() {
  return <Playground2026Provider><ShellInner /></Playground2026Provider>;
}
