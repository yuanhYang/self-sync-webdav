import type { ReactNode } from 'react';
import { Modal } from './Modal';

export interface ConfirmModalProps {
  open: boolean;
  title: string;
  description: ReactNode;
  confirmLabel: string;
  busyLabel: string;
  cancelLabel?: string;
  tone?: 'primary' | 'danger';
  busy?: boolean;
  error?: string | null;
  onConfirm: () => void;
  onClose: () => void;
}

export function ConfirmModal({
  open,
  title,
  description,
  confirmLabel,
  busyLabel,
  cancelLabel = '取消',
  tone = 'primary',
  busy = false,
  error = null,
  onConfirm,
  onClose,
}: ConfirmModalProps) {
  const buttonStyle =
    tone === 'danger'
      ? 'bg-danger text-white hover:bg-danger-hover disabled:opacity-60'
      : 'bg-brand text-white hover:bg-brand-hover disabled:opacity-60';

  return (
    <Modal open={open} title={title} onClose={onClose} disableBackdropClose={busy}>
      <div className="space-y-4">
        <div className="text-base text-ink leading-relaxed">{description}</div>

        {error && (
          <div
            role="alert"
            className="rounded-lg border border-danger-border bg-danger-soft px-3.5 py-2.5 text-sm text-danger"
          >
            {error}
          </div>
        )}

        <div className="flex flex-col-reverse gap-2.5 pt-2 sm:flex-row sm:justify-end">
          <button
            type="button"
            onClick={onClose}
            disabled={busy}
            className="inline-flex min-h-11 items-center justify-center rounded-lg border border-line-strong bg-surface px-4 py-2 text-sm font-medium text-ink hover:bg-canvas disabled:opacity-50"
          >
            {cancelLabel}
          </button>
          <button
            type="button"
            onClick={onConfirm}
            disabled={busy}
            className={`inline-flex min-h-11 items-center justify-center rounded-lg px-4 py-2 text-sm font-medium transition-colors ${buttonStyle}`}
          >
            {busy ? busyLabel : confirmLabel}
          </button>
        </div>
      </div>
    </Modal>
  );
}
