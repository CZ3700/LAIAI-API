import React, { useLayoutEffect, useMemo, useRef } from 'react';
import { Image as ImageIcon, Type, Wrench, LayoutGrid, Cuboid, ListOrdered, Mic } from 'lucide-react';

type LogTypeTabOption = {
  value: string;
  label: string;
  icon: React.ReactNode;
};

export function buildLogTypeTabOptions(t: any): LogTypeTabOption[] {
  return [
    { value: '视觉', label: t('logs.type_vision', '视觉'), icon: <ImageIcon size={14} /> },
    { value: '聊天', label: t('logs.type_chat', '文本'), icon: <Type size={14} /> },
    { value: '音频', label: t('logs.type_audio', '音频'), icon: <Mic size={14} /> },
    { value: '向量', label: t('logs.type_embedding', '向量'), icon: <Cuboid size={14} /> },
    { value: '排序', label: t('logs.type_rerank', '排序'), icon: <ListOrdered size={14} /> },
    { value: '其它', label: t('logs.type_other', '其它'), icon: <Wrench size={14} /> },
    { value: '全部', label: t('logs.type_all', '全部'), icon: <LayoutGrid size={14} /> },
  ];
}

function orderWithDefaultFirst(options: LogTypeTabOption[], defaultFirst: string): LogTypeTabOption[] {
  const idx = options.findIndex((o) => o.value === defaultFirst);
  if (idx <= 0) return options;
  return [options[idx], ...options.slice(0, idx), ...options.slice(idx + 1)];
}

type LogTypeTabsProps = {
  value: string;
  onChange: (value: string) => void;
  options: LogTypeTabOption[];
  defaultFirst: string;
};

export function LogTypeTabs({ value, onChange, options, defaultFirst }: LogTypeTabsProps) {
  const ordered = useMemo(() => orderWithDefaultFirst(options, defaultFirst), [options, defaultFirst]);
  const current = useRef<HTMLButtonElement>(null);

  useLayoutEffect(() => {
    const el = current.current;
    const bar = el?.parentElement;
    if (!el || !bar) return;
    // Change only the horizontal position of the strip. A deep link should
    // never move the document or hide the default-view button.
    if (el.offsetLeft < bar.scrollLeft || el.offsetLeft + el.offsetWidth > bar.scrollLeft + bar.clientWidth) {
      bar.scrollLeft = el.offsetLeft - (bar.clientWidth - el.offsetWidth) / 2;
    }
  }, [value, ordered]);

  return (
    <div className="log-types">
      {ordered.map(opt => (
        <button
          key={opt.value}
          ref={value === opt.value ? current : undefined}
          type="button"
          aria-pressed={value === opt.value}
          onClick={() => onChange(opt.value)}
        >
          {opt.icon}
          {opt.label}
        </button>
      ))}
    </div>
  );
}
