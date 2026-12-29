import { forwardRef, useEffect, useEffectEvent, useRef, type AriaAttributes, type ReactNode } from 'react';
import { Button, Drawer } from 'antd';
import { RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import './editorOptions.css';

// A new-tab editor can return via focus, a mobile tab switch or the back cache.
// Refresh only the option data, once, without remounting the parent draft.
export function useRefreshOnReturn(open: boolean, reload: () => void) {
  const pending = useRef(false);
  const refreshOptions = useEffectEvent(reload);
  useEffect(() => {
    if (!open) {
      pending.current = false;
      return;
    }
    const refresh = () => {
      if (!pending.current || document.visibilityState === 'hidden') return;
      pending.current = false;
      refreshOptions();
    };
    window.addEventListener('focus', refresh);
    window.addEventListener('pageshow', refresh);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      window.removeEventListener('focus', refresh);
      window.removeEventListener('pageshow', refresh);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [open]);
  return () => { pending.current = true; };
}

export function ReloadChoices({ loading, onReload }: { loading: boolean; onReload: () => void }) {
  const { t } = useTranslation();
  const label = t('common.refresh');
  return (
    <Button title={label} aria-label={label} loading={loading} onClick={onReload} icon={<RefreshCw size={16} />} />
  );
}

type ChoiceProps = AriaAttributes & {
  id?: string;
  value?: number | number[] | null;
  label: string;
  active: boolean;
  required?: boolean;
  onClick: () => void;
  renderValue: (id: number) => ReactNode;
};

// The visible control owns the form ID and focus target, including on validation failure.
export const ModelChoice = forwardRef<HTMLButtonElement, ChoiceProps>(function ModelChoice(
  { id, value, label, active, required, onClick, renderValue, ...aria }, ref
) {
  const { t } = useTranslation();
  const key = Array.isArray(value) ? value[0] : value;
  const title = key ? renderValue(key) : null;
  const more = Array.isArray(value) ? value.length - 1 : 0;
  return (
    <button
      ref={ref}
      id={id}
      type="button"
      className="model-choice"
      data-active={active}
      aria-required={required}
      aria-invalid={aria['aria-invalid']}
      aria-describedby={aria['aria-describedby']}
      aria-haspopup={aria['aria-haspopup']}
      aria-expanded={aria['aria-expanded']}
      onClick={onClick}
    >
      <span>{required && <b aria-hidden="true">*</b>}{label}</span>
      <span data-placeholder={!title}>{title || t('models.click_to_select')}{more > 0 && <small> +{more}</small>}</span>
    </button>
  );
});

export function EditorOptions({ mobile, open, title, onClose, keepMounted, children }: {
  mobile: boolean;
  keepMounted?: boolean;
  open: boolean;
  title: string;
  onClose: () => void;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  if (!mobile) return <div className="model-side-pane" key={keepMounted ? undefined : title}>{children}</div>;
  return (
    <Drawer
      placement="bottom"
      size="min(80dvh, 680px)"
      className="model-choice-drawer"
      title={title}
      open={open}
      onClose={onClose}
      forceRender={keepMounted}
      destroyOnHidden={!keepMounted}
      extra={<Button type="primary" onClick={onClose}>{t('common.confirm')}</Button>}
    >
      {children}
    </Drawer>
  );
}
