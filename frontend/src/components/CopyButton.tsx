import { useEffect, useRef, useState } from 'react';
import { CheckIcon, CopyIcon } from './Icons';

export interface CopyButtonProps {
  value: string;
  label?: string;
  ariaLabel?: string;
  /** Optional element ref whose text should be selected when clipboard API is blocked. */
  fallbackSelectElement?: () => HTMLElement | null;
  onCopied?: () => void;
  onCopyFailed?: () => void;
  variant?: 'secondary' | 'primary' | 'ghost';
  className?: string;
}

function selectElementContents(element: HTMLElement | null): void {
  if (!element) {
    return;
  }
  if (element instanceof HTMLInputElement || element instanceof HTMLTextAreaElement) {
    element.focus();
    element.select();
    return;
  }
  const selection = window.getSelection();
  if (!selection) {
    return;
  }
  const range = document.createRange();
  range.selectNodeContents(element);
  selection.removeAllRanges();
  selection.addRange(range);
}

export function CopyButton({
  value,
  label = '复制',
  ariaLabel,
  fallbackSelectElement,
  onCopied,
  onCopyFailed,
  variant = 'secondary',
  className = '',
}: CopyButtonProps) {
  const [status, setStatus] = useState<'idle' | 'copied' | 'manual'>('idle');
  const timerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
      }
    };
  }, []);

  const handleCopy = async (): Promise<void> => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    try {
      if (!navigator.clipboard || typeof navigator.clipboard.writeText !== 'function') {
        throw new Error('Clipboard unavailable');
      }
      await navigator.clipboard.writeText(value);
      setStatus('copied');
      onCopied?.();
      timerRef.current = window.setTimeout(() => setStatus('idle'), 2400);
    } catch {
      if (fallbackSelectElement) {
        selectElementContents(fallbackSelectElement());
      }
      onCopyFailed?.();
      setStatus('manual');
      timerRef.current = window.setTimeout(() => setStatus('idle'), 4500);
    }
  };

  const baseStyles =
    variant === 'primary'
      ? 'bg-brand text-white hover:bg-brand-hover border border-brand'
      : variant === 'ghost'
        ? 'bg-transparent text-brand hover:bg-brand-soft border border-transparent'
        : 'bg-surface text-ink hover:bg-canvas border border-line-strong';

  return (
    <span className={`inline-flex items-center gap-2 ${className}`}>
      <button
        type="button"
        onClick={() => {
          void handleCopy();
        }}
        aria-label={ariaLabel ?? label}
        className={`inline-flex min-h-11 min-w-11 items-center justify-center gap-1.5 rounded-lg px-3.5 py-2 text-sm font-medium transition-colors ${baseStyles}`}
      >
        {status === 'copied' ? (
          <CheckIcon className="h-4 w-4 shrink-0 text-current" />
        ) : (
          <CopyIcon className="h-4 w-4 shrink-0 text-current" />
        )}
        <span>{label}</span>
      </button>
      {status === 'copied' && (
        <span role="status" aria-live="polite" className="text-xs font-medium text-ok whitespace-nowrap">
          已复制
        </span>
      )}
      {status === 'manual' && (
        <span role="status" aria-live="polite" className="text-xs font-medium text-warn">
          自动复制受限，请手动复制已选中的文本
        </span>
      )}
    </span>
  );
}
