export type ToastType = 'success' | 'error' | 'warning' | 'info';
export type ToastOptions = {
  type: ToastType;
  title: string;
  description?: string;
  duration?: number;
  key?: string;
  onClose?: () => void;
};
export type Notice = ToastOptions & { id: number };

// Only the current result is relevant. An earlier action must not reappear
// after a later action finishes, or dismiss a replacement with the same key.
export function createNotice(render: (notice: Notice | null) => void) {
  let nextId = 0;
  let current: Notice | null = null;
  let callbacks: VoidFunction[] = [];

  function replace(next: Notice | null) {
    const previous = callbacks;
    current = next;
    callbacks = next?.onClose ? [next.onClose] : [];
    render(next);
    previous.forEach(callback => callback());
  }

  return {
    show(options: ToastOptions) {
      if (current && current.key === options.key && current.type === options.type &&
        current.duration === options.duration && current.title === options.title &&
        current.description === options.description) {
        if (options.onClose) callbacks.push(options.onClose);
        return current.id;
      }
      const id = ++nextId;
      replace({ ...options, id });
      return id;
    },
    close(id: number) {
      if (id === current?.id) replace(null);
    },
    destroy(key?: string) {
      if (current && (key == null || current.key === key)) replace(null);
    },
  };
}
