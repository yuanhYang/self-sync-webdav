import { useEffect, useState, type ComponentType, type ReactNode, type SVGProps } from 'react';
import { isAdminRoutePrefix, Link, useRouter } from '../router';
import { useSession } from '../state/session';
import { formatClockTime } from '../utils/format';
import {
  AlertIcon,
  BrandLogo,
  CloseIcon,
  LogoutIcon,
  LogsIcon,
  MenuIcon,
  OpsIcon,
  OverviewIcon,
  PlugIcon,
  RefreshIcon,
  UsersIcon,
} from './Icons';

interface NavItem {
  to: string;
  label: string;
  shortLabel: string;
  adminOnly: boolean;
  Icon: ComponentType<SVGProps<SVGSVGElement>>;
}

const NAV_ITEMS: readonly NavItem[] = [
  { to: '/admin/overview', label: '存储总览', shortLabel: '总览', adminOnly: true, Icon: OverviewIcon },
  { to: '/admin/users', label: '账号管理', shortLabel: '账号', adminOnly: true, Icon: UsersIcon },
  { to: '/admin/logs', label: '同步日志', shortLabel: '日志', adminOnly: true, Icon: LogsIcon },
  { to: '/admin/ops', label: '运维与备份', shortLabel: '运维', adminOnly: true, Icon: OpsIcon },
  { to: '/me', label: '我的接入', shortLabel: '接入', adminOnly: false, Icon: PlugIcon },
];

function MaintenanceStatusPill() {
  const { maintenance } = useSession();

  if (maintenance.error) {
    return (
      <div
        className="flex items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft px-3 py-1.5 text-xs text-warn"
        title={`维护状态读取失败：${maintenance.error}`}
      >
        <span className="inline-flex items-center gap-1.5 font-medium">
          <span className="h-2 w-2 rounded-full bg-warn" aria-hidden="true" />
          <span>状态暂不可用</span>
        </span>
      </div>
    );
  }

  if (maintenance.state === 'draining') {
    return (
      <div className="flex items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft px-3 py-1.5 text-xs text-warn">
        <span className="inline-flex items-center gap-1.5 font-medium">
          <span className="h-2 w-2 animate-ping rounded-full bg-warn" aria-hidden="true" />
          <span>写入排空中</span>
        </span>
        <span className="font-mono text-[10px] uppercase tracking-wider">draining</span>
      </div>
    );
  }

  if (maintenance.state === 'maintenance') {
    return (
      <div className="flex items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft px-3 py-1.5 text-xs text-warn">
        <span className="inline-flex items-center gap-1.5 font-medium">
          <span className="h-2 w-2 rounded-full bg-warn" aria-hidden="true" />
          <span>维护暂停写入</span>
        </span>
        <span className="font-mono text-[10px] uppercase tracking-wider">maint</span>
      </div>
    );
  }

  if (maintenance.state === 'active') {
    const updatedLabel =
      maintenance.updatedAt !== null ? `active · 更新于 ${formatClockTime(maintenance.updatedAt)}` : 'active';
    return (
      <div
        className="flex items-center justify-between gap-2 rounded-lg border border-ok-border/70 bg-ok-soft/80 px-3 py-1.5 text-xs text-ok"
        title={updatedLabel}
      >
        <span className="inline-flex items-center gap-1.5 font-medium">
          <span className="h-2 w-2 rounded-full bg-ok" aria-hidden="true" />
          <span>写入正常</span>
        </span>
        {maintenance.updatedAt !== null && (
          <span className="font-mono text-[11px] text-ok/80">{formatClockTime(maintenance.updatedAt)}</span>
        )}
      </div>
    );
  }

  return null;
}

