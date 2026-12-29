import { useEffect, useMemo, useRef, useState } from 'react';
import { Button, Modal, Spin } from 'antd';
import { useTranslation } from 'react-i18next';
import { coreApi } from '../../../utils/request';
import { scanMappings, RouteChangedError, type MappingReport, type MappingPage } from '../mappingReport';

interface MappingCheckProps {
  channels: { id: number; name: string }[];
  targets: { id: number; name: string }[];
  onEdit: (id: number) => void;
}

export function MappingCheck({ channels, targets, onEdit }: MappingCheckProps) {
  const { t } = useTranslation();
  const active = useRef<AbortController | null>(null);
  const [open, setOpen] = useState(false);
  const [progress, setProgress] = useState(0);
  const [report, setReport] = useState<MappingReport>();
  const [error, setError] = useState('');
  useEffect(() => () => active.current?.abort(), []);

  const check = async () => {
    active.current?.abort();
    const controller = new AbortController();
    active.current = controller;
    const { signal } = controller;
    setOpen(true);
    setError('');
    setReport(undefined);
    setProgress(0);
    try {
      const result = await scanMappings(after => coreApi.get<unknown, MappingPage>(
        '/admin/model-mapping-conflicts', { params: { after, limit: 100 }, signal, handleErrorInline: true },
      ), signal, setProgress);
      if (!signal.aborted) setReport(result);
    } catch (reason) {
      if (!signal.aborted) setError(reason instanceof RouteChangedError ? 'ui_channels.routes_changed' : 'common.fetch_failed');
    }
  };

  const close = () => {
    active.current?.abort();
    setOpen(false);
  };
  const channelNames = useMemo(() => new Map(channels.map(c => [c.id, c.name])), [channels]);
  const targetNames = useMemo(() => new Map(targets.map(p => [p.id, p.name])), [targets]);
  return (
    <>
      <Button type="link" size="small" onClick={check}>{t('ui_channels.check_mapping')}</Button>
      <Modal open={open} onCancel={close} title={t('ui_channels.check_mapping')} width={540} className="channel-dialog"
        footer={[
          <Button key="close" onClick={close}>{t('common.close')}</Button>,
          (error || report) && <Button type="primary" key="retry" onClick={check}>{error ? t('common.try_again') : t('common.refresh')}</Button>,
        ]}>
        <div className="mapping-check">
          {error ? <p role="alert">{t(error)}</p> : (
            <p role="status">
              {!report && <Spin size="small" />}
              {report || progress ? t('ui_channels.scanned_channels', { total: report?.scanned ?? progress }) : t('common.loading')}
            </p>
          )}
          {report && (
            <>
              <p>{report.conflicts.length ? t('ui_channels.mapping_conflicts') : t('ui_channels.no_mapping_conflicts')}</p>
              {report.conflicts.map(({ channel_id, config_id, models }) => (
                <div className="mapping-finding" key={channel_id + '/' + config_id}>
                  <div>
                    <strong>{channelNames.get(channel_id) || '#' + channel_id}</strong>
                    {config_id > 0 && <span> · {targetNames.get(config_id) || '#' + config_id}</span>}
                    <code>{models.join(' · ')}</code>
                  </div>
                  {channelNames.has(channel_id) && (
                    <Button aria-label={t('common.edit') + ' · ' + channelNames.get(channel_id)}
                      onClick={() => { close(); onEdit(channel_id); }}>{t('common.edit')}</Button>
                  )}
                </div>
              ))}
            </>
          )}
        </div>
      </Modal>
    </>
  );
}
