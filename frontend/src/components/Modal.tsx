import { useEffect, useId, useRef, type ReactNode } from 'react';
import { CloseIcon } from './Icons';

export interface ModalProps {
  open: boolean;
  title: string;
  onClose: () => void;
  /** Prevent accidental backdrop/Escape dismissal (e.g. while request is in flight or displaying one-time secret). */
  disableBackdropClose?: boolean;
  maxWidthClass?: string;
  children: ReactNode;
}

const FOCUSABLE_SELECTOR = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(',');

export function Modal({
  open,
  title,
  onClose,
  disableBackdropClose = false,
  maxWidthClass = 'max-w-lg',
  children,
}: ModalProps) {
  const titleId = useId();
  const dialogRef = useRef<HTMLDivElement | null>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    if (!open) {
      return undefined;
    }

    previousFocusRef.current =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;

    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';

    // Focus first interactive element inside modal (unless focus is already inside it, e.g. across resize).
    const dialogEl = dialogRef.current;
    if (dialogEl && !dialogEl.contains(document.activeElement)) {
      const focusable = dialogEl.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR);
      const first = focusable[0] ?? dialogEl;
      first.focus();
    }

    const handleKeyDown = (event: KeyboardEvent): void => {
      if (event.key === 'Escape' && !disableBackdropClose) {
        event.preventDefault();
        onCloseRef.current();
        return;
      }
      if (event.key !== 'Tab' || !dialogRef.current) {
        return;
      }
      const nodes = Array.from(dialogRef.current.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR));
      if (nodes.length === 0) {
        event.preventDefault();
        dialogRef.current.focus();
        return;
      }
      const firstNode = nodes[0];
      const lastNode = nodes[nodes.length - 1];
      if (!firstNode || !lastNode) {
        return;
      }
      const active = document.activeElement;
      if (event.shiftKey) {
        if (active === firstNode || !dialogRef.current.contains(active)) {
          event.preventDefault();
          lastNode.focus();
        }
      } else if (active === lastNode || !dialogRef.current.contains(active)) {
        event.preventDefault();
        firstNode.focus();
      }
    };

    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.body.style.overflow = prevOverflow;
      document.removeEventListener('keydown', handleKeyDown);
      if (previousFocusRef.current && document.contains(previousFocusRef.current)) {
        previousFocusRef.current.focus();
      }
    };
  }, [open, disableBackdropClose]);

  if (!open) {
    return null;
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-end justify-center bg-ink/45 backdrop-blur-[2px] p-0 md:items-center md:p-4 overflow-y-auto animate-overlay-fade"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget && !disableBackdropClose) {
          onClose();
        }
      }}
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        className={`w-full ${maxWidthClass} max-h-[100dvh] md:max-h-[90dvh] overflow-y-auto rounded-t-2xl md:rounded-2xl border border-line/80 bg-surface shadow-2xl outline-none animate-modal-pop`}
      >
        <div className="sticky top-0 z-10 flex items-center justify-between gap-3 border-b border-line bg-surface/95 backdrop-blur-sm px-4 py-3.5 md:px-6">
          <h2 id={titleId} className="text-lg font-semibold tracking-tight text-ink">
            {title}
          </h2>
          {!disableBackdropClose && (
            <button
              type="button"
              onClick={onClose}
              aria-label="关闭弹窗"
              className="inline-flex min-h-11 min-w-11 items-center justify-center rounded-xl text-ink-muted transition-colors hover:bg-canvas hover:text-ink"
            >
              <CloseIcon className="h-5 w-5" />
            </button>
          )}
        </div>
        <div className="p-4 md:p-6">{children}</div>
      </div>
    </div>
  );
}