function MaintenanceTopBanner() {
  const { me, maintenance, refreshMaintenance } = useSession();

  if (!me || me.role !== 'admin') {
    return null;
  }

  if (maintenance.error) {
    return (
      <div
        role="status"
        className="border-b border-warn-border bg-warn-soft px-4 py-2.5 text-sm text-warn md:px-6"
      >
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <AlertIcon className="h-4 w-4 shrink-0" />
            <span>
              维护状态暂不可用（{maintenance.error}）。
              {maintenance.updatedAt !== null && (
                <span className="ml-1 font-mono text-xs">
                  上次读取 {formatClockTime(maintenance.updatedAt)}
                </span>
              )}
            </span>
          </div>
          <button
            type="button"
            onClick={() => {
              void refreshMaintenance();
            }}
            disabled={maintenance.loading}
            className="inline-flex min-h-9 items-center gap-1 rounded-md border border-warn-border bg-surface px-3 py-1 text-xs font-medium text-warn hover:bg-canvas disabled:opacity-50"
          >
            <RefreshIcon className="h-3.5 w-3.5" />
            <span>{maintenance.loading ? '正在重试…' : '重试'}</span>
          </button>
        </div>
      </div>
    );
  }

  if (maintenance.state === 'draining') {
    return (
      <div
        role="status"
        className="border-b border-warn-border bg-warn-soft px-4 py-2.5 text-sm text-warn md:px-6"
      >
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 font-medium">
            <span className="inline-block h-2.5 w-2.5 animate-ping rounded-full bg-warn" aria-hidden="true" />
            <span>维护排空中：正在等待已开始的写入完成，新的写入与备份暂不可用。</span>
          </div>
          <Link to="/admin/ops" className="text-xs font-semibold underline">
            前往运维页查看
          </Link>
        </div>
      </div>
    );
  }

  if (maintenance.state === 'maintenance') {
    return (
      <div
        role="status"
        className="border-b border-warn-border bg-warn-soft px-4 py-2.5 text-sm text-warn md:px-6"
      >
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 font-medium">
            <AlertIcon className="h-4 w-4 shrink-0" />
            <span>维护模式开启中：写入已暂停，下载和查询可用。</span>
          </div>
          <Link to="/admin/ops" className="text-xs font-semibold underline">
            管理维护窗口
          </Link>
        </div>
      </div>
    );
  }

  return null;
}

