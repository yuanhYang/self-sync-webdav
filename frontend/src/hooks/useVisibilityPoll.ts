import { useEffect, useRef } from 'react';

/**
 * Polls `callback` every `intervalMs` while `enabled` is true and the page is visible.
 * Pauses automatically when hidden, refetches immediately when visibility returns,
 * and waits for any in-flight execution to finish before scheduling the next tick.
 */
export function useVisibilityPoll(
  callback: () => Promise<void>,
  intervalMs: number,
  enabled: boolean,
): void {
  const callbackRef = useRef(callback);
  callbackRef.current = callback;

  useEffect(() => {
    if (!enabled || intervalMs <= 0) {
      return undefined;
    }

    let cancelled = false;
    let running = false;
    let timerId: number | null = null;

    const clearTimer = (): void => {
      if (timerId !== null) {
        window.clearTimeout(timerId);
        timerId = null;
      }
    };

    const scheduleNext = (): void => {
      clearTimer();
      if (cancelled || document.visibilityState !== 'visible') {
        return;
      }
      timerId = window.setTimeout(() => {
        void runOnce();
      }, intervalMs);
    };

    const runOnce = async (): Promise<void> => {
      if (cancelled || running || document.visibilityState !== 'visible') {
        return;
      }
      running = true;
      try {
        await callbackRef.current();
      } catch {
        // Individual callers handle and store errors in state.
      } finally {
        running = false;
        scheduleNext();
      }
    };

    const handleVisibilityChange = (): void => {
      if (document.visibilityState === 'visible') {
        clearTimer();
        void runOnce();
      } else {
        clearTimer();
      }
    };

    scheduleNext();
    document.addEventListener('visibilitychange', handleVisibilityChange);

    return () => {
      cancelled = true;
      clearTimer();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [intervalMs, enabled]);
}
