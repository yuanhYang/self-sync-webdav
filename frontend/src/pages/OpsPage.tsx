import { useEffect, useId, useRef, useState, type FormEvent } from 'react';
import { api, isApiError } from '../api/client';
import { ConfirmModal } from '../components/ConfirmModal';
import { CopyButton } from '../components/CopyButton';
import { RefreshIcon } from '../components/Icons';
import { useSession } from '../state/session';
import type { BackupResult } from '../types/api';
import {
  formatBytes,
  formatClockTime,
  formatDurationMs,
  formatRawBytes,
} from '../utils/format';

function isAbsoluteTargetPath(value: string): boolean {
  const trimmed = value.trim();
  return trimmed.startsWith('/') || /^[A-Za-z]:[\\/]/.test(trimmed);
}

export default function OpsPage() {
  const { maintenance, refreshMaintenance, applyMaintenanceState } = useSession();
  const formId = useId();

  // Manual maintenance action states
  const [confirmEnterOpen, setConfirmEnterOpen] = useState(false);
  const [maintBusyAction, setMaintBusyAction] = useState<'enter' | 'exit' | null>(null);
  const [maintActionError, setMaintActionError] = useState<string | null>(null);
  const [maintActionNotice, setMaintActionNotice] = useState<string | null>(null);

  // Hot backup form & execution states
  const [destination, setDestination] = useState('');
  const [copyAttachments, setCopyAttachments] = useState(false);
  const [backupValidationError, setBackupValidationError] = useState<string | null>(null);
  const [confirmBackupOpen, setConfirmBackupOpen] = useState(false);

  const [backupRunning, setBackupRunning] = useState(false);
  const [backupElapsedSec, setBackupElapsedSec] = useState(0);
  const [backupResult, setBackupResult] = useState<BackupResult | null>(null);
  const [backupError, setBackupError] = useState<string | null>(null);
  const [backupUncertainWarning, setBackupUncertainWarning] = useState(false);

  const dbPathCodeRef = useRef<HTMLElement | null>(null);

  // Elapsed timer while a backup request is waiting for drain + snapshot completion.
  useEffect(() => {
    if (!backupRunning) {
      setBackupElapsedSec(0);
      return undefined;
    }
    const startedAt = Date.now();
    const timer = window.setInterval(() => {
      setBackupElapsedSec(Math.floor((Date.now() - startedAt) / 1000));
    }, 500);
    return () => window.clearInterval(timer);
  }, [backupRunning]);

  const handleEnterMaintenance = async (): Promise<void> => {
    if (maintBusyAction !== null) {
      return;
    }
    setMaintBusyAction('enter');
    setMaintActionError(null);
    setMaintActionNotice(null);
    try {
      const res = await api.setMaintenance('enter');
      applyMaintenanceState(res.state);
      setConfirmEnterOpen(false);
      setMaintActionNotice('已进入手动维护模式：新的业务写入已暂停，现有附件读取与查询保持开放。');
    } catch (err) {
      const msg = isApiError(err) ? err.message : '进入维护模式失败，请稍后重试';
      setMaintActionError(msg);
      await refreshMaintenance();
    } finally {
      setMaintBusyAction(null);
    }
  };

  const handleExitMaintenance = async (): Promise<void> => {
    if (maintBusyAction !== null) {
      return;
    }
    setMaintBusyAction('exit');
    setMaintActionError(null);
    setMaintActionNotice(null);
    try {
      const res = await api.setMaintenance('exit');
      applyMaintenanceState(res.state);
      setMaintActionNotice('已退出维护模式，服务已恢复接受写入。');
    } catch (err) {
      if (isApiError(err) && err.status === 409) {
        setMaintActionError(
          '当前仍有热备份正在进行或正在排空写入，暂时无法手动退出维护窗口。已刷新维护状态。',
        );
      } else {
        setMaintActionError(isApiError(err) ? err.message : '退出维护模式失败');
      }
      await refreshMaintenance();
    } finally {
      setMaintBusyAction(null);
    }
  };

  const handleOpenBackupConfirm = (event: FormEvent<HTMLFormElement>): void => {
    event.preventDefault();
    if (backupRunning) {
      return;
    }
    const cleanDest = destination.trim();
    if (!isAbsoluteTargetPath(cleanDest)) {
      setBackupValidationError('请输入容器内可写的绝对路径，例如 /backup/2026-11-30-01');
      return;
    }
    if (cleanDest === '/data' || cleanDest.startsWith('/data/')) {
      setBackupValidationError('备份目标路径不能等于或位于数据目录（/data）内');
      return;
    }
    setBackupValidationError(null);
    setBackupError(null);
    setConfirmBackupOpen(true);
  };

  const executeBackup = async (): Promise<void> => {
    if (backupRunning) {
      return;
    }
    const cleanDest = destination.trim();
    setConfirmBackupOpen(false);
    setBackupRunning(true);
    setBackupError(null);
    setBackupUncertainWarning(false);

    // Poll maintenance status shortly after starting so draining/maintenance window reflects in UI.
    const pollKick = window.setTimeout(() => {
      void refreshMaintenance();
    }, 400);

    try {
      const res = await api.createBackup({
        destination: cleanDest,
        copy_attachments: copyAttachments,
      });
      setBackupResult(res);
      await refreshMaintenance();
    } catch (err) {
      if (isApiError(err)) {
        if (err.isNetworkError) {
          setBackupUncertainWarning(true);
        } else {
          setBackupError(err.message);
        }
      } else {
        setBackupUncertainWarning(true);
      }
      await refreshMaintenance();
    } finally {
      window.clearTimeout(pollKick);
      setBackupRunning(false);
    }
  };

  const currentState = maintenance.state;
  const canEnterMaintenance =
    currentState === 'active' && !backupRunning && maintBusyAction === null;
  const canExitMaintenance =
    currentState === 'maintenance' && !backupRunning && maintBusyAction === null;
  const canSubmitBackup =
    (currentState === 'active' || currentState === null) && !backupRunning && maintBusyAction === null;

  const stateBadge =
    currentState === 'active'
      ? { text: 'active · 接受写入', cls: 'border-ok-border bg-ok-soft text-ok' }
      : currentState === 'draining'
        ? { text: 'draining · 排空写入中', cls: 'border-warn-border bg-warn-soft text-warn' }
        : currentState === 'maintenance'
          ? { text: 'maintenance · 写入已暂停', cls: 'border-warn-border bg-warn-soft text-warn' }
          : { text: '状态待读取', cls: 'border-line bg-canvas text-ink-muted' };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight text-ink">运维与备份</h1>
          <p className="mt-1 text-sm text-ink-muted">
            控制写入维护闸门，或执行一致性热备份（SQLite <code className="font-mono">VACUUM INTO</code> 及可选附件树复制）。
          </p>
        </div>

        <button
          type="button"
          onClick={() => {
            void refreshMaintenance();
          }}
          disabled={maintenance.loading}
          className="inline-flex min-h-11 items-center gap-1.5 rounded-lg border border-line-strong bg-surface px-3.5 py-2 text-sm font-medium text-ink hover:bg-canvas disabled:opacity-60"
        >
          <RefreshIcon className="h-4 w-4" />
          <span>{maintenance.loading ? '正在刷新…' : '刷新维护状态'}</span>
        </button>
      </div>

      {/* Wide >= 1200px: Maintenance card & Backup form side-by-side
          Narrow < 768px: Maintenance status -> Backup form -> Execution result */}
      <div className="grid grid-cols-1 gap-6 xl:grid-cols-2 items-start">
        {/* 1. Maintenance Gate Card */}
        <section
          aria-labelledby="ops-maint-heading"
          className="surface-card rounded-2xl p-5 md:p-6 space-y-4"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 id="ops-maint-heading" className="text-lg font-semibold text-ink">
              写入维护窗口
            </h2>
            <span className={`inline-flex items-center rounded-md border px-2.5 py-0.5 font-mono text-xs font-medium ${stateBadge.cls}`}>
              {stateBadge.text}
            </span>
          </div>

          <div className="rounded-lg border border-line bg-canvas/70 p-3.5 text-sm text-ink space-y-1.5 leading-relaxed">
            {currentState === 'active' && (
              <p>
                当前服务正常接受 WebDAV 上传、删除、账号变更与凭据轮换。您可手动进入维护模式，或直接在右侧创建热备份。
              </p>
            )}
            {currentState === 'draining' && (
              <p className="text-warn font-medium">
                正在等待已开始的写入完成（排空中）。新的业务写入、新备份与退出维护暂时禁用，页面正以 3 秒间隔更新状态。
              </p>
            )}
            {currentState === 'maintenance' && (
              <p className="text-warn font-medium">
                写入已暂停，已有附件下载、PROPFIND、登录、退出与后台查询仍正常可用。若为手动进入的维护，可点击下方按钮恢复开放。
              </p>
            )}
            {currentState === null && (
              <p className="text-ink-muted">
                {maintenance.error
                  ? `维护状态暂不可用：${maintenance.error}`
                  : '正在读取当前维护状态…'}
              </p>
            )}
            {maintenance.updatedAt !== null && (
              <div className="font-mono text-xs text-ink-subtle">
                上次读取时间：{formatClockTime(maintenance.updatedAt)}
              </div>
            )}
          </div>

          {maintActionNotice && (
            <div
              role="status"
              className="rounded-lg border border-ok-border bg-ok-soft px-3.5 py-2.5 text-sm text-ok"
            >
              {maintActionNotice}
            </div>
          )}

          {maintActionError && !confirmEnterOpen && (
            <div
              role="alert"
              className="rounded-lg border border-danger-border bg-danger-soft px-3.5 py-2.5 text-sm text-danger"
            >
              {maintActionError}
            </div>
          )}

          <div className="flex flex-wrap items-center gap-3 pt-1">
            <button
              type="button"
              onClick={() => {
                setMaintActionError(null);
                setConfirmEnterOpen(true);
              }}
              disabled={!canEnterMaintenance}
              className="inline-flex min-h-11 items-center justify-center rounded-lg border border-line-strong bg-surface px-4 py-2 text-sm font-medium text-ink hover:bg-canvas disabled:opacity-50"
            >
              进入维护
            </button>

            <button
              type="button"
              onClick={() => {
                void handleExitMaintenance();
              }}
              disabled={!canExitMaintenance}
              className="inline-flex min-h-11 items-center justify-center rounded-lg bg-brand px-4 py-2 text-sm font-medium text-white hover:bg-brand-hover disabled:opacity-50"
            >
              {maintBusyAction === 'exit' ? '正在退出维护…' : '退出维护'}
            </button>
          </div>
        </section>

        {/* 2. Hot Backup Form Card */}
        <section
          aria-labelledby="ops-backup-heading"
          className="surface-card rounded-2xl p-5 md:p-6 space-y-4"
        >
          <div>
            <h2 id="ops-backup-heading" className="text-lg font-semibold text-ink">
              创建一致性热备份
            </h2>
            <p className="mt-1 text-xs text-ink-muted leading-relaxed">
              服务端会自动排空并暂停写入，执行 SQLite <code className="font-mono">VACUUM INTO</code> 快照后自动恢复开放写入，无需手动提前进入维护。
            </p>
          </div>

          <form onSubmit={handleOpenBackupConfirm} noValidate className="space-y-4">
            <div>
              <label htmlFor={`${formId}-dest`} className="block text-sm font-medium text-ink">
                目标绝对路径（容器内路径，位于数据目录之外）
              </label>
              <input
                id={`${formId}-dest`}
                type="text"
                required
                spellCheck={false}
                value={destination}
                onChange={(e) => {
                  setDestination(e.target.value);
                  setBackupValidationError(null);
                }}
                disabled={backupRunning}
                placeholder="/backup/2026-11-30-01"
                className="mt-1.5 block min-h-11 w-full rounded-lg border border-line-strong bg-surface px-3.5 py-2 font-mono text-sm text-ink placeholder:text-ink-subtle focus:border-brand disabled:bg-canvas"
              />
              <p className="mt-1.5 text-xs text-ink-muted leading-relaxed">
                每次备份请指定一个新的空子目录（不得已含 <code className="font-mono">database.sqlite</code> 或 <code className="font-mono">attachments</code>）。部署时需将备份卷挂载到容器该路径并赋予 UID <code className="font-mono">10001</code> 写权限（默认 Compose 仅挂载了 <code className="font-mono">/data</code>）。
              </p>
            </div>

            <label className="flex items-start gap-2.5 rounded-lg border border-line bg-canvas/60 p-3 text-sm text-ink cursor-pointer">
              <input
                type="checkbox"
                checked={copyAttachments}
                onChange={(e) => setCopyAttachments(e.target.checked)}
                disabled={backupRunning}
                className="mt-1 h-4 w-4 rounded border-line-strong text-brand"
              />
              <span>
                <span className="font-medium">同时复制附件（copy_attachments）</span>
                <span className="block text-xs text-ink-muted">
                  勾选后在同一一致性窗口内复制全部已提交的 Zotero 附件目录树；大库耗时与磁盘占用取决于附件总量。
                </span>
              </span>
            </label>

            {backupValidationError && (
              <div
                role="alert"
                className="rounded-lg border border-danger-border bg-danger-soft px-3.5 py-2.5 text-sm text-danger"
              >
                {backupValidationError}
              </div>
            )}

            <button
              type="submit"
              disabled={!canSubmitBackup}
              className="inline-flex min-h-11 w-full sm:w-auto items-center justify-center rounded-lg bg-brand px-5 py-2.5 text-sm font-medium text-white hover:bg-brand-hover disabled:opacity-50"
            >
              {backupRunning ? '正在执行热备份…' : '创建备份'}
            </button>
          </form>
        </section>
      </div>

      {/* 3. Execution Progress / Result / Error Section */}
      {(backupRunning || backupResult || backupError || backupUncertainWarning) && (
        <section
          aria-labelledby="ops-result-heading"
          className="surface-card rounded-2xl p-5 md:p-6 space-y-4"
        >
          <h2 id="ops-result-heading" className="text-lg font-semibold text-ink">
            备份执行结果
          </h2>

          {backupRunning && (
            <div role="status" aria-live="polite" className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
                <span className="font-medium text-brand">
                  正在排空在途写入并生成一致性快照，请保持页面连接…
                </span>
                <span className="font-mono text-xs text-ink-muted">
                  已等待 {backupElapsedSec} 秒
                </span>
              </div>
              <div className="h-2.5 w-full overflow-hidden rounded-full bg-brand-soft">
                <div className="h-full w-2/5 rounded-full bg-brand animate-indeterminate" />
              </div>
            </div>
          )}

          {backupUncertainWarning && !backupRunning && (
            <div
              role="alert"
              className="rounded-lg border border-warn-border bg-warn-soft p-4 text-sm text-warn space-y-2"
            >
              <div className="font-semibold">连接已中断，备份结果待核实</div>
              <p className="leading-relaxed">
                浏览器在等待备份响应期间断开了连接。系统已为您刷新维护状态，但<strong>维护状态恢复为 active 只能证明写入已重新开放，不能据此宣布备份成功</strong>。请运维人员登录宿主机核对目标目录（
                <code className="font-mono">{destination.trim()}</code>
                ）下快照文件的完整性，切勿盲目向同一路径重复发起请求。
              </p>
            </div>
          )}

          {backupError && !backupRunning && (
            <div
              role="alert"
              className="rounded-lg border border-danger-border bg-danger-soft px-4 py-3 text-sm text-danger"
            >
              备份未成功：{backupError}
            </div>
          )}

          {backupResult && !backupRunning && (
            <div className="space-y-4">
              <div className="rounded-lg border border-ok-border bg-ok-soft px-3.5 py-2.5 text-sm font-medium text-ok">
                热备份已完成，写入窗口已恢复开放。
              </div>

              <div className="space-y-1.5">
                <div className="text-xs font-medium text-ink-muted">数据库快照路径</div>
                <div className="flex flex-wrap items-center gap-2 rounded-lg border border-line bg-canvas p-2.5">
                  <code
                    ref={dbPathCodeRef}
                    className="min-w-0 flex-1 font-mono text-xs break-all text-ink select-all"
                  >
                    {backupResult.database_path}
                  </code>
                  <CopyButton
                    value={backupResult.database_path}
                    label="复制路径"
                    fallbackSelectElement={() => dbPathCodeRef.current}
                  />
                </div>
              </div>

              {backupResult.manifest_path && (
                <div className="space-y-1.5">
                  <div className="text-xs font-medium text-ink-muted">SHA-256 校验清单</div>
                  <code className="block select-all break-all rounded-lg border border-line bg-canvas p-2.5 font-mono text-xs">
                    {backupResult.manifest_path}
                  </code>
                </div>
              )}
              <dl className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
                <div className="surface-inset rounded-xl px-4 py-3">
                  <dt className="text-xs font-medium text-ink-muted">复制附件文件数</dt>
                  <dd className="mt-1.5 font-mono text-lg font-semibold tracking-tight tabular-nums text-ink">
                    {backupResult.attachment_files}
                  </dd>
                </div>
                <div
                  className="surface-inset rounded-xl px-4 py-3"
                  title={formatRawBytes(backupResult.attachment_bytes)}
                >
                  <dt className="text-xs font-medium text-ink-muted">复制附件字节数</dt>
                  <dd className="mt-1.5 font-mono text-lg font-semibold tracking-tight tabular-nums text-ink">
                    {formatBytes(backupResult.attachment_bytes)}
                  </dd>
                </div>
                <div className="surface-inset rounded-xl px-4 py-3">
                  <dt className="text-xs font-medium text-ink-muted">备份总耗时</dt>
                  <dd className="mt-1.5 font-mono text-lg font-semibold tracking-tight tabular-nums text-ink">
                    {formatDurationMs(backupResult.duration_ms)}
                  </dd>
                </div>
                <div className="surface-inset rounded-xl px-4 py-3">
                  <dt className="text-xs font-medium text-ink-muted">暂停写入时长</dt>
                  <dd className="mt-1.5 font-mono text-lg font-semibold tracking-tight tabular-nums text-ink">
                    {formatDurationMs(backupResult.writes_paused_ms)}
                  </dd>
                </div>
              </dl>
            </div>
          )}
        </section>
      )}

      {/* Confirm Enter Maintenance Modal */}
      <ConfirmModal
        open={confirmEnterOpen}
        title="确认进入手动维护模式"
        description={
          <div className="space-y-2 text-sm">
            <p>进入维护后，服务端将停止接纳新的 WebDAV 上传/删除、账号修改及密码轮换请求（返回 HTTP 503 与 Retry-After），并等待当前在途上传完成。</p>
            <p className="text-ink-muted">
              已有附件下载、目录查询、网页登录与退出不受影响。维护完成后请回到本页点击「退出维护」。
            </p>
          </div>
        }
        confirmLabel="确认进入维护"
        busyLabel="正在等待在途写入排空…"
        tone="danger"
        busy={maintBusyAction === 'enter'}
        error={maintActionError}
        onConfirm={() => {
          void handleEnterMaintenance();
        }}
        onClose={() => {
          if (maintBusyAction === null) {
            setConfirmEnterOpen(false);
            setMaintActionError(null);
          }
        }}
      />

      {/* Confirm Create Backup Modal */}
      <ConfirmModal
        open={confirmBackupOpen}
        title="确认创建一致性热备份"
        description={
          <div className="space-y-2.5 text-sm">
            <div className="rounded-lg border border-line bg-canvas p-3 space-y-1">
              <div>
                <span className="text-ink-muted">目标路径：</span>
                <code className="font-mono font-semibold break-all text-ink">
                  {destination.trim()}
                </code>
              </div>
              <div>
                <span className="text-ink-muted">同时复制附件：</span>
                <strong className="text-ink">{copyAttachments ? '是（复制数据库与全部已提交附件）' : '否（仅快照 SQLite 数据库）'}</strong>
              </div>
            </div>
            <p className="text-warn font-medium">
              影响说明：备份期间暂停写入。服务端会自动等待在途写入排空后生成快照，完成后自动重新开放写入。
            </p>
          </div>
        }
        confirmLabel="开始热备份"
        busyLabel="正在启动…"
        tone="primary"
        busy={backupRunning}
        onConfirm={() => {
          void executeBackup();
        }}
        onClose={() => {
          if (!backupRunning) {
            setConfirmBackupOpen(false);
          }
        }}
      />
    </div>
  );
}
