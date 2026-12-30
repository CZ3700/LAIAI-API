import { useRef, useState } from 'react';
import { Button, Input, Modal, Popconfirm, Tooltip } from 'antd';
import { Folder, FolderPlus, Pencil, Trash2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { toDisplayLocale } from '../../../../utils/language';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAlbum } from '../services/pg2026Api';

const assets = '/playground-2026/assets/';

export function StorageMeter() {
  const { t, i18n } = useTranslation('studio');
  const { storageStats: stats, storageState, storageConfigured } = usePlayground2026();
  if (!storageConfigured || storageState !== 'ready' || !(stats.quota_bytes > 0)) return null;

  const ratio = Math.min(1, Math.max(0, stats.used_bytes / stats.quota_bytes));
  const format = new Intl.NumberFormat(toDisplayLocale(i18n.language), { maximumFractionDigits: 1 });
  const size = (bytes: number) => {
    if (bytes >= 1024 ** 3) return format.format(bytes / 1024 ** 3) + ' GB';
    return format.format(bytes / 1024 ** 2) + ' MB';
  };
  return (
    <div className="studio-storage">
      <span>{t('shell.storage')}</span>
      <span>{size(stats.used_bytes)} / {size(stats.quota_bytes)}</span>
      <meter aria-label={t('shell.storage')} min={0} max={1} value={ratio} />
    </div>
  );
}

type Props = {
  folders: PGAlbum[];
  currentId?: number;
  close: () => void;
};

export function FolderManager({ folders, currentId, close }: Props) {
  const { t } = useTranslation('studio');
  const navigate = useNavigate();
  const { refreshAlbums, bumpAssetsVersion, getSessionSignal } = usePlayground2026();
  const [editing, setEditing] = useState<PGAlbum>();
  const [name, setName] = useState('');
  const [error, setError] = useState(false);
  const [busy, setBusy] = useState(false);
  const input = useRef<React.ComponentRef<typeof Input>>(null);
  const inFlight = useRef(false);

  function edit(folder?: PGAlbum) {
    setEditing(folder);
    setName(folder?.name ?? '');
    setError(false);
    input.current?.focus({ cursor: 'all' });
  }

  async function save(remove?: PGAlbum) {
    const clean = name.trim();
    if (inFlight.current || (!remove && !clean)) return;
    const signal = getSessionSignal();
    inFlight.current = true;
    setBusy(true);
    setError(false);
    try {
      let target: string | undefined;
      if (remove) {
        await pgApi.deleteAlbum(remove.id);
        if (remove.id === currentId) target = assets + 'all';
      } else if (editing) {
        await pgApi.patchAlbum(editing.id, { name: clean });
      } else {
        const album = await pgApi.createAlbum(clean);
        if (!album?.id) throw new Error();
        target = assets + 'albums/' + album.id;
      }
      if (signal.aborted) return;
      if (!remove || remove.id === editing?.id) edit();
      if (remove) bumpAssetsVersion();
      if (target && remove) navigate(target, { replace: true });
      await refreshAlbums();
      if (signal.aborted) return;
      if (target) {
        close();
        if (!remove) navigate(target);
      }
    } catch {
      if (!signal.aborted) setError(true);
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }

  return (
    <Modal
      open width={460} title={t('shell.organize')} footer={null}
      onCancel={close} closable={!busy} keyboard={!busy} mask={{ closable: !busy }}
      afterOpenChange={open => { if (open) input.current?.focus(); }}
    >
      <form className="studio-folder-form" onSubmit={event => { event.preventDefault(); void save(); }}>
        <Input
          ref={input} value={name} disabled={busy} allowClear maxLength={100}
          onChange={event => setName(event.target.value)}
          aria-label={t('shell.folderName')} placeholder={t('shell.folderName')}
        />
        {editing && <Button disabled={busy} onClick={() => edit()}>{t('shell.cancel')}</Button>}
        <Button htmlType="submit" type="primary" disabled={busy || !name.trim() || editing?.name === name.trim()}
          icon={editing ? undefined : <FolderPlus size={16} />}>
          {editing ? t('shell.save') : t('shell.newFolder')}
        </Button>
      </form>
      {error && <div role="alert" className="studio-inline-error">{t('shell.error')}</div>}
      {folders.length > 0 && (
        <ul className="studio-folder-list" aria-busy={busy}>
          {folders.map(folder => (
            <li key={folder.id}>
              <Folder size={16} />
              <span title={folder.name}>{folder.name}</span>
              <small>{folder.item_count}</small>
              <Tooltip title={t('shell.rename')}>
                <Button type="text" disabled={busy} icon={<Pencil size={15} />}
                  aria-label={t('shell.rename') + ' · ' + folder.name} onClick={() => edit(folder)} />
              </Tooltip>
              <Popconfirm title={t('shell.removeFolder', { name: folder.name })}
                okText={t('shell.delete')} okButtonProps={{ danger: true }} cancelText={t('shell.cancel')}
                onConfirm={() => save(folder)} placement="topRight">
                <Button type="text" disabled={busy} icon={<Trash2 size={15} />}
                  aria-label={t('shell.delete') + ' · ' + folder.name} />
              </Popconfirm>
            </li>
          ))}
        </ul>
      )}
    </Modal>
  );
}
