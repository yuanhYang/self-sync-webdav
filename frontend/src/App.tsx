import { lazy, Suspense, useState } from 'react';
import { AppShell } from './components/AppShell';
import { AlertIcon, RefreshIcon } from './components/Icons';
import { PageBootSkeleton, SkeletonBlock } from './components/Skeleton';
import LoginPage from './pages/LoginPage';
import { RouterProvider, useRouter } from './router';
import { SessionProvider, useSession } from './state/session';

// Route-level code splitting: LoginPage stays in the initial entry so /login loads
// within the 150 KB gzip budget without extra waterfalls; authenticated & admin pages split out.
const MePage = lazy(() => import('./pages/MePage'));
const OverviewPage = lazy(() => import('./pages/OverviewPage'));
const UsersPage = lazy(() => import('./pages/UsersPage'));
const LogsPage = lazy(() => import('./pages/LogsPage'));
const OpsPage = lazy(() => import('./pages/OpsPage'));
const RegisterPage = lazy(() => import('./pages/RegisterPage'));

function RouteChunkFallback() {
  return (
    <div className="space-y-4" aria-busy="true" aria-label="正在加载页面模块">
      <SkeletonBlock className="h-8 w-44" />
      <SkeletonBlock className="h-56 w-full" />
    </div>
  );
}

function BootErrorScreen() {
  const { bootError, retryBoot } = useSession();
  const [retrying, setRetrying] = useState(false);

  const handleRetry = async (): Promise<void> => {
    setRetrying(true);
    try {
      await retryBoot();
    } finally {
      setRetrying(false);
    }
  };

  const title =
    bootError?.probeStatus === 'initializing'
      ? '服务正在初始化'
      : bootError?.probeStatus === 'recovery_required'
        ? '存储记账需要恢复对账'
        : bootError?.status === 403
          ? '连接安全检查未通过'
          : '暂时无法连接服务';

  return (
    <div className="min-h-dvh bg-canvas flex items-center justify-center p-4 md:p-6">
      <div className="w-full max-w-[480px] rounded-xl border border-line bg-surface p-6 shadow-xs space-y-4">
        <div className="flex items-center gap-2.5 text-warn">
          <AlertIcon className="h-6 w-6 shrink-0" />
          <h1 className="text-xl font-semibold text-ink">{title}</h1>
        </div>

        <p className="text-sm text-ink-muted leading-relaxed">
          {bootError?.message ?? '无法校验当前会话状态，已为您保留当前访问地址。'}
        </p>

        {bootError?.status === 403 && typeof window !== 'undefined' && (
          <div className="rounded-lg border border-warn-border bg-warn-soft px-3.5 py-2.5 text-xs text-warn">
            当前地址为 <code className="font-mono font-semibold">{window.location.href}</code>
            ，请确认通过 HTTPS 域名访问，并检查反向代理转发头设置。
          </div>
        )}

        <button
          type="button"
          onClick={() => {
            void handleRetry();
          }}
          disabled={retrying}
          className="inline-flex min-h-11 w-full items-center justify-center gap-2 rounded-lg bg-brand px-4 py-2.5 text-sm font-medium text-white hover:bg-brand-hover disabled:opacity-60"
        >
          <RefreshIcon className="h-4 w-4" />
          <span>{retrying ? '正在重试…' : '重试连接'}</span>
        </button>
      </div>
    </div>
  );
}

function AppRoutes() {
  const { pathname } = useRouter();
  const { bootStatus, me } = useSession();

  if (bootStatus === 'loading') {
    return <PageBootSkeleton />;
  }

  if (bootStatus === 'error') {
    return <BootErrorScreen />;
  }

  if (!me) {
    if (pathname === '/register' || pathname === '/forgot-password') {
      return (
        <Suspense fallback={<PageBootSkeleton />}>
          <RegisterPage key={pathname} recovery={pathname === '/forgot-password'} />
        </Suspense>
      );
    }
    return <LoginPage />;
  }

  // While a redirect effect is settling (e.g. non-admin visiting /admin/* -> /me),
  // render skeleton instead of mounting an unauthorized admin page query.
  if (pathname.startsWith('/admin') && me.role !== 'admin') {
    return (
      <AppShell>
        <RouteChunkFallback />
      </AppShell>
    );
  }

  let pageContent = null;
  switch (pathname) {
    case '/me':
      pageContent = <MePage />;
      break;
    case '/admin/overview':
      pageContent = <OverviewPage />;
      break;
    case '/admin/users':
      pageContent = <UsersPage />;
      break;
    case '/admin/logs':
      pageContent = <LogsPage />;
      break;
    case '/admin/ops':
      pageContent = <OpsPage />;
      break;
    default:
      pageContent = <RouteChunkFallback />;
      break;
  }

  return (
    <AppShell>
      <Suspense fallback={<RouteChunkFallback />}>{pageContent}</Suspense>
    </AppShell>
  );
}

export default function App() {
  return (
    <RouterProvider>
      <SessionProvider>
        <AppRoutes />
      </SessionProvider>
    </RouterProvider>
  );
}
