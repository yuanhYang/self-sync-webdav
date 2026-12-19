import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import {
  api,
  ApiError,
  bumpSessionEpoch,
  getSessionEpoch,
  isApiError,
  isStaleSessionError,
  setSuppressUnauthorizedRedirect,
  setUnauthorizedListener,
} from '../api/client';
import { useVisibilityPoll } from '../hooks/useVisibilityPoll';
import {
  isAdminRoutePrefix,
  isKnownProtectedPath,
  roleHomePath,
  sanitizeReturnTarget,
  useRouter,
} from '../router';
import type { MaintenanceState, Me, Overview, User } from '../types/api';

export type BootStatus = 'loading' | 'ready' | 'error';

export interface FlashNotice {
  id: number;
  tone: 'info' | 'warn' | 'ok' | 'danger';
  text: string;
}

export interface MaintenanceSnapshot {
  state: MaintenanceState | null;
  updatedAt: number | null;
  error: string | null;
  loading: boolean;
}

export interface CachedResource<T> {
  data: T | null;
  updatedAt: number | null;
}

interface SessionContextValue {
  bootStatus: BootStatus;
  bootError: ApiError | null;
  me: Me | null;
  epoch: number;
  flash: FlashNotice | null;
  logoutBusy: boolean;
  logoutError: string | null;
  maintenance: MaintenanceSnapshot;
  overviewCache: CachedResource<Overview>;
  usersCache: CachedResource<User[]>;
  selfPasswordResetPending: boolean;
  isWritesPausedForAdmin: boolean;

  retryBoot: () => Promise<void>;
  completeLogin: () => Promise<Me>;
  refreshMe: () => Promise<Me | null>;
  logout: () => Promise<void>;
  clearLogoutError: () => void;
  showFlash: (tone: FlashNotice['tone'], text: string) => void;
  dismissFlash: () => void;

  refreshMaintenance: () => Promise<MaintenanceState | null>;
  applyMaintenanceState: (state: MaintenanceState) => void;

  setOverviewCacheData: (data: Overview) => void;
  invalidateOverviewCache: () => void;
  setUsersCacheData: (users: User[]) => void;

  beginSelfWebPasswordReset: () => void;
  finishSelfWebPasswordResetToLogin: () => void;
}

const initialMaintenance: MaintenanceSnapshot = {
  state: null,
  updatedAt: null,
  error: null,
  loading: false,
};

const emptyOverviewCache: CachedResource<Overview> = { data: null, updatedAt: null };
const emptyUsersCache: CachedResource<User[]> = { data: null, updatedAt: null };

const SessionContext = createContext<SessionContextValue | null>(null);

