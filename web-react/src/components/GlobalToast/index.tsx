import React from 'react';
import ReactDOM from 'react-dom/client';
import { createNotice, type Notice, type ToastType } from './notice';
import './notice.css';

export type { ToastOptions, ToastType } from './notice';

const CheckCircleIcon = () => (
  <svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <circle cx="10" cy="10" r="9" stroke="currentColor" strokeWidth="1.5" />
    <path d="M6.5 10.5L9 13L14 7" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
  </svg>
);

const XCircleIcon = () => (
  <svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <circle cx="10" cy="10" r="9" stroke="currentColor" strokeWidth="1.5" />
    <path d="M7 7L13 13M13 7L7 13" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
  </svg>
);

const AlertTriangleIcon = () => (
  <svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <path d="M10 2L18.66 17H1.34L10 2Z" stroke="currentColor" strokeWidth="1.5" strokeLinejoin="round" />
    <path d="M10 8V11" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
    <circle cx="10" cy="14" r="0.75" fill="currentColor" />
  </svg>
);

const InfoIcon = () => (
  <svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <circle cx="10" cy="10" r="9" stroke="currentColor" strokeWidth="1.5" />
    <path d="M10 9V14" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
    <circle cx="10" cy="6.5" r="0.75" fill="currentColor" />
  </svg>
);

const iconMap: Record<ToastType, React.FC> = {
  success: CheckCircleIcon,
  error: XCircleIcon,
  warning: AlertTriangleIcon,
  info: InfoIcon,
};

function ToastItem({ item }: { item: Notice }) {
  const { id, type, title, description, duration } = item;
  const [exiting, setExiting] = React.useState(false);
  const Icon = iconMap[type];
  const delay = duration ?? (type === 'success' ? 2200 : 4000);

  React.useEffect(() => {
    if (delay <= 0) return;
    const fade = window.setTimeout(() => setExiting(true), delay);
    const close = window.setTimeout(() => notice.close(id), delay + 140);
    return () => {
      window.clearTimeout(fade);
      window.clearTimeout(close);
    };
  }, [id, delay]);

  return (
    <div
      className={exiting ? 'laiai-notice is-leaving' : 'laiai-notice'}
      role={type === 'error' ? 'alert' : 'status'}
      aria-atomic="true"
      data-type={type}
    >
      <span aria-hidden="true"><Icon /></span>
      <div>{title}{description && <p>{description}</p>}</div>
    </div>
  );
}

let root: ReactDOM.Root | undefined;
const notice = createNotice(item => {
  if (!root) {
    const container = document.createElement('div');
    container.id = '__global-toast-container__';
    document.body.appendChild(container);
    root = ReactDOM.createRoot(container);
  }
  root.render(item && <ToastItem key={item.id} item={item} />);
});

const toast = {
  success(title: string, description?: string, duration?: number, key?: string) {
    return notice.show({ type: 'success', title, description, duration, key });
  },
  error(title: string, description?: string, duration?: number, key?: string) {
    return notice.show({ type: 'error', title, description, duration, key });
  },
  warning(title: string, description?: string, duration?: number, key?: string) {
    return notice.show({ type: 'warning', title, description, duration, key });
  },
  info(title: string, description?: string, duration?: number, key?: string) {
    return notice.show({ type: 'info', title, description, duration, key });
  },
  ...notice,
};

export default toast;
