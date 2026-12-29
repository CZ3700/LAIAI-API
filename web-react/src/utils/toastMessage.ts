import React from 'react';
import type { ArgsProps, JointContent, MessageType, MessageInstance, NoticeType } from 'antd/es/message/interface';
import toast from '../components/GlobalToast';

function extractText(content: unknown): string {
  if (content == null) return '';
  if (typeof content === 'string' || typeof content === 'number') return String(content);
  if (React.isValidElement(content)) {
    const children = (content.props as { children?: unknown })?.children;
    if (typeof children === 'string' || typeof children === 'number') return String(children);
    if (Array.isArray(children)) {
      return children.map((c) => extractText(c)).filter(Boolean).join('');
    }
    if (children != null) return extractText(children);
    return '';
  }
  if (Array.isArray(content)) {
    return content.map((c) => extractText(c)).filter(Boolean).join('');
  }
  try {
    return String(content);
  } catch {
    return '';
  }
}

function parseJointContent(content: JointContent): {
  title: string;
  duration?: number;
  onClose?: () => void;
  key?: string;
} {
  if (content != null && typeof content === 'object' && !React.isValidElement(content) && 'content' in (content as object)) {
    const cfg = content as ArgsProps;
    return {
      title: extractText(cfg.content),
      duration: cfg.duration,
      onClose: cfg.onClose,
      key: cfg.key != null ? String(cfg.key) : undefined,
    };
  }
  return { title: extractText(content) };
}

function toMs(duration?: number): number | undefined {
  if (duration == null) return undefined;
  if (duration === 0) return 0;
  return duration * 1000;
}

function showTyped(
  type: NoticeType,
  content: JointContent,
  duration?: number | VoidFunction,
  onClose?: VoidFunction,
): MessageType {
  const parsed = parseJointContent(content);
  const seconds = typeof duration === 'number' ? duration : parsed.duration;
  const finish = typeof duration === 'function' ? duration : onClose ?? parsed.onClose;
  let resolve!: (closed: boolean) => void;
  const completed = new Promise<boolean>(done => { resolve = done; });
  const id = toast.show({
    type: type === 'loading' ? 'info' : type,
    title: parsed.title,
    key: parsed.key,
    duration: toMs(seconds) ?? (type === 'loading' ? 0 : undefined),
    onClose: () => { resolve(true); finish?.(); },
  });
  const close = (() => toast.close(id)) as MessageType;
  close.then = completed.then.bind(completed);
  return close;
}

// Both static calls and App.useApp() share notice keys and lifetimes.
export const toastMessage: MessageInstance = {
  success: (...args) => showTyped('success', ...args),
  error: (...args) => showTyped('error', ...args),
  info: (...args) => showTyped('info', ...args),
  warning: (...args) => showTyped('warning', ...args),
  loading: (...args) => showTyped('loading', ...args),
  open: config => showTyped(config.type ?? 'info', config),
  destroy: key => toast.destroy(key == null ? undefined : String(key)),
};
