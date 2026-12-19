import { useCallback, useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react';
import { api, getSessionEpoch, isApiError, isStaleSessionError } from '../api/client';
import { CopyButton } from '../components/CopyButton';
import { RefreshIcon } from '../components/Icons';
import { Modal } from '../components/Modal';
import { SkeletonBlock } from '../components/Skeleton';
import { Link, useRouter } from '../router';
import { useSession } from '../state/session';
import type { SyncLog } from '../types/api';
import {
  describeSyncStatus,
  formatAborted,
  formatBytes,
  formatClockTime,
  formatLocalDateTime,
  formatRawBytes,
} from '../utils/format';

function parsePageLimit(raw: string | null): 50 | 100 {
  return raw === '100' ? 100 : 50;
}

export default function LogsPage() {
  const { searchParams, setSearchParams } = useRouter();
  const { usersCache, setUsersCacheData } = useSession();
  const filterId = useId();

  // Read canonical filters from URL query parameters (docs/FRONTEND.md §4.3).
  const activeUser = (searchParams.get('user') ?? '').trim();
  const activeFailuresOnly = searchParams.get('failures') === '1';
  const activeLimit = parsePageLimit(searchParams.get('limit'));

  // Local input draft for username box so typing doesn't fire a network query per keystroke;
  // synced automatically when URL changes (e.g. Back button or jumping from Overview).
  const [userDraft, setUserDraft] = useState(activeUser);
  useEffect(() => {
    setUserDraft(activeUser);
  }, [activeUser]);

  const [entries, setEntries] = useState<SyncLog[] | null>(null);
  const [nextBeforeId, setNextBeforeId] = useState<number>(0);
  const [loadingFirstPage, setLoadingFirstPage] = useState(true);
  const [refreshingFirstPage, setRefreshingFirstPage] = useState(false);
  const [firstPageError, setFirstPageError] = useState<string | null>(null);
  const [lastUpdatedAt, setLastUpdatedAt] = useState<number | null>(null);

  const [loadingMore, setLoadingMore] = useState(false);
  const [loadMoreError, setLoadMoreError] = useState<string | null>(null);

  const [selectedEntry, setSelectedEntry] = useState<SyncLog | null>(null);
  const pathCodeRef = useRef<HTMLElement | null>(null);
  const reqIdCodeRef = useRef<HTMLElement | null>(null);

  // Sequence + AbortController to cancel or ignore late responses when switching filters.
  const requestSeqRef = useRef(0);
  const activeAbortRef = useRef<AbortController | null>(null);

  // Load account roster once in background for username autocomplete suggestions.
  useEffect(() => {
    if (usersCache.data !== null) {
      return;
    }
    const startEpoch = getSessionEpoch();
    void api
      .listUsers()
      .then((res) => {
        if (getSessionEpoch() === startEpoch) {
          setUsersCacheData(res.users);
        }
      })
      .catch(() => undefined);
  }, [usersCache.data, setUsersCacheData]);

  const fetchFirstPage = useCallback(
    async (userFilter: string, failuresOnly: boolean, limit: 50 | 100, keepExistingOnRefresh: boolean) => {
      activeAbortRef.current?.abort();
      const controller = new AbortController();
      activeAbortRef.current = controller;
      requestSeqRef.current += 1;
      const mySeq = requestSeqRef.current;
      const startEpoch = getSessionEpoch();

      setLoadMoreError(null);
      setLoadingMore(false);
      if (keepExistingOnRefresh) {
        setRefreshingFirstPage(true);
      } else {
        setLoadingFirstPage(true);
        setEntries(null);
        setNextBeforeId(0);
      }

      try {
        const page = await api.logs(
          {
            user: userFilter || undefined,
            failures: failuresOnly,
            limit,
          },
          controller.signal,
        );
        if (mySeq !== requestSeqRef.current || getSessionEpoch() !== startEpoch) {
          return;
        }
        setEntries(page.entries);
        setNextBeforeId(page.next_before_id);
        setFirstPageError(null);
        setLastUpdatedAt(Date.now());
      } catch (err) {
        if (
          mySeq !== requestSeqRef.current ||
          isStaleSessionError(err) ||
          getSessionEpoch() !== startEpoch
        ) {
          return;
        }
        setFirstPageError(isApiError(err) ? err.message : '读取同步日志失败');
      } finally {
        if (mySeq === requestSeqRef.current && getSessionEpoch() === startEpoch) {
          setLoadingFirstPage(false);
          setRefreshingFirstPage(false);
        }
      }
    },
    [],
  );

  // Trigger page-1 fetch whenever URL filter params change.
  useEffect(() => {
    void fetchFirstPage(activeUser, activeFailuresOnly, activeLimit, false);
    return () => {
      activeAbortRef.current?.abort();
    };
  }, [activeUser, activeFailuresOnly, activeLimit, fetchFirstPage]);

  const applyUrlFilters = (
    nextUser: string,
    nextFailures: boolean,
    nextLimit: 50 | 100,
  ): void => {
    const cleanUser = nextUser.trim();
    const params = new URLSearchParams();
    if (cleanUser !== '') {
      params.set('user', cleanUser);
    }
    if (nextFailures) {
      params.set('failures', '1');
    }
    if (nextLimit !== 50) {
      params.set('limit', String(nextLimit));
    } else {
      params.set('limit', '50');
    }

    const currentComparable = new URLSearchParams(searchParams);
    if (!currentComparable.has('limit')) {
      currentComparable.set('limit', '50');
    }
    if (params.toString() === currentComparable.toString()) {
      // Same filter: manual refresh back to page 1.
      void fetchFirstPage(cleanUser, nextFailures, nextLimit, entries !== null);
      return;
    }
    setSearchParams(params, { replace: false, preserveScroll: false });
  };

  const handleFilterFormSubmit = (event: FormEvent<HTMLFormElement>): void => {
    event.preventDefault();
    applyUrlFilters(userDraft, activeFailuresOnly, activeLimit);
  };

  const handleClearFilters = (): void => {
    setUserDraft('');
    const params = new URLSearchParams();
    params.set('limit', String(activeLimit));
    setSearchParams(params, { replace: false, preserveScroll: false });
  };

  const handleLoadMore = async (): Promise<void> => {
    if (loadingMore || nextBeforeId <= 0 || entries === null) {
      return;
    }
    const mySeq = requestSeqRef.current;
    const startEpoch = getSessionEpoch();
    const cursorToFetch = nextBeforeId;

    setLoadingMore(true);
    setLoadMoreError(null);
    try {
      const page = await api.logs({
        user: activeUser || undefined,
        failures: activeFailuresOnly,
        before_id: cursorToFetch,
        limit: activeLimit,
      });
      if (mySeq !== requestSeqRef.current || getSessionEpoch() !== startEpoch) {
        return;
      }
      // Deduplicate by request_id + created_at in case anything overlaps, and handle empty final page cleanly.
      setEntries((prev) => (prev ? [...prev, ...page.entries] : page.entries));
      setNextBeforeId(page.next_before_id);
      setLastUpdatedAt(Date.now());
    } catch (err) {
      if (
        mySeq !== requestSeqRef.current ||
        isStaleSessionError(err) ||
        getSessionEpoch() !== startEpoch
      ) {
        return;
      }
      // Retain existing rows and original nextBeforeId cursor on failure (docs/FRONTEND.md §4.3).
      setLoadMoreError(isApiError(err) ? err.message : '加载更早记录失败，请重试');
    } finally {
      if (mySeq === requestSeqRef.current && getSessionEpoch() === startEpoch) {
        setLoadingMore(false);
      }
    }
  };

  const knownUsernames = useMemo(
    () => (usersCache.data ? usersCache.data.map((u) => u.username) : []),
    [usersCache.data],
  );

  const hasActiveFilter = activeUser !== '' || activeFailuresOnly;

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight text-ink">同步日志</h1>
          <p className="mt-1 text-sm text-ink-muted">
            按时间倒序排查已认证 WebDAV 请求、状态码与传输中断记录（默认手动刷新，避免阅读时列表跳动）。
          </p>
        </div>

        <div className="flex items-center gap-2.5">
          {lastUpdatedAt !== null && (
            <span className="font-mono text-xs text-ink-subtle">
              更新于 {formatClockTime(lastUpdatedAt)}
            </span>
          )}
          <button
            type="button"
            onClick={() => {
              void fetchFirstPage(activeUser, activeFailuresOnly, activeLimit, entries !== null);
            }}
            disabled={loadingFirstPage || refreshingFirstPage}
            className="inline-flex min-h-11 items-center gap-1.5 rounded-lg border border-line-strong bg-surface px-3.5 py-2 text-sm font-medium text-ink hover:bg-canvas disabled:opacity-60"
          >
            <RefreshIcon className="h-4 w-4" />
            <span>{refreshingFirstPage ? '正在刷新…' : '刷新'}</span>
          </button>
        </div>
      </div>

      {/* Filter Bar */}
      <form
        onSubmit={handleFilterFormSubmit}
        className="surface-card rounded-2xl p-3.5 md:p-4"
      >
        <div className="flex flex-wrap items-end gap-3">
          <div className="min-w-[190px] flex-1 max-w-xs">
            <label htmlFor={`${filterId}-user`} className="block text-xs font-medium text-ink-muted">
              按账号筛选
            </label>
            <input
              id={`${filterId}-user`}
              type="text"
              list={`${filterId}-user-list`}
              value={userDraft}
              onChange={(e) => setUserDraft(e.target.value)}
              placeholder="全部账号（输入用户名）"
              className="mt-1 block min-h-11 w-full rounded-lg border border-line-strong bg-surface px-3 py-2 font-mono text-sm text-ink placeholder:font-sans placeholder:text-ink-subtle focus:border-brand"
            />
            <datalist id={`${filterId}-user-list`}>
              {knownUsernames.map((name) => (
                <option key={name} value={name} />
              ))}
            </datalist>
          </div>

          <button
            type="submit"
            className="inline-flex min-h-11 items-center justify-center rounded-lg bg-brand px-4 py-2 text-sm font-medium text-white hover:bg-brand-hover"
          >
            应用账号筛选
          </button>

          <label className="inline-flex min-h-11 items-center gap-2 rounded-lg border border-line bg-canvas px-3.5 py-2 text-sm text-ink select-none cursor-pointer">
            <input
              type="checkbox"
              checked={activeFailuresOnly}
              onChange={(e) => applyUrlFilters(userDraft, e.target.checked, activeLimit)}
              className="h-4 w-4 rounded border-line-strong text-brand"
            />
            <span>仅看失败请求（HTTP ≥ 400）</span>
          </label>

          <div>
            <label htmlFor={`${filterId}-limit`} className="block text-xs font-medium text-ink-muted">
              每页条数
            </label>
            <select
              id={`${filterId}-limit`}
              value={activeLimit}
              onChange={(e) => {
                const nextLim = e.target.value === '100' ? 100 : 50;
                applyUrlFilters(userDraft, activeFailuresOnly, nextLim);
              }}
              className="mt-1 block min-h-11 rounded-lg border border-line-strong bg-surface px-3 py-2 font-mono text-sm text-ink focus:border-brand"
            >
              <option value={50}>50 条 / 页</option>
              <option value={100}>100 条 / 页</option>
            </select>
          </div>

          {hasActiveFilter && (
            <button
              type="button"
              onClick={handleClearFilters}
              className="inline-flex min-h-11 items-center px-2.5 text-xs font-medium text-brand hover:underline"
            >
              清除筛选
            </button>
          )}
        </div>
      </form>

      {firstPageError && entries !== null && (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-warn-border bg-warn-soft px-4 py-3 text-sm text-warn"
        >
          <span>
            刷新失败（已保留 {formatClockTime(lastUpdatedAt)} 的列表）：{firstPageError}
          </span>
          <button
            type="button"
            onClick={() => {
              void fetchFirstPage(activeUser, activeFailuresOnly, activeLimit, true);
            }}
            className="inline-flex min-h-9 items-center rounded-md border border-warn-border bg-surface px-3 py-1 text-xs font-medium text-warn"
          >
            重新加载
          </button>
        </div>
      )}

      {/* Main Log Table / List */}
      {loadingFirstPage && entries === null ? (
        <div className="surface-card rounded-2xl p-6 space-y-3" aria-busy="true">
          <SkeletonBlock className="h-11 w-full" />
          <SkeletonBlock className="h-11 w-full" />
          <SkeletonBlock className="h-11 w-full" />
          <SkeletonBlock className="h-11 w-full" />
        </div>
      ) : firstPageError && entries === null ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-danger-border bg-danger-soft px-4 py-4 text-sm text-danger"
        >
          <span>无法读取同步日志：{firstPageError}</span>
          <button
            type="button"
            onClick={() => {
              void fetchFirstPage(activeUser, activeFailuresOnly, activeLimit, false);
            }}
            className="inline-flex min-h-10 items-center rounded-lg bg-danger px-4 py-2 text-xs font-medium text-white hover:bg-danger-hover"
          >
            重新加载
          </button>
        </div>
      ) : entries !== null && entries.length === 0 ? (
        <div className="surface-card rounded-2xl px-4 py-12 text-center space-y-3">
          <p className="text-sm text-ink-muted">
            {hasActiveFilter ? '当前筛选无匹配记录' : '还没有同步记录'}
          </p>
          {hasActiveFilter && (
            <button
              type="button"
              onClick={handleClearFilters}
              className="inline-flex min-h-10 items-center rounded-lg border border-line-strong bg-surface px-4 py-2 text-xs font-medium text-brand hover:bg-canvas"
            >
              清除筛选
            </button>
          )}
        </div>
      ) : (
        entries !== null && (
          <div className="space-y-4">
            {/* Wide & Medium (>= 768px) Table */}
            <div className="hidden md:block surface-card rounded-2xl overflow-clip">
              <div className="overflow-x-auto">
                <table className="w-full border-collapse text-left text-sm">
                  <thead className="border-b border-line bg-canvas-subtle/80 text-xs font-semibold text-ink-muted">
                    <tr>
                      <th scope="col" className="px-4 py-3 whitespace-nowrap">本地时间</th>
                      <th scope="col" className="px-3 py-3 whitespace-nowrap">账号</th>
                      <th scope="col" className="px-3 py-3 whitespace-nowrap">方法</th>
                      <th scope="col" className="px-3 py-3">请求路径</th>
                      <th scope="col" className="px-3 py-3 whitespace-nowrap">状态码</th>
                      <th scope="col" className="hidden xl:table-cell px-3 py-3 text-right whitespace-nowrap">
                        字节数
                      </th>
                      <th scope="col" className="hidden xl:table-cell px-3 py-3 text-right whitespace-nowrap">
                        耗时
                      </th>
                      <th scope="col" className="hidden xl:table-cell px-3 py-3 whitespace-nowrap">
                        中断状态
                      </th>
                      <th scope="col" className="px-4 py-3 text-right whitespace-nowrap">详情</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-line">
                    {entries.map((entry, idx) => {
                      const diag = describeSyncStatus(entry.status_code);
                      const abortedInfo = formatAborted(entry.aborted);

                      const statusBadge =
                        diag.tone === 'ok'
                          ? 'border-ok-border bg-ok-soft text-ok'
                          : diag.tone === 'danger'
                            ? 'border-danger-border bg-danger-soft text-danger'
                            : 'border-warn-border bg-warn-soft text-warn';

                      const abortedBadge =
                        abortedInfo.tone === 'danger'
                          ? 'border-danger-border bg-danger-soft text-danger'
                          : abortedInfo.tone === 'ok'
                            ? 'border-ok-border bg-ok-soft text-ok'
                            : 'border-line bg-canvas text-ink-muted';

                      return (
                        <tr
                          key={`${entry.request_id}-${idx}`}
                          className="transition-colors hover:bg-canvas/70 align-middle"
                        >
                          <td className="px-4 py-2.5 font-mono text-xs text-ink whitespace-nowrap">
                            {formatLocalDateTime(entry.created_at)}
                          </td>
                          <td className="px-3 py-2.5 font-mono font-medium text-ink whitespace-nowrap">
                            {entry.username}
                          </td>
                          <td className="px-3 py-2.5 whitespace-nowrap">
                            <span className="rounded bg-canvas px-1.5 py-0.5 font-mono text-xs font-medium text-ink">
                              {entry.method}
                            </span>
                          </td>
                          <td className="px-3 py-2.5 max-w-[260px] xl:max-w-[360px]">
                            <div className="truncate font-mono text-xs text-ink" title={entry.path}>
                              {entry.path}
                            </div>
                          </td>
                          <td className="px-3 py-2.5 whitespace-nowrap">
                            <span
                              className={`inline-flex items-center rounded border px-2 py-0.5 font-mono text-xs font-medium ${statusBadge}`}
                            >
                              {diag.label}
                            </span>
                          </td>
                          <td className="hidden xl:table-cell px-3 py-2.5 text-right font-mono text-xs tabular-nums whitespace-nowrap">
                            {formatBytes(entry.file_size)}
                          </td>
                          <td className="hidden xl:table-cell px-3 py-2.5 text-right font-mono text-xs tabular-nums whitespace-nowrap">
                            {entry.latency_ms} ms
                          </td>
                          <td className="hidden xl:table-cell px-3 py-2.5 whitespace-nowrap">
                            <span
                              className={`inline-flex items-center rounded border px-2 py-0.5 text-xs font-medium ${abortedBadge}`}
                            >
                              {abortedInfo.label}
                            </span>
                          </td>
                          <td className="px-4 py-2.5 text-right whitespace-nowrap">
                            <button
                              type="button"
                              onClick={() => setSelectedEntry(entry)}
                              aria-label={`查看请求 ${entry.request_id} 详情`}
                              className="inline-flex min-h-10 items-center rounded-lg border border-line-strong bg-surface px-3 py-1 text-xs font-medium text-brand hover:bg-canvas"
                            >
                              详情
                            </button>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </div>

            {/* Narrow (< 768px) Two-line Summary Cards */}
            <ul className="md:hidden space-y-2.5">
              {entries.map((entry, idx) => {
                const diag = describeSyncStatus(entry.status_code);
                const statusBadge =
                  diag.tone === 'ok'
                    ? 'border-ok-border bg-ok-soft text-ok'
                    : diag.tone === 'danger'
                      ? 'border-danger-border bg-danger-soft text-danger'
                      : 'border-warn-border bg-warn-soft text-warn';

                return (
                  <li
                    key={`${entry.request_id}-${idx}`}
                    className="surface-card rounded-2xl p-3.5 space-y-2"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                      <div className="flex items-center gap-2">
                        <span className="font-mono text-ink-muted">
                          {formatLocalDateTime(entry.created_at)}
                        </span>
                        <span className="font-mono font-semibold text-ink">{entry.username}</span>
                        <span className="rounded bg-canvas px-1.5 py-0.5 font-mono font-medium text-ink">
                          {entry.method}
                        </span>
                      </div>
                      <span
                        className={`rounded border px-2 py-0.5 font-mono text-xs font-medium ${statusBadge}`}
                      >
                        {diag.label}
                      </span>
                    </div>

                    <div className="flex items-center justify-between gap-2">
                      <span className="min-w-0 flex-1 truncate font-mono text-xs text-ink-muted">
                        {entry.path}
                      </span>
                      <button
                        type="button"
                        onClick={() => setSelectedEntry(entry)}
                        aria-label={`查看请求 ${entry.request_id} 详情`}
                        className="inline-flex min-h-11 shrink-0 items-center rounded-lg border border-brand-border bg-brand-soft px-3.5 py-1.5 text-xs font-semibold text-brand"
                      >
                        详情
                      </button>
                    </div>
                  </li>
                );
              })}
            </ul>

            {/* Cursor Pagination Footer */}
            <div className="flex flex-col items-center justify-center gap-2 pt-2">
              {loadMoreError && (
                <div
                  role="alert"
                  className="rounded-lg border border-danger-border bg-danger-soft px-3.5 py-2 text-xs text-danger"
                >
                  {loadMoreError}
                </div>
              )}

              {nextBeforeId > 0 ? (
                <button
                  type="button"
                  onClick={() => {
                    void handleLoadMore();
                  }}
                  disabled={loadingMore}
                  className="inline-flex min-h-11 items-center justify-center rounded-lg border border-line-strong bg-surface px-6 py-2 text-sm font-medium text-ink hover:bg-canvas disabled:opacity-60"
                >
                  {loadingMore ? '正在加载更早记录…' : '加载更多'}
                </button>
              ) : (
                <p className="text-xs text-ink-muted py-2">已加载全部记录</p>
              )}
            </div>
          </div>
        )
      )}

      {/* Log Entry Detail Modal */}
      <Modal
        open={selectedEntry !== null}
        title="同步请求详情"
        onClose={() => setSelectedEntry(null)}
      >
        {selectedEntry && (() => {
          const diag = describeSyncStatus(selectedEntry.status_code);
          const abortedInfo = formatAborted(selectedEntry.aborted);

          return (
            <div className="space-y-4 text-sm">
              {diag.hint && (
                <div className="rounded-lg border border-warn-border bg-warn-soft px-3.5 py-2.5 text-xs text-warn">
                  诊断建议：{diag.hint}
                </div>
              )}

              <div className="space-y-1.5">
                <div className="text-xs font-medium text-ink-muted">完整请求路径</div>
                <div className="flex flex-wrap items-center gap-2 rounded-lg border border-line bg-canvas p-2.5">
                  <code
                    ref={pathCodeRef}
                    className="min-w-0 flex-1 font-mono text-xs break-all text-ink select-all"
                  >
                    {selectedEntry.path}
                  </code>
                  <CopyButton
                    value={selectedEntry.path}
                    label="复制路径"
                    fallbackSelectElement={() => pathCodeRef.current}
                  />
                </div>
              </div>

              <div className="space-y-1.5">
                <div className="text-xs font-medium text-ink-muted">请求 ID（与服务端 JSON 日志对应）</div>
                <div className="flex flex-wrap items-center gap-2 rounded-lg border border-line bg-canvas p-2.5">
                  <code
                    ref={reqIdCodeRef}
                    className="min-w-0 flex-1 font-mono text-xs break-all text-ink select-all"
                  >
                    {selectedEntry.request_id}
                  </code>
                  <CopyButton
                    value={selectedEntry.request_id}
                    label="复制 ID"
                    fallbackSelectElement={() => reqIdCodeRef.current}
                  />
                </div>
              </div>

              <dl className="divide-y divide-line rounded-lg border border-line bg-canvas/60 text-xs sm:text-sm">
                <div className="flex justify-between gap-2 px-3.5 py-2.5">
                  <dt className="text-ink-muted">账号</dt>
                  <dd className="font-mono font-semibold text-ink">{selectedEntry.username}</dd>
                </div>
                <div className="flex justify-between gap-2 px-3.5 py-2.5">
                  <dt className="text-ink-muted">方法 / 状态码</dt>
                  <dd className="font-mono">
                    {selectedEntry.method} · {diag.label}
                  </dd>
                </div>
                <div className="flex justify-between gap-2 px-3.5 py-2.5">
                  <dt className="text-ink-muted">中断标记（aborted）</dt>
                  <dd className="font-medium">{abortedInfo.label}</dd>
                </div>
                <div className="flex justify-between gap-2 px-3.5 py-2.5">
                  <dt className="text-ink-muted">传输字节数</dt>
                  <dd className="text-right font-mono">
                    {formatBytes(selectedEntry.file_size)}（{formatRawBytes(selectedEntry.file_size)}）
                  </dd>
                </div>
                <div className="flex justify-between gap-2 px-3.5 py-2.5">
                  <dt className="text-ink-muted">请求耗时</dt>
                  <dd className="font-mono">{selectedEntry.latency_ms} ms</dd>
                </div>
                <div className="flex justify-between gap-2 px-3.5 py-2.5">
                  <dt className="text-ink-muted">客户端 IP</dt>
                  <dd className="font-mono">{selectedEntry.client_ip}</dd>
                </div>
                <div className="flex justify-between gap-2 px-3.5 py-2.5">
                  <dt className="text-ink-muted">本地时间</dt>
                  <dd className="font-mono">{formatLocalDateTime(selectedEntry.created_at)}</dd>
                </div>
                <div className="flex justify-between gap-2 px-3.5 py-2.5">
                  <dt className="text-ink-muted">UTC 时间</dt>
                  <dd className="font-mono">{selectedEntry.created_at}</dd>
                </div>
              </dl>

              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-3">
                <Link
                  to={`/admin/users?q=${encodeURIComponent(selectedEntry.username)}`}
                  className="inline-flex min-h-11 items-center rounded-lg bg-brand-soft px-4 py-2 text-xs font-semibold text-brand hover:bg-brand-soft/80"
                >
                  查看账号（{selectedEntry.username}）
                </Link>
                <button
                  type="button"
                  onClick={() => setSelectedEntry(null)}
                  className="inline-flex min-h-11 items-center rounded-lg border border-line-strong bg-surface px-4 py-2 text-xs font-medium text-ink hover:bg-canvas"
                >
                  关闭
                </button>
              </div>
            </div>
          );
        })()}
      </Modal>
    </div>
  );
}
