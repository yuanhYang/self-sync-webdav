import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type AnchorHTMLAttributes,
  type MouseEvent,
  type ReactNode,
} from 'react';
import type { Role } from './types/api';

export const KNOWN_PROTECTED_PATHS = [
  '/me',
  '/admin/overview',
  '/admin/users',
  '/admin/logs',
  '/admin/ops',
] as const;

export const KNOWN_ADMIN_PATHS = [
  '/admin/overview',
  '/admin/users',
  '/admin/logs',
  '/admin/ops',
] as const;

export type KnownProtectedPath = (typeof KNOWN_PROTECTED_PATHS)[number];
export type KnownAdminPath = (typeof KNOWN_ADMIN_PATHS)[number];

const protectedSet = new Set<string>(KNOWN_PROTECTED_PATHS);
const adminSet = new Set<string>(KNOWN_ADMIN_PATHS);

export function isKnownProtectedPath(pathname: string): pathname is KnownProtectedPath {
  return protectedSet.has(pathname);
}

export function isKnownAdminPath(pathname: string): pathname is KnownAdminPath {
  return adminSet.has(pathname);
}

export function isAdminRoutePrefix(pathname: string): boolean {
  return pathname === '/admin' || pathname.startsWith('/admin/');
}

export function roleHomePath(role: Role): KnownProtectedPath {
  return role === 'admin' ? '/admin/overview' : '/me';
}

/**
 * Validates a post-login return target. Only accepts known same-origin pages
 * (with optional query string) to prevent open redirects or landing on 404s.
 */
export function sanitizeReturnTarget(rawTarget: string | null | undefined): string | null {
  if (!rawTarget) {
    return null;
  }
  const trimmed = rawTarget.trim();
  if (!trimmed.startsWith('/') || trimmed.startsWith('//') || trimmed.includes('\\')) {
    return null;
  }
  try {
    const url = new URL(trimmed, 'https://placeholder.local');
    if (url.origin !== 'https://placeholder.local') {
      return null;
    }
    if (!isKnownProtectedPath(url.pathname)) {
      return null;
    }
    return `${url.pathname}${url.search}`;
  } catch {
    return null;
  }
}

interface LocationState {
  pathname: string;
  search: string;
}

function readWindowLocation(): LocationState {
  if (typeof window === 'undefined') {
    return { pathname: '/', search: '' };
  }
  return {
    pathname: window.location.pathname || '/',
    search: window.location.search || '',
  };
}

export interface NavigateOptions {
  replace?: boolean;
  preserveScroll?: boolean;
}

interface RouterContextValue {
  pathname: string;
  search: string;
  searchParams: URLSearchParams;
  navigate: (to: string, options?: NavigateOptions) => void;
  setSearchParams: (next: URLSearchParams, options?: NavigateOptions) => void;
}

const RouterContext = createContext<RouterContextValue | null>(null);

export function RouterProvider({ children }: { children: ReactNode }) {
  const [locationState, setLocationState] = useState<LocationState>(readWindowLocation);

  useEffect(() => {
    const handlePopState = (): void => {
      setLocationState(readWindowLocation());
    };
    window.addEventListener('popstate', handlePopState);
    return () => window.removeEventListener('popstate', handlePopState);
  }, []);

  const navigate = useCallback((to: string, options?: NavigateOptions) => {
    const targetUrl = new URL(to, window.location.origin);
    const nextPathname = targetUrl.pathname || '/';
    const nextSearch = targetUrl.search || '';
    const full = `${nextPathname}${nextSearch}`;
    const currentFull = `${window.location.pathname}${window.location.search}`;

    if (options?.replace) {
      window.history.replaceState(null, '', full);
    } else if (full !== currentFull) {
      window.history.pushState(null, '', full);
    }
    setLocationState({ pathname: nextPathname, search: nextSearch });
    if (!options?.preserveScroll && full !== currentFull) {
      window.scrollTo({ top: 0, left: 0, behavior: 'instant' as ScrollBehavior });
    }
  }, []);

  const setSearchParams = useCallback(
    (next: URLSearchParams, options?: NavigateOptions) => {
      const qs = next.toString();
      const target = qs ? `${window.location.pathname}?${qs}` : window.location.pathname;
      navigate(target, { replace: options?.replace ?? false, preserveScroll: options?.preserveScroll ?? true });
    },
    [navigate],
  );

  const searchParams = useMemo(() => new URLSearchParams(locationState.search), [locationState.search]);

  const value = useMemo<RouterContextValue>(
    () => ({
      pathname: locationState.pathname,
      search: locationState.search,
      searchParams,
      navigate,
      setSearchParams,
    }),
    [locationState.pathname, locationState.search, searchParams, navigate, setSearchParams],
  );

  return <RouterContext.Provider value={value}>{children}</RouterContext.Provider>;
}

export function useRouter(): RouterContextValue {
  const ctx = useContext(RouterContext);
  if (!ctx) {
    throw new Error('useRouter must be used within RouterProvider');
  }
  return ctx;
}

export interface LinkProps extends Omit<AnchorHTMLAttributes<HTMLAnchorElement>, 'href'> {
  to: string;
  replace?: boolean;
}

export function Link({ to, replace, onClick, children, ...rest }: LinkProps) {
  const { navigate } = useRouter();

  const handleClick = (event: MouseEvent<HTMLAnchorElement>): void => {
    onClick?.(event);
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      event.metaKey ||
      event.altKey ||
      event.ctrlKey ||
      event.shiftKey ||
      (rest.target && rest.target !== '_self')
    ) {
      return;
    }
    event.preventDefault();
    navigate(to, { replace });
  };

  return (
    <a href={to} onClick={handleClick} {...rest}>
      {children}
    </a>
  );
}
