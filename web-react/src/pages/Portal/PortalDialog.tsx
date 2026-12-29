import { useLayoutEffect, useRef, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { X } from 'lucide-react';

// Keep inherited portal theme variables while using the browser's focus
// containment, background inertness and return focus on close.
export default function PortalDialog({ children, label, onClose, className = '' }: {
  children: ReactNode;
  label: string;
  onClose: () => void;
  className?: string;
}) {
  const { t } = useTranslation();
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const element = dialog.current!;
    element.showModal();
    if (window.matchMedia('(pointer:fine)').matches) element.querySelector('input')?.focus();
    return () => element.close();
  }, []);

  return (
    <dialog ref={dialog} className={'ed-dialog ' + className} aria-label={label}
      onCancel={onClose} onClick={event => { if (event.target === event.currentTarget) onClose(); }}>
      <div className="ed-dialog-body">
        <button type="button" className="ed-dialog-close" onClick={onClose} aria-label={t('common.close')}>
          <X size={19}/>
        </button>
        {children}
      </div>
    </dialog>
  );
}
