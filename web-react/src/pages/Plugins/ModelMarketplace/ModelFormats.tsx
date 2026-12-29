import { ArrowRight, AudioLines, Cuboid, FileText, Image, Type, Video } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import type { Modality } from './modelModalities';

const icons = { text: Type, image: Image, video: Video, audio: AudioLines, file: FileText, vector: Cuboid };
export const formats = Object.keys(icons) as Modality[];

export function parseFormat(value: string | null) {
  return formats.find(key => key === value) ?? null;
}

export function FormatIcon({ format }: { format: Modality }) {
  const Icon = icons[format];
  return <Icon size={15} strokeWidth={1.7} aria-hidden />;
}

export function ModelFormats({ inputs, outputs, expanded = false }: {
  inputs: Modality[]; outputs: Modality[]; expanded?: boolean;
}) {
  const { t } = useTranslation('model_marketplace');
  if (!inputs.length && !outputs.length) return null;
  const group = (name: 'input' | 'output', values: Modality[]) => {
    if (!values.length) return null;
    const label = t(name) + ' · ' + values.map(f => t('format_' + f)).join(', ');
    return (
      <span className="mp-formats-group" role="img" aria-label={label} title={label}>
        {expanded && <small>{t(name)}</small>}
        {values.map(format => (
          <span key={format}><FormatIcon format={format} />{expanded && t('format_' + format)}</span>
        ))}
      </span>
    );
  };
  return (
    <div className="mp-formats">
      {group('input', inputs)}
      {!!inputs.length && !!outputs.length && <ArrowRight size={14} aria-hidden />}
      {group('output', outputs)}
    </div>
  );
}