export function SessionProvider({ children }: { children: ReactNode }) {
  const { pathname, search, navigate } = useRouter();

  const [bootStatus, setBootStatus] = useState<BootStatus>('loading');
  const [bootError, setBootError] = useState<ApiError | null>(null);
  const [me, setMe] = useState<Me | null>(null);
  const [epoch, setEpoch] = useState<number>(getSessionEpoch);
  const [returnTo, setReturnTo] = useState<string | null>(() =>
    sanitizeReturnTarget(`${window.location.pathname}${window.location.search}`),
  );
  const [flash, setFlash] = useState<FlashNotice | null>(null);
  const flashIdRef = useRef(1);

  const [logoutBusy, setLogoutBusy] = useState(false);
  const [logoutError, setLogoutError] = useState<string | null>(null);

  const [maintenance, setMaintenance] = useState<MaintenanceSnapshot>(initialMaintenance);
  const [overviewCache, setOverviewCache] = useState<CachedResource<Overview>>(emptyOverviewCache);
  const [usersCache, setUsersCache] = useState<CachedResource<User[]>>(emptyUsersCache);
  const [selfPasswordResetPending, setSelfPasswordResetPending] = useState(false);

  const showFlash = useCallback((tone: FlashNotice['tone'], text: string) => {
    flashIdRef.current += 1;
    setFlash({ id: flashIdRef.current, tone, text });
  }, []);

  const dismissFlash = useCallback(() => {
    setFlash(null);
  }, []);

  const clearIdentityData = useCallback(() => {
    const nextEpoch = bumpSessionEpoch();
    setSuppressUnauthorizedRedirect(false);
    setEpoch(nextEpoch);
    setMe(null);
    setSelfPasswordResetPending(false);
    setLogoutError(null);
    setMaintenance(initialMaintenance);
    setOverviewCache(emptyOverviewCache);
    setUsersCache(emptyUsersCache);
  }, []);

  // Global 401 listener for protected requests after startup.
  useEffect(() => {
    setUnauthorizedListener(() => {
      const currentTarget = sanitizeReturnTarget(`${window.location.pathname}${window.location.search}`);
      clearIdentityData();
      if (currentTarget) {
        setReturnTo(currentTarget);
      }
      setBootStatus('ready');
      setBootError(null);
      showFlash('warn', '登录状态已失效，请重新登录。');
      if (window.location.pathname !== '/login') {
        navigate('/login', { replace: true });
      }
    });
    return () => setUnauthorizedListener(null);
  }, [clearIdentityData, navigate, showFlash]);

  const probeIdentity = useCallback(async (): Promise<void> => {
    setBootStatus('loading');
    setBootError(null);
    const startEpoch = getSessionEpoch();
    try {
      const profile = await api.me({ skipAuthRedirect: true });
      if (getSessionEpoch() !== startEpoch) {
        return;
      }
      setMe(profile);
      setBootStatus('ready');
    } catch (err) {
      if (isStaleSessionError(err) || getSessionEpoch() !== startEpoch) {
        return;
      }
      if (isApiError(err) && err.status === 401) {
        const target = sanitizeReturnTarget(`${window.location.pathname}${window.location.search}`);
        if (target) {
          setReturnTo(target);
        }
        setMe(null);
        setBootStatus('ready');
        if (!['/login', '/register', '/forgot-password'].includes(window.location.pathname)) {
          navigate('/login', { replace: true });
        }
        return;
      }

      // On 503 without explicit probeStatus, check /api/v1/ready to distinguish initializing vs recovery_required.
      if (isApiError(err)) {
        if (err.status === 503 && !err.probeStatus) {
          try {
            await api.ready();
          } catch (readyErr) {
            if (isApiError(readyErr) && readyErr.probeStatus) {
              setBootError(
                new ApiError({
                  status: err.status,
                  code: err.code,
                  message: readyErr.message,
                  retryAfterSeconds: err.retryAfterSeconds,
                  probeStatus: readyErr.probeStatus,
                }),
              );
              setBootStatus('error');
              return;
            }
          }
        }
        setBootError(err);
      } else {
        setBootError(
          new ApiError({
            status: 0,
            code: 0,
            message: '暂时无法连接服务，请稍后重试',
            isNetworkError: true,
          }),
        );
      }
      setBootStatus('error');
    }
  }, [navigate]);

  // Run initial session check once on startup.
  const didBootRef = useRef(false);
  useEffect(() => {
    if (didBootRef.current) {
      return;
    }
    didBootRef.current = true;
    void probeIdentity();
  }, [probeIdentity]);

  // Route guard enforcement whenever bootStatus, me, or pathname updates.
  useEffect(() => {
    if (bootStatus !== 'ready' || selfPasswordResetPending) {
      return;
    }
    if (!me) {
      if (!['/login', '/register', '/forgot-password'].includes(pathname)) {
        const candidate = sanitizeReturnTarget(`${pathname}${search}`);
        if (candidate) {
          setReturnTo(candidate);
        }
        navigate('/login', { replace: true });
      }
      return;
    }

    // Authenticated user:
    if (pathname === '/' || pathname === '/login') {
      navigate(roleHomePath(me.role), { replace: true });
      return;
    }

    if (isAdminRoutePrefix(pathname) && me.role !== 'admin') {
      showFlash('warn', '该页面需要管理员权限');
      navigate('/me', { replace: true });
      return;
    }

    if (!isKnownProtectedPath(pathname)) {
      navigate(roleHomePath(me.role), { replace: true });
    }
  }, [bootStatus, me, pathname, search, navigate, showFlash, selfPasswordResetPending]);

  const completeLogin = useCallback(async (): Promise<Me> => {
    const nextEpoch = bumpSessionEpoch();
    setSuppressUnauthorizedRedirect(false);
    setEpoch(nextEpoch);
    setOverviewCache(emptyOverviewCache);
    setUsersCache(emptyUsersCache);
    setMaintenance(initialMaintenance);
    setLogoutError(null);
    setFlash(null);

    const profile = await api.me({ skipAuthRedirect: true });
    if (getSessionEpoch() !== nextEpoch) {
      throw new Error('会话已过期');
    }
    setMe(profile);
    setBootStatus('ready');
    setBootError(null);

    const savedTarget = sanitizeReturnTarget(returnTo);
    setReturnTo(null);

    if (savedTarget) {
      const targetUrl = new URL(savedTarget, window.location.origin);
      if (isAdminRoutePrefix(targetUrl.pathname) && profile.role !== 'admin') {
        showFlash('warn', '该页面需要管理员权限');
        navigate('/me', { replace: true });
      } else {
        navigate(savedTarget, { replace: true });
      }
    } else {
      navigate(roleHomePath(profile.role), { replace: true });
    }

    return profile;
  }, [navigate, returnTo, showFlash]);

  const refreshMe = useCallback(async (): Promise<Me | null> => {
    const startEpoch = getSessionEpoch();
    try {
      const profile = await api.me();
      if (getSessionEpoch() !== startEpoch) {
        return null;
      }
      setMe(profile);
      return profile;
    } catch (err) {
      if (isStaleSessionError(err)) {
        return null;
      }
      throw err;
    }
  }, []);

  const logout = useCallback(async (): Promise<void> => {
    setLogoutBusy(true);
    setLogoutError(null);
    try {
      await api.logout();
      clearIdentityData();
      setReturnTo(null);
      setFlash(null);
      navigate('/login', { replace: true });
    } catch (err) {
      const message = isApiError(err) ? err.message : '退出请求失败，请检查网络后重试';
      setLogoutError(message);
    } finally {
      setLogoutBusy(false);
    }
  }, [clearIdentityData, navigate]);

  const clearLogoutError = useCallback(() => {
    setLogoutError(null);
  }, []);

  // Admin maintenance polling: strictly ONLY when logged in as admin!
  const refreshMaintenance = useCallback(async (): Promise<MaintenanceState | null> => {
    if (!me || me.role !== 'admin' || selfPasswordResetPending) {
      return null;
    }
    const startEpoch = getSessionEpoch();
    setMaintenance((prev) => ({ ...prev, loading: true }));
    try {
      const res = await api.maintenanceStatus();
      if (getSessionEpoch() !== startEpoch) {
        return null;
      }
      const now = Date.now();
      setMaintenance({
        state: res.state,
        updatedAt: now,
        error: null,
        loading: false,
      });
      return res.state;
    } catch (err) {
      if (isStaleSessionError(err) || getSessionEpoch() !== startEpoch) {
        return null;
      }
      const msg = isApiError(err) ? err.message : '维护状态暂不可用';
      setMaintenance((prev) => ({
        ...prev,
        error: msg,
        loading: false,
      }));
      return null;
    }
  }, [me, selfPasswordResetPending]);

  const isAdminSessionActive = bootStatus === 'ready' && me?.role === 'admin' && !selfPasswordResetPending;

  useEffect(() => {
    if (isAdminSessionActive && maintenance.state === null && !maintenance.loading && !maintenance.error) {
      void refreshMaintenance();
    }
  }, [isAdminSessionActive, maintenance.state, maintenance.loading, maintenance.error, refreshMaintenance]);

  const maintenanceIntervalMs = maintenance.state === 'draining' ? 3_000 : 15_000;
  useVisibilityPoll(
    async () => {
      await refreshMaintenance();
    },
    maintenanceIntervalMs,
    isAdminSessionActive,
  );

  const applyMaintenanceState = useCallback((state: MaintenanceState) => {
    setMaintenance({
      state,
      updatedAt: Date.now(),
      error: null,
      loading: false,
    });
  }, []);

  const setOverviewCacheData = useCallback((data: Overview) => {
    setOverviewCache({ data, updatedAt: Date.now() });
  }, []);

  const invalidateOverviewCache = useCallback(() => {
    setOverviewCache(emptyOverviewCache);
  }, []);

  const setUsersCacheData = useCallback((users: User[]) => {
    setUsersCache({ data: users, updatedAt: Date.now() });
  }, []);

  const beginSelfWebPasswordReset = useCallback(() => {
    setSuppressUnauthorizedRedirect(true);
    setSelfPasswordResetPending(true);
  }, []);

  const finishSelfWebPasswordResetToLogin = useCallback(() => {
    clearIdentityData();
    setReturnTo('/admin/users');
    showFlash('info', '您的网页密码已更新，请使用新密码重新登录。');
    navigate('/login', { replace: true });
  }, [clearIdentityData, navigate, showFlash]);

  const isWritesPausedForAdmin =
    maintenance.state === 'draining' || maintenance.state === 'maintenance';

  const value = useMemo<SessionContextValue>(
    () => ({
      bootStatus,
      bootError,
      me,
      epoch,
      flash,
      logoutBusy,
      logoutError,
      maintenance,
      overviewCache,
      usersCache,
      selfPasswordResetPending,
      isWritesPausedForAdmin,
      retryBoot: probeIdentity,
      completeLogin,
      refreshMe,
      logout,
      clearLogoutError,
      showFlash,
      dismissFlash,
      refreshMaintenance,
      applyMaintenanceState,
      setOverviewCacheData,
      invalidateOverviewCache,
      setUsersCacheData,
      beginSelfWebPasswordReset,
      finishSelfWebPasswordResetToLogin,
    }),
    [
      bootStatus,
      bootError,
      me,
      epoch,
      flash,
      logoutBusy,
      logoutError,
      maintenance,
      overviewCache,
      usersCache,
      selfPasswordResetPending,
      isWritesPausedForAdmin,
      probeIdentity,
      completeLogin,
      refreshMe,
      logout,
      clearLogoutError,
      showFlash,
      dismissFlash,
      refreshMaintenance,
      applyMaintenanceState,
      setOverviewCacheData,
      invalidateOverviewCache,
      setUsersCacheData,
      beginSelfWebPasswordReset,
      finishSelfWebPasswordResetToLogin,
    ],
  );

  return <SessionContext.Provider value={value}>{children}</SessionContext.Provider>;
}

export function useSession(): SessionContextValue {
  const ctx = useContext(SessionContext);
  if (!ctx) {
    throw new Error('useSession must be used within SessionProvider');
  }
  return ctx;
}
