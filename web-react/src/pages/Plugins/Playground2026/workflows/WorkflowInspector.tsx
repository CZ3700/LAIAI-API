import { useEffect, useRef, useState } from 'react';
import { Button, Input, Popconfirm, Select } from 'antd';
import { DeleteOutlined, DownloadOutlined, PlayCircleOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type WFEdge, type WFNode } from '../services/pg2026Api';
import { mediaError } from '../services/mediaResults';
import { Media } from '../library/Media';
import { DynamicSchemeParams } from '../components/DynamicSchemeParams';
import { videoSettings } from '../services/mediaPayload';
import { availableModels, enhanceModes, modelFor, nodeValues, type Catalog, type StepOutput } from './workflowRuntime';
import { WF_NODE_METAS, connectionOptions } from './workflowGraph';

interface InspectorProps {
  node: WFNode;
  nodes: WFNode[];
  edges: WFEdge[];
  catalog: Catalog;
  disabled: boolean;
  output?: StepOutput;
  error?: string;
  run: () => void;
  edit: (patch: Partial<WFNode>) => void;
  remove: () => void;
  pick: () => void;
  connect: (source: string, port: string, target: string, input: string) => void;
  unlink: (id: string) => void;
}

export function WorkflowInspector({
  node, nodes, edges, catalog, disabled, output, error, run, edit, remove, pick, connect, unlink,
}: InspectorProps) {
  const { t } = useTranslation('studio');
  const { promptOptimizeEnabled, errorMappings } = usePlayground2026();
  const { data, type } = node;
  const meta = WF_NODE_METAS[type];
  const model = modelFor(node, catalog);
  const values = model ? nodeValues(node, model) : {};
  const settings = model && node.type === 'ai_video' ? videoSettings(model, node.data.mode, values) : { model, values };
  const models = availableModels(node, catalog);
  const modes = enhanceModes(catalog.enabled);
  const incoming = edges.filter(e => e.target === node.id);
  const controller = useRef<AbortController | null>(null);
  const [optimizing, setOptimizing] = useState(false);
  const [optimizeError, setOptimizeError] = useState('');
  const locked = disabled || optimizing;
  const patch = (next: Record<string, unknown>) => edit({ data: { ...data, ...next } });
  const showPrompt = type === 'prompt' || (['director', 'ai_image', 'ai_video'].includes(type)
    && !incoming.some(e => e.targetHandle === 'Prompt'));
  const key = type === 'prompt' ? 'text' : 'prompt';
  const mode = type === 'ai_video' || edges.some(e => e.source === node.id && nodes.some(n => n.id === e.target && n.type === 'ai_video'))
    ? 'video' : 'image';
  useEffect(() => () => controller.current?.abort(), []);

  const optimize = async () => {
    const prompt = String(data[key] || '').trim();
    if (!prompt || locked) return;
    const request = new AbortController();
    controller.current = request;
    setOptimizing(true);
    setOptimizeError('');
    try {
      const result = await pgApi.optimizePrompt({ prompt, modality: mode }, request.signal);
      if (!result.optimized_prompt?.trim()) throw new Error();
      if (!request.signal.aborted) patch({ [key]: result.optimized_prompt });
    } catch (failure) {
      if (!request.signal.aborted) setOptimizeError(mediaError(failure, t('library.actionFailed'), errorMappings));
    } finally {
      if (!request.signal.aborted) setOptimizing(false);
    }
  };

  const title = (item: WFNode) => item.label || t('library.' + WF_NODE_METAS[item.type].label);
  const field = (item: WFNode, handle: string) => {
    const name = WF_NODE_METAS[item.type].inputs.find(port => port.id === handle)?.label;
    return title(item) + ' · ' + t('library.' + name);
  };
  const options = connectionOptions(nodes, edges, node).map(({ source, output, input }) => ({
    value: JSON.stringify([source.id, output.id, input.id]),
    label: title(source) + ' · ' + t('library.' + input.label),
  }));

  return (
    <div className="pg26-lib-fields">
      <div className="pg26-lib-actions">
        <Button type="primary" disabled={locked} icon={<PlayCircleOutlined />} onClick={run}>{t('library.runTo')}</Button>
        <Popconfirm title={t('library.deleteNode')} disabled={locked} onConfirm={remove}
          okText={t('library.delete')} cancelText={t('library.cancel')} okButtonProps={{ danger: true }}>
          <Button danger disabled={locked} aria-label={t('library.delete')} icon={<DeleteOutlined />} />
        </Popconfirm>
      </div>
      {error && <div role="alert" className="pg26-lib-error">{error}</div>}
      <label>{t('library.name')}
        <Input disabled={locked} maxLength={120} value={node.label || ''} placeholder={t('library.' + meta.label)}
          onChange={e => edit({ label: e.target.value })} />
      </label>
      {type === 'volc_enhance' && (
        <label>{t('library.mode')}
          <Select value={modes.includes(data.mode) ? data.mode : undefined}
            disabled={locked || !modes.length} onChange={mode => patch({ mode, model_mid: '' })}
            options={modes.map(value => ({ value, label: t('library.' + value) }))} />
        </label>
      )}
      {type === 'ai_video' && (
        <label>{t('library.mode')}
          <Select value={data.mode} disabled={locked} onChange={mode => patch({ mode })}
            options={['text2video', 'image2video', 'reference'].map(value => ({ value, label: t('library.' + value) }))} />
        </label>
      )}
      {!['prompt', 'asset', 'preview'].includes(type) && (
        <label>{t('library.model')}
          <Select value={model?.mid} disabled={locked || !models.length} placeholder={t('library.noModel')}
            showSearch optionFilterProp="label" onChange={model_mid => patch({ model_mid })}
            options={models.map(m => ({ value: m.mid, label: m.name || m.model_id }))} />
        </label>
      )}
      {type === 'director' && (
        <>
          {catalog.enabled('skills') && (
            <label>{t('library.skills')}
              <Select allowClear value={data.skill_id || undefined} disabled={locked}
                onChange={id => patch({ skill_id: id || '' })} placeholder={t('library.instructions')}
                options={catalog.skills.map(skill => ({ value: skill.id, label: skill.name }))} />
            </label>
          )}
          {!data.skill_id && (
            <label>{t('library.instructions')}
              <Input.TextArea disabled={locked} rows={4} value={data.system_prompt || ''}
                onChange={e => patch({ system_prompt: e.target.value })} />
            </label>
          )}
          {data.skill_id && (!catalog.enabled('skills') || !catalog.skills.find(s => s.id === data.skill_id)) && (
            <Button disabled={locked} onClick={() => patch({ skill_id: '' })}>{t('library.clearSkill')}</Button>
          )}
        </>
      )}
      {type === 'asset' && (
        <>
          {data.url && <div className="pg26-lib-stage"><Media type={data.media_type} src={data.url} label={data.name} /></div>}
          {data.name && <span className="pg26-lib-note">{data.name}</span>}
          <Button disabled={locked} onClick={pick}>{t('library.pick')}</Button>
        </>
      )}
      {meta.inputs.length > 0 && (
        <div className="pg26-lib-fields">
          {incoming.map(edge => {
            const source = nodes.find(candidate => candidate.id === edge.source)!;
            return (
              <div className="pg26-lib-edge" key={edge.id}>
                <span>{title(source)} · {field(node, edge.targetHandle)}</span>
                <Button disabled={locked} type="text" icon={<DeleteOutlined />} aria-label={t('library.unlink')}
                  onClick={() => unlink(edge.id)} />
              </div>
            );
          })}
          {!!options.length && (
            <Select<string> value={undefined} placeholder={t('library.connect')} disabled={locked} options={options}
              onChange={value => {
                const [source, port, input] = JSON.parse(value);
                connect(source, port, node.id, input);
              }} />
          )}
        </div>
      )}
      {showPrompt && (
        <div className="pg26-lib-fields">
          <label>{t('library.prompt')}
            <Input.TextArea rows={5} disabled={locked} value={data[key] || ''} onChange={e => patch({ [key]: e.target.value })} />
          </label>
          {promptOptimizeEnabled && (
            <Button type="link" disabled={disabled || !String(data[key] || '').trim()} loading={optimizing} onClick={optimize}>
              {t('library.optimize')}
            </Button>
          )}
          {optimizeError && <span role="alert" className="pg26-lib-error">{optimizeError}</span>}
        </div>
      )}
      {model && (
        <fieldset disabled={locked} className="pg26-lib-params">
          <DynamicSchemeParams key={model.mid} model={model} effectiveParams={settings.model?.params || []}
            values={settings.values} onChange={value => { if (!locked) patch(value); }} />
        </fieldset>
      )}
      {output && (
        <>
          <strong>{t('library.output')}</strong>
          {output.url && output.modality !== 'text' && <div className="pg26-lib-stage"><Media src={output.url} type={output.modality} /></div>}
          {!!output.temporary?.length && <>
            <span className="pg26-lib-note">{t('library.temporary')}</span>
            <div className="pg26-lib-actions">
              {output.temporary.map((url, index) => (
                <Button key={index} href={url} download={'laiai-' + (index + 1) + '.' + url.slice(11, url.indexOf(';'))}
                  icon={<DownloadOutlined />}>{t('library.download')} {index + 1}</Button>
              ))}
            </div>
          </>}
          {output.text && <div className="pg26-lib-prompt">{output.text}</div>}
        </>
      )}
    </div>
  );
}