export function AppShell({ children }: { children: ReactNode }) {
  const { pathname } = useRouter();
  const {
    me,
    flash,
    dismissFlash,
    logout,
    logoutBusy,
    logoutError,
    clearLogoutError,
  } = useSession();

  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);

  // Close tablet slide-over drawer whenever route changes.
  useEffect(() => {
    setMobileMenuOpen(false);
  }, [pathname]);

  // Escape key & scroll lock while tablet slide-over drawer is open.
  useEffect(() => {
    if (!mobileMenuOpen) {
      return undefined;
    }
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
    const handleKeyDown = (event: KeyboardEvent): void => {
      if (event.key === 'Escape') {
        event.preventDefault();
        setMobileMenuOpen(false);
      }
    };
    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.body.style.overflow = prevOverflow;
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [mobileMenuOpen]);

  if (!me) {
    return <>{children}</>;
  }

  const isAdmin = me.role === 'admin';
  const visibleNavItems = NAV_ITEMS.filter((item) => !item.adminOnly || isAdmin);
  const showAdminBanner = isAdmin && isAdminRoutePrefix(pathname);

  const flashClasses =
    flash?.tone === 'danger'
      ? 'border-danger-border bg-danger-soft text-danger'
      : flash?.tone === 'warn'
        ? 'border-warn-border bg-warn-soft text-warn'
        : flash?.tone === 'ok'
          ? 'border-ok-border bg-ok-soft text-ok'
          : 'border-brand-border bg-brand-soft text-brand';

  const renderSidebarNavLinks = () =>
    visibleNavItems.map((item) => {
      const active = pathname === item.to;
      const IconComponent = item.Icon;
      return (
        <Link
          key={item.to}
          to={item.to}
          aria-current={active ? 'page' : undefined}
          className={`group relative flex min-h-11 items-center gap-3 rounded-xl px-3.5 py-2 text-sm transition-colors ${
            active
              ? 'bg-brand-soft text-brand font-semibold'
              : 'font-medium text-ink-muted hover:bg-canvas hover:text-ink'
          }`}
        >
          {active && (
            <span
              aria-hidden="true"
              className="absolute left-0 top-2 bottom-2 w-0.5 rounded-full bg-brand"
            />
          )}
          <IconComponent
            className={`h-4 w-4 shrink-0 transition-colors ${
              active ? 'text-brand' : 'text-ink-subtle group-hover:text-ink'
            }`}
          />
          <span>{item.label}</span>
        </Link>
      );
    });

  return (
    <div className="min-h-dvh bg-canvas text-ink flex flex-col xl:flex-row">
      {/* Persistent left sidebar on wide screens (>= 1200px) when admin */}
      {isAdmin && (
        <aside
          aria-label="主导航"
          className="hidden xl:flex xl:w-64 xl:shrink-0 xl:flex-col xl:sticky xl:top-0 xl:h-dvh xl:border-r xl:border-line xl:bg-surface"
        >
          <div className="border-b border-line px-5 py-4">
            <div className="flex items-center gap-3">
              <span className="inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-brand text-white shadow-xs">
                <BrandLogo className="h-5 w-5" />
              </span>
              <div className="min-w-0">
                <div className="truncate text-sm font-semibold tracking-tight text-ink">
                  Zotero 同步服务
                </div>
                <div className="font-mono text-[10px] tracking-widest text-ink-subtle uppercase">
                  WEBDAV ARCHIVE
                </div>
              </div>
            </div>
          </div>

          <nav className="flex-1 space-y-1 overflow-y-auto p-3">
            {renderSidebarNavLinks()}
          </nav>

          <div className="border-t border-line p-4 space-y-3">
            <MaintenanceStatusPill />
            <div className="surface-inset flex items-center justify-between gap-2 rounded-xl px-3 py-2.5">
              <span className="truncate font-mono text-sm font-medium text-ink" title={me.username}>
                {me.username}
              </span>
              <span className="inline-flex shrink-0 items-center rounded-md border border-brand-border bg-brand-soft px-2 py-0.5 text-[11px] font-medium text-brand">
                管理员
              </span>
            </div>
            <button
              type="button"
              onClick={() => {
                void logout();
              }}
              disabled={logoutBusy}
              className="inline-flex min-h-11 w-full items-center justify-center gap-2 rounded-xl border border-line-strong bg-surface px-3 py-2 text-sm font-medium text-ink transition-colors hover:bg-canvas disabled:opacity-60"
            >
              <LogoutIcon className="h-4 w-4 text-ink-muted" />
              <span>{logoutBusy ? '正在退出…' : '退出登录'}</span>
            </button>
          </div>
        </aside>
      )}

      {/* Main viewport column */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Top bar: shown on < 1200px for admins, and always for ordinary users */}
        <header
          className={`sticky top-0 z-30 border-b border-line/80 bg-surface/90 backdrop-blur-md ${
            isAdmin ? 'xl:hidden' : ''
          }`}
        >
          <div className="mx-auto flex max-w-7xl items-center justify-between gap-3 px-4 py-2.5 md:px-6">
            <div className="flex items-center gap-2.5 min-w-0">
              {isAdmin && (
                <button
                  type="button"
                  onClick={() => setMobileMenuOpen(true)}
                  aria-expanded={mobileMenuOpen}
                  aria-controls="mobile-nav-drawer"
                  aria-label="打开导航菜单"
                  className="hidden md:inline-flex xl:hidden min-h-11 min-w-11 items-center justify-center rounded-xl border border-line text-ink transition-colors hover:bg-canvas"
                >
                  <MenuIcon className="h-5 w-5" />
                </button>
              )}
              <div className="flex items-center gap-2.5 min-w-0">
                <span className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-xl bg-brand text-white shadow-xs">
                  <BrandLogo className="h-4 w-4" />
                </span>
                <span className="truncate text-sm font-semibold tracking-tight text-ink sm:text-base">
                  Zotero 同步服务
                </span>
              </div>
            </div>

            <div className="flex items-center gap-2.5 shrink-0">
              <span className="hidden sm:inline font-mono text-sm text-ink-muted">{me.username}</span>
              <span
                className={`inline-flex items-center rounded-md border px-2 py-0.5 text-xs font-medium ${
                  isAdmin
                    ? 'border-brand-border bg-brand-soft text-brand'
                    : 'border-line bg-canvas text-ink-muted'
                }`}
              >
                {isAdmin ? '管理员' : '普通用户'}
              </span>
              <button
                type="button"
                onClick={() => {
                  void logout();
                }}
                disabled={logoutBusy}
                className="inline-flex min-h-10 items-center justify-center gap-1.5 rounded-xl border border-line-strong bg-surface px-3 py-1.5 text-sm font-medium text-ink transition-colors hover:bg-canvas disabled:opacity-60"
              >
                <LogoutIcon className="h-4 w-4 text-ink-muted" />
                <span>{logoutBusy ? '正在退出…' : '退出'}</span>
              </button>
            </div>
          </div>
        </header>

        {/* Left Slide-Over Drawer for Tablet / Medium Viewports (md .. < xl) */}
        {isAdmin && mobileMenuOpen && (
          <div className="fixed inset-0 z-50 flex xl:hidden">
            <div
              className="fixed inset-0 bg-ink/40 backdrop-blur-[2px] animate-overlay-fade"
              aria-hidden="true"
              onClick={() => setMobileMenuOpen(false)}
            />
            <div
              id="mobile-nav-drawer"
              role="dialog"
              aria-modal="true"
              aria-label="导航菜单"
              className="relative z-10 flex h-full w-72 max-w-[82vw] flex-col border-r border-line bg-surface shadow-2xl animate-drawer-in"
            >
              <div className="flex items-center justify-between gap-3 border-b border-line px-4 py-3.5">
                <div className="flex items-center gap-2.5 min-w-0">
                  <span className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-xl bg-brand text-white">
                    <BrandLogo className="h-4 w-4" />
                  </span>
                  <div className="min-w-0">
                    <div className="truncate text-sm font-semibold text-ink">Zotero 同步服务</div>
                    <div className="font-mono text-[10px] tracking-widest text-ink-subtle uppercase">
                      WEBDAV ARCHIVE
                    </div>
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => setMobileMenuOpen(false)}
                  aria-label="关闭导航菜单"
                  className="inline-flex min-h-10 min-w-10 items-center justify-center rounded-xl text-ink-muted hover:bg-canvas hover:text-ink"
                >
                  <CloseIcon className="h-5 w-5" />
                </button>
              </div>

              <nav aria-label="侧边导航" className="flex-1 space-y-1 overflow-y-auto p-3">
                {renderSidebarNavLinks()}
              </nav>

              <div className="border-t border-line p-4 space-y-3">
                <MaintenanceStatusPill />
                <div className="surface-inset flex items-center justify-between gap-2 rounded-xl px-3 py-2.5">
                  <span className="truncate font-mono text-sm font-medium text-ink" title={me.username}>
                    {me.username}
                  </span>
                  <span className="inline-flex shrink-0 items-center rounded-md border border-brand-border bg-brand-soft px-2 py-0.5 text-[11px] font-medium text-brand">
                    管理员
                  </span>
                </div>
                <button
                  type="button"
                  onClick={() => {
                    void logout();
                  }}
                  disabled={logoutBusy}
                  className="inline-flex min-h-11 w-full items-center justify-center gap-2 rounded-xl border border-line-strong bg-surface px-3 py-2 text-sm font-medium text-ink transition-colors hover:bg-canvas disabled:opacity-60"
                >
                  <LogoutIcon className="h-4 w-4 text-ink-muted" />
                  <span>{logoutBusy ? '正在退出…' : '退出登录'}</span>
                </button>
              </div>
            </div>
          </div>
        )}

        {showAdminBanner && <MaintenanceTopBanner />}

        {logoutError && (
          <div
            role="alert"
            className="border-b border-danger-border bg-danger-soft px-4 py-2.5 text-sm text-danger md:px-6"
          >
            <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-2">
              <span>退出登录未完成：{logoutError}（当前浏览器会话可能仍有效）</span>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={() => {
                    void logout();
                  }}
                  disabled={logoutBusy}
                  className="inline-flex min-h-9 items-center rounded-md bg-danger px-3 py-1 text-xs font-medium text-white hover:bg-danger-hover disabled:opacity-60"
                >
                  {logoutBusy ? '正在重试…' : '重试退出'}
                </button>
                <button
                  type="button"
                  onClick={clearLogoutError}
                  className="inline-flex min-h-9 items-center rounded-md border border-danger-border bg-surface px-2.5 py-1 text-xs text-danger hover:bg-canvas"
                >
                  关闭提示
                </button>
              </div>
            </div>
          </div>
        )}

        {flash && (
          <div
            role="status"
            className={`border-b px-4 py-2.5 text-sm md:px-6 ${flashClasses}`}
          >
            <div className="mx-auto flex max-w-7xl items-center justify-between gap-3">
              <span>{flash.text}</span>
              <button
                type="button"
                onClick={dismissFlash}
                aria-label="关闭通知"
                className="inline-flex min-h-9 min-w-9 items-center justify-center rounded-md hover:bg-black/5"
              >
                <CloseIcon className="h-4 w-4" />
              </button>
            </div>
          </div>
        )}

        <main className={`flex-1 p-4 md:p-6 ${isAdmin ? 'pb-24 md:pb-8' : 'pb-8'}`}>
          <div className="mx-auto w-full max-w-7xl">{children}</div>
        </main>
      </div>

      {/* Fixed bottom tab bar on mobile phones (< 768px) for admins */}
      {isAdmin && (
        <nav
          aria-label="底部导航"
          className="fixed inset-x-0 bottom-0 z-30 border-t border-line bg-surface/95 backdrop-blur-md md:hidden pb-[env(safe-area-inset-bottom)]"
        >
          <div className="grid grid-cols-5 gap-0.5 px-1.5 py-1.5">
            {visibleNavItems.map((item) => {
              const active = pathname === item.to;
              const IconComponent = item.Icon;
              return (
                <Link
                  key={item.to}
                  to={item.to}
                  aria-label={item.label}
                  aria-current={active ? 'page' : undefined}
                  className={`flex min-h-12 flex-col items-center justify-center gap-0.5 rounded-xl px-1 py-1 text-[11px] leading-tight transition-colors ${
                    active
                      ? 'bg-brand-soft text-brand font-semibold'
                      : 'font-medium text-ink-muted hover:text-ink'
                  }`}
                >
                  <IconComponent className="h-5 w-5 shrink-0" />
                  <span className="truncate max-w-full">{item.shortLabel}</span>
                </Link>
              );
            })}
          </div>
        </nav>
      )}
    </div>
  );
}
