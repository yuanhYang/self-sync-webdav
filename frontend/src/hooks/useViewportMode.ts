import { useEffect, useState } from 'react';

export type ViewportMode = 'narrow' | 'medium' | 'wide';

function computeViewportMode(width: number): ViewportMode {
  if (width >= 1200) {
    return 'wide';
  }
  if (width >= 768) {
    return 'medium';
  }
  return 'narrow';
}

export function useViewportMode(): ViewportMode {
  const [mode, setMode] = useState<ViewportMode>(() =>
    typeof window === 'undefined' ? 'wide' : computeViewportMode(window.innerWidth),
  );

  useEffect(() => {
    const handleResize = (): void => {
      const next = computeViewportMode(window.innerWidth);
      setMode((prev) => (prev === next ? prev : next));
    };
    window.addEventListener('resize', handleResize, { passive: true });
    return () => window.removeEventListener('resize', handleResize);
  }, []);

  return mode;
}
