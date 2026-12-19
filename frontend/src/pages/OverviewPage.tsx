import { useCallback, useEffect, useMemo, useState } from 'react';
import { api, getSessionEpoch, isApiError, isStaleSessionError } from '../api/client';
import { GlobalBudgetBar } from '../components/CapacityBar';
import { RefreshIcon } from '../components/Icons';
import { SkeletonBlock } from '../components/Skeleton';
import { useVisibilityPoll } from '../hooks/useVisibilityPoll';
import { Link } from '../router';
import { useSession } from '../state/session';
import {
  formatBytes,
  formatClockTime,
  formatRawBytes,
} from '../utils/format';

export default function OverviewPage() {
  const { me, overviewCache, setOverviewCacheData } = useSession();
  const [davGuideDismissed, setDavGuideDismissed] = useState(false);

  const [overviewLoading, setOverviewLoading] = useState<boolean>(() => overviewCache.data === null);
  const [overviewRefreshing, setOverviewRefreshing] = useState(false);
  const [overviewError, setOverviewError] = useState<string | null>(null);

  const loadOverview = useCallback(
    async (isBackground: boolean): Promise<void> => {
      const startEpoch = getSessionEpoch();
      if (isBackground) {
        setOverviewRefreshing(true);
      } else {
        setOverviewLoading(true);
      }
      try {
        const res = await api.overview();
        if (getSessionEpoch() !== startEpoch) {
          return;
        }
        setOverviewCacheData(res);
        setOverviewError(null);
      } catch (err) {
        if (isStaleSessionError(err) || getSessionEpoch() !== startEpoch) {
          return;
        }
        setOverviewError(isApiError(err) ? err.message : '存储总览读取失败');
      } finally {
        if (getSessionEpoch() === startEpoch) {
          setOverviewLoading(false);
          setOverviewRefreshing(false);
        }
      }
    },
    [setOverviewCacheData],
  );

  useEffect(() => {
    void loadOverview(overviewCache.data !== null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // Poll every 30s while visible per docs/FRONTEND.md §5.
  useVisibilityPoll(
    async () => {
      await loadOverview(true);
    },
    30_000,
    true,
  );

  const overview = overviewCache.data;

  // Sort accounts by used_bytes DESC, ties by username ASC (docs/FRONTEND.md §4.1).
  const rankedAccounts = useMemo(() => {
    if (!overview) {
      return [];
    }
    return [...overview.accounts].sort(
      (a, b) => b.used_bytes - a.used_bytes || a.username.localeCompare(b.username),
    );
  }, [overview]);

  const anyBusy = overviewRefreshing;

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight text-ink">存储总览</h1>
          <p className="mt-1 text-sm text-ink-muted">
            查看全局存储预算、在途上传预留、各账号空间排行与待处理扩容申请。
          </p>
        </div>

        <div className="flex items-center gap-2.5">
          {overviewCache.updatedAt !== null && (
            <span className="font-mono text-xs text-ink-subtle">
              更新于 {formatClockTime(overviewCache.updatedAt)}
            </span>
          )}
          <button
            type="button"
            onClick={() => {
              void loadOverview(overview !== null);
            }}
            disabled={anyBusy}
            className="inline-flex min-h-11 items-center gap-1.5 rounded-lg border border-line-strong bg-surface px-3.5 py-2 text-sm font-medium text-ink hover:bg-canvas disabled:opacity-60"
          >
            <RefreshIcon className="h-4 w-4" />
            <span>{anyBusy ? '正在刷新…' : '刷新'}</span>
          </button>
        </div>
      </div>

      {/* Global Budget & 3-segment capacity bar */}
      <section
        aria-labelledby="overview-budget-heading"
        className="surface-card rounded-2xl p-5 md:p-6 space-y-5"
      >
        {overviewLoading && !overview ? (
          <div className="space-y-4" aria-busy="true">
            <SkeletonBlock className="h-8 w-64" />
            <SkeletonBlock className="h-4 w-full" />
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <SkeletonBlock className="h-20" />
              <SkeletonBlock className="h-20" />
              <SkeletonBlock className="h-20" />
            </div>
          </div>
        ) : overview ? (
          <>
            {me && !me.has_dav_password && !davGuideDismissed && (
        <div
          role="status"
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-brand-border bg-brand-soft px-4 py-3 text-sm text-ink"
        >
          <span>
            当前管理员账号尚未签发 <strong>WebDAV 专用密码</strong>，若需在本机或移动端 Zotero 同步附件，请先前往生成连接凭据。
          </span>
          <div className="flex items-center gap-2.5">
            <Link
              to="/me"
              className="inline-flex min-h-9 items-center rounded-lg bg-brand px-3 py-1.5 text-xs font-medium text-white hover:bg-brand-hover"
            >
              前往「我的接入」
            </Link>
            <button
              type="button"
              onClick={() => setDavGuideDismissed(true)}
              className="text-xs font-medium text-ink-muted hover:text-ink underline"
            >
              暂不提示
            </button>
          </div>
        </div>
      )}

      {overviewError && (
              <div
                role="alert"
                className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft px-3.5 py-2.5 text-sm text-warn"
              >
                <span>
                  刷新失败（已保留 {formatClockTime(overviewCache.updatedAt)} 的数据）：{overviewError}
                </span>
                <button
                  type="button"
                  onClick={() => {
                    void loadOverview(true);
                  }}
                  className="inline-flex min-h-9 items-center rounded-md border border-warn-border bg-surface px-3 py-1 text-xs font-medium text-warn hover:bg-canvas"
                >
                  重新加载
                </button>
              </div>
            )}

            <div className="flex flex-wrap items-baseline justify-between gap-4">
              <div className="space-y-1.5">
                <h2 id="overview-budget-heading" className="text-xs font-semibold tracking-wider text-ink-muted uppercase">
                  全局剩余预算 / 总预算
                </h2>
                <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
                  <span
                    className="font-mono text-3xl sm:text-4xl font-bold tracking-tight tabular-nums text-ink"
                    title={formatRawBytes(overview.remaining_budget_bytes)}
                  >
                    {formatBytes(overview.remaining_budget_bytes)}
                  </span>
                  <span className="text-sm text-ink-muted">
                    剩余 / 总计{' '}
                    <span
                      className="font-mono font-semibold tabular-nums text-ink"
                      title={formatRawBytes(overview.total_quota_bytes)}
                    >
                      {formatBytes(overview.total_quota_bytes)}
                    </span>
                  </span>
                </div>
              </div>
              <p className="text-xs text-ink-muted max-w-md leading-relaxed">
                剩余预算表示应用配额额度；物理磁盘实时可用空间与最小安全余量（MIN_FREE_BYTES）同样会约束上传。
              </p>
            </div>

            <GlobalBudgetBar
              totalQuotaBytes={overview.total_quota_bytes}
              usedBytes={overview.used_bytes}
              reservedBytes={overview.reserved_bytes}
              remainingBudgetBytes={overview.remaining_budget_bytes}
            />
          </>
        ) : (
          <div
            role="alert"
            className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-danger-border bg-danger-soft px-4 py-3 text-sm text-danger"
          >
            <span>无法加载全局存储总览：{overviewError ?? '未知错误'}</span>
            <button
              type="button"
              onClick={() => {
                void loadOverview(false);
              }}
              className="inline-flex min-h-9 items-center rounded-md bg-danger px-3 py-1.5 text-xs font-medium text-white hover:bg-danger-hover"
            >
              重新加载
            </button>
          </div>
        )}
      </section>

      {(overview?.pending_quota_requests ?? 0) > 0 && (
        <Link
          to="/admin/users?panel=quota"
          className="flex items-center justify-between gap-3 rounded-2xl border border-brand-border bg-brand-soft/75 px-5 py-3.5 text-sm font-medium text-brand transition-colors hover:bg-brand-soft"
        >
          <span>{overview?.pending_quota_requests} 条扩容申请待处理 →</span>
        </Link>
      )}
      <div>
        {/* Account Usage Ranking */}
        <section
          aria-labelledby="overview-ranking-heading"
          className="surface-card rounded-2xl p-5 md:p-6 space-y-4"
        >
          <div className="flex items-center justify-between gap-2">
            <div>
              <h2 id="overview-ranking-heading" className="text-lg font-semibold text-ink">
                账号空间排行
              </h2>
              <p className="text-xs text-ink-muted">点击账号查看该账号的同步日志记录</p>
            </div>
            <Link to="/admin/users" className="text-sm font-medium text-brand hover:underline">
              管理账号
            </Link>
          </div>

          {overviewLoading && !overview ? (
            <div className="space-y-3" aria-busy="true">
              <SkeletonBlock className="h-12 w-full" />
              <SkeletonBlock className="h-12 w-full" />
              <SkeletonBlock className="h-12 w-full" />
            </div>
          ) : overview ? (
            rankedAccounts.length === 0 ? (
              <p className="py-8 text-center text-sm text-ink-muted">暂无账号记录</p>
            ) : (
              <div className="divide-y divide-line border-t border-line">
                {rankedAccounts.map((acc) => {
                  const ratio = acc.quota_bytes > 0 ? acc.used_bytes / acc.quota_bytes : 0;
                  const pct = Math.min(100, Math.max(0, ratio * 100));
                  const over = acc.used_bytes > acc.quota_bytes;
                  const full = acc.quota_bytes > 0 && acc.used_bytes === acc.quota_bytes;
                  const warn = !over && !full && ratio > 0.85;
                  const barTone = over || full ? 'bg-danger' : warn ? 'bg-warn' : 'bg-brand';

                  return (
                    <div key={acc.username} className="py-3 -mx-2 px-2 rounded-xl transition-colors hover:bg-canvas/70 space-y-1.5">
                      <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
                        <div className="flex items-center gap-2">
                          <Link
                            to={`/admin/logs?user=${encodeURIComponent(acc.username)}`}
                            className="font-mono font-semibold text-brand hover:underline"
                          >
                            {acc.username}
                          </Link>
                          {(over || full) && (
                            <span className="rounded-full border border-danger-border bg-danger-soft px-2 py-0.5 text-[11px] font-medium text-danger">
                              {over ? '已超额' : '已满'}
                            </span>
                          )}
                          {warn && (
                            <span className="rounded-full border border-warn-border bg-warn-soft px-2 py-0.5 text-[11px] font-medium text-warn">
                              &gt;85%
                            </span>
                          )}
                        </div>
                        <div className="font-mono text-xs text-ink tabular-nums">
                          {formatBytes(acc.used_bytes)} / {formatBytes(acc.quota_bytes)}
                        </div>
                      </div>
                      <div className="h-1.5 w-full overflow-hidden rounded-full bg-canvas-subtle">
                        <div
                          className={`h-full rounded-full ${barTone}`}
                          style={{ width: `${pct.toFixed(2)}%` }}
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            )
          ) : (
            <p className="py-6 text-sm text-ink-muted">存储总览暂不可用，请点击上方重试。</p>
          )}
        </section>

        <Link to="/admin/logs" className="inline-block mt-4 text-sm text-brand hover:underline">查看请求日志 →</Link>
      </div>
    </div>
  );
}
