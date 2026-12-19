import { useCallback, useEffect, useState } from 'react';

export interface RetryCountdown {
  remainingSeconds: number;
  isCoolingDown: boolean;
  start: (seconds: number) => void;
  clear: () => void;
}

export function useRetryCountdown(): RetryCountdown {
  const [untilMs, setUntilMs] = useState<number | null>(null);
  const [remainingSeconds, setRemainingSeconds] = useState<number>(0);

  const clear = useCallback(() => {
    setUntilMs(null);
    setRemainingSeconds(0);
  }, []);

  const start = useCallback((seconds: number) => {
    const safeSeconds = Math.max(1, Math.ceil(seconds));
    setUntilMs(Date.now() + safeSeconds * 1000);
    setRemainingSeconds(safeSeconds);
  }, []);

  useEffect(() => {
    if (untilMs === null) {
      return undefined;
    }
    const tick = (): void => {
      const diffMs = untilMs - Date.now();
      if (diffMs <= 0) {
        setUntilMs(null);
        setRemainingSeconds(0);
      } else {
        setRemainingSeconds(Math.ceil(diffMs / 1000));
      }
    };
    tick();
    const timer = window.setInterval(tick, 250);
    return () => window.clearInterval(timer);
  }, [untilMs]);

  return {
    remainingSeconds,
    isCoolingDown: remainingSeconds > 0,
    start,
    clear,
  };
}
