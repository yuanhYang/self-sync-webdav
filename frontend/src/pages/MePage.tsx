import { useRef, useState } from 'react';
import { api, isApiError } from '../api/client';
import { QuotaForm } from '../components/QuotaRequests';
import { AccountCapacityBar } from '../components/CapacityBar';
import { ConfirmModal } from '../components/ConfirmModal';
import { CopyButton } from '../components/CopyButton';
import { KeyIcon, RefreshIcon } from '../components/Icons';
import { OneTimeSecretModal, type SecretPayload } from '../components/OneTimeSecretModal';
import { SkeletonBlock } from '../components/Skeleton';
import { useRetryCountdown } from '../hooks/useRetryCountdown';
import { useVisibilityPoll } from '../hooks/useVisibilityPoll';
import { useSession } from '../state/session';
import {
  accountQuotaState,
  davHostAndPath,
  expandDavUrl,
  formatBytes,
  formatClockTime,
  formatLocalDateTime,
  formatRawBytes,
} from '../utils/format';

import { ZoteroSetupGuide } from '../components/ZoteroSetupGuide';

export default function MePage() {
  const { me, refreshMe } = useSession();
  const credentialCountdown = useRetryCountdown();

  const [guideOverride, setGuideOverride] = useState<boolean | null>(null);
  const guideToggle = useRef<HTMLButtonElement>(null);
  const [issuingBusy, setIssuingBusy] = useState(false);
  const [confirmResetOpen, setConfirmResetOpen] = useState(false);
  const [credentialError, setCredentialError] = useState<string | null>(null);
  const [interruptedWarning, setInterruptedWarning] = useState(false);
  const [secretModal, setSecretModal] = useState<SecretPayload | null>(null);

  const [quotaOpen, setQuotaOpen] = useState(false);
  const [refreshBusy, setRefreshBusy] = useState(false);
  const [refreshError, setRefreshError] = useState<string | null>(null);
  const [lastRefreshedAt, setLastRefreshedAt] = useState<number>(() => Date.now());

  const urlCodeRef = useRef<HTMLElement | null>(null);
  const usernameCodeRef = useRef<HTMLElement | null>(null);
  const hostPathCodeRef = useRef<HTMLElement | null>(null);

  useVisibilityPoll(async () => {
    if (await refreshMe()) {
      setLastRefreshedAt(Date.now());
      setRefreshError(null);
    }
  }, 30_000, me !== null);

  if (!me) {
    return (
      <div className="space-y-6" aria-busy="true">
        <SkeletonBlock className="h-8 w-44" />
        <div className="grid grid-cols-1 gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(18rem,0.58fr)]">
          <SkeletonBlock className="h-80" />
          <SkeletonBlock className="h-64" />
        </div>
      </div>
    );
  }

  const fullDavUrl = expandDavUrl(me.dav_url);
  const hostAndPath = davHostAndPath(me.dav_url);
  const isHttps = window.location.protocol === 'https:';

  const handleRefreshProfile = async (): Promise<void> => {
    setRefreshBusy(true);
    setRefreshError(null);
    try {
      const updated = await refreshMe();
      if (updated) {
        setLastRefreshedAt(Date.now());
        setInterruptedWarning(false);
      }
    } catch (err) {
      setRefreshError(isApiError(err) ? err.message : '刷新个人信息失败，已保留上次读取的数据');
    } finally {
      setRefreshBusy(false);
    }
  };

  const executeIssueOrReset = async (): Promise<void> => {
    if (issuingBusy || credentialCountdown.isCoolingDown) {
      return;
    }
    setIssuingBusy(true);
    setCredentialError(null);
    setInterruptedWarning(false);

    try {
      const result = await api.issueOrResetMyDavPassword();
      const resolvedUrl = expandDavUrl(result.dav_url ?? me.dav_url);
      setConfirmResetOpen(false);
      setSecretModal({
        kind: 'dav',
        username: me.username,
        password: result.dav_password,
        fullDavUrl: resolvedUrl,
      });
      // Update profile in background so `has_dav_password` immediately reflects `true`.
      try {
        await refreshMe();
        setLastRefreshedAt(Date.now());
      } catch {
        // Keep the already-received one-time password visible even if profile refresh lags.
      }
    } catch (err) {
      if (isApiError(err)) {
        if (err.isNetworkError) {
          setConfirmResetOpen(false);
          setInterruptedWarning(true);
        } else {
          if (err.retryAfterSeconds !== null && (err.status === 429 || err.status === 503)) {
            credentialCountdown.start(err.retryAfterSeconds);
          }
          setCredentialError(err.message);
        }
      } else {
        setConfirmResetOpen(false);
        setInterruptedWarning(true);
      }
    } finally {
      setIssuingBusy(false);
    }
  };

  const usageRatio = me.quota_bytes > 0 ? me.used_bytes / me.quota_bytes : 0;
  const quotaState = accountQuotaState(me.used_bytes, me.quota_bytes);
  const hasActivity = !!me.last_transfer || me.used_bytes > 0;
  const guideExpanded = guideOverride ?? !hasActivity;
  const quotaAction = me.quota_request?.status === 'pending' ? '查看申请' : '申请扩容';

  const guide = <ZoteroSetupGuide expanded={guideExpanded} isHttps={isHttps} toggleRef={guideToggle}
    onToggle={() => setGuideOverride(!guideExpanded)} />;

  const connectionCard = (
    <section
      aria-labelledby="me-connection-heading"
      className="space-y-5 p-4 md:p-6"
    >
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        <h2 id="me-connection-heading" className="text-lg font-semibold text-ink">
          WebDAV 连接参数
        </h2>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
          <span
            className={`inline-flex items-center rounded-md border px-2.5 py-0.5 text-xs font-medium ${
              me.has_dav_password
                ? 'border-ok-border bg-ok-soft text-ok'
                : 'border-warn-border bg-warn-soft text-warn'
            }`}
          >
            WebDAV 密码：{me.has_dav_password ? '已签发' : '未签发'}
          </span>
          {!guideExpanded && (
            <button type="button" className="text-sm font-medium text-brand underline-offset-2 hover:underline"
              onClick={() => {
                setGuideOverride(true);
                guideToggle.current?.focus({ preventScroll: true });
                guideToggle.current?.scrollIntoView({ block: 'start' });
              }}>
              查看配置步骤
            </button>
          )}
        </div>
      </div>

      {/* Full DAV URL */}
      <div className="space-y-1.5">
        <div className="text-sm font-medium text-ink">WebDAV 完整地址</div>
        <div className="flex flex-wrap items-center gap-2 rounded-xl border border-line bg-canvas/85 px-3.5 py-2.5">
          <code
            ref={urlCodeRef}
            className="min-w-0 flex-1 font-mono text-sm break-all text-ink select-all"
          >
            {fullDavUrl}
          </code>
          <CopyButton
            value={fullDavUrl}
            label="复制地址"
            ariaLabel="复制 WebDAV 完整地址"
            fallbackSelectElement={() => urlCodeRef.current}
          />
        </div>
        <div className="flex flex-wrap items-center gap-x-2 text-xs text-ink-muted">
          <span>Zotero 地址栏{isHttps && <>（协议选 <strong>HTTPS</strong>）</>}</span>
          <code ref={hostPathCodeRef} className="min-w-0 rounded-md bg-canvas-subtle px-1.5 py-0.5 font-mono text-ink break-all">
            {hostAndPath}
          </code>
          <CopyButton
            value={hostAndPath}
            label="复制主机路径"
            variant="ghost"
            fallbackSelectElement={() => hostPathCodeRef.current}
          />
        </div>
        <p className="text-xs text-ink-muted">Zotero 会自动追加 <code className="font-mono">/zotero/</code>。</p>
      </div>

      {/* Username */}
      <div className="space-y-1.5">
        <div className="text-sm font-medium text-ink">用户名</div>
        <div className="flex flex-wrap items-center gap-2 rounded-xl border border-line bg-canvas/85 px-3.5 py-2.5">
          <code
            ref={usernameCodeRef}
            className="min-w-0 flex-1 font-mono text-sm break-all text-ink select-all"
          >
            {me.username}
          </code>
          <CopyButton
            value={me.username}
            label="复制用户名"
            ariaLabel="复制用户名"
            fallbackSelectElement={() => usernameCodeRef.current}
          />
        </div>
      </div>

      {/* DAV Password issuance / rotation */}
      <div className="border-t border-line pt-4 space-y-3">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="space-y-1">
            <div className="text-sm font-medium text-ink">WebDAV 专用密码</div>
            <p className="text-xs text-ink-muted max-w-prose">
              {me.has_dav_password
                ? '当前账号已签发专用密码。重置后旧密码将立即失效，请在所有同步设备上更新密码。'
                : '首次同步前请先签发 16 位随机专用密码，明文仅在生成时展示一次。'}
            </p>
          </div>

          {me.has_dav_password ? (
            <button
              type="button"
              onClick={() => {
                setCredentialError(null);
                setConfirmResetOpen(true);
              }}
              disabled={issuingBusy || credentialCountdown.isCoolingDown}
              className="inline-flex min-h-11 items-center gap-2 rounded-lg border border-line-strong bg-surface px-4 py-2 text-sm font-medium text-ink hover:bg-canvas disabled:opacity-60"
            >
              <KeyIcon className="h-4 w-4 text-brand" />
              <span>
                {credentialCountdown.isCoolingDown
                  ? `请等待 ${credentialCountdown.remainingSeconds} 秒`
                  : '重置 WebDAV 专用密码'}
              </span>
            </button>
          ) : (
            <button
              type="button"
              onClick={() => {
                void executeIssueOrReset();
              }}
              disabled={issuingBusy || credentialCountdown.isCoolingDown}
              className="inline-flex min-h-11 items-center gap-2 rounded-lg bg-brand px-4 py-2 text-sm font-medium text-white hover:bg-brand-hover disabled:opacity-60"
            >
              <KeyIcon className="h-4 w-4" />
              <span>
                {issuingBusy
                  ? '正在签发…'
                  : credentialCountdown.isCoolingDown
                    ? `请等待 ${credentialCountdown.remainingSeconds} 秒`
                    : '签发 WebDAV 专用密码'}
              </span>
            </button>
          )}
        </div>

        {interruptedWarning && (
          <div
            role="alert"
            className="rounded-lg border border-warn-border bg-warn-soft px-3.5 py-3 text-sm text-warn space-y-2"
          >
            <div>
              未收到新密码。请刷新凭据状态，如需取得可用的新密码，请再次确认重置。（刷新仅能确认是否已签发，无法找回已生成的明文。）
            </div>
            <button
              type="button"
              onClick={() => {
                void handleRefreshProfile();
              }}
              disabled={refreshBusy}
              className="inline-flex min-h-9 items-center gap-1.5 rounded-md border border-warn-border bg-surface px-3 py-1 text-xs font-medium text-warn hover:bg-canvas"
            >
              <RefreshIcon className="h-3.5 w-3.5" />
              <span>{refreshBusy ? '正在刷新…' : '刷新凭据状态'}</span>
            </button>
          </div>
        )}

        {credentialError && !confirmResetOpen && (
          <div
            role="alert"
            className="rounded-lg border border-danger-border bg-danger-soft px-3.5 py-2.5 text-sm text-danger"
          >
            {credentialError}
          </div>
        )}
      </div>
    </section>
  );

  const quotaCard = (
    <section
      aria-labelledby="me-quota-heading"
      className={`surface-card min-w-0 space-y-5 rounded-2xl p-5 md:p-6 lg:col-start-2 lg:row-start-1 ${hasActivity ? 'order-first lg:order-none' : ''}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id="me-quota-heading" className="text-lg font-semibold text-ink">个人存储空间</h2>
        <button
          type="button"
          onClick={() => setQuotaOpen(true)}
          className="inline-flex min-h-9 items-center rounded-lg border border-brand-border bg-brand-soft/60 px-3 py-1.5 text-xs font-semibold text-brand transition-colors hover:bg-brand-soft"
        >
          {quotaAction}
        </button>
      </div>
      {me.quota_request && (
        <p className="break-words text-sm text-ink-muted">
          {me.quota_request.status === 'pending' ? '扩容申请待处理' :
            me.quota_request.status === 'approved' ? '上次申请已批准 · ' + formatBytes(me.quota_request.granted_bytes) :
            '上次申请已驳回 · ' + me.quota_request.note}
        </p>
      )}
      <AccountCapacityBar usedBytes={me.used_bytes} quotaBytes={me.quota_bytes} />

      {quotaState === 'near' && (
        <div
          role="status"
          className="rounded-xl border border-warn-border bg-warn-soft px-3.5 py-2.5 text-sm text-warn"
        >
          个人配额已使用 {(usageRatio * 100).toFixed(1)}%，接近上限，请留意剩余空间。
        </div>
      )}

      <dl className="surface-inset divide-y divide-line/80 rounded-xl text-sm">
        <div className="flex items-center justify-between gap-2 px-4 py-3">
          <dt className="text-ink-muted">已提交附件</dt>
          <dd className="text-right font-mono tabular-nums font-medium text-ink" title={formatRawBytes(me.used_bytes)}>
            {formatBytes(me.used_bytes)}
          </dd>
        </div>
        <div className="flex items-center justify-between gap-2 px-4 py-3">
          <dt className="text-ink-muted">个人配额上限</dt>
          <dd className="text-right font-mono tabular-nums font-medium text-ink" title={formatRawBytes(me.quota_bytes)}>
            {formatBytes(me.quota_bytes)}
          </dd>
        </div>
        <div className="flex items-center justify-between gap-2 px-4 py-3">
          <dt className="text-ink-muted">剩余可用配额</dt>
          <dd className="text-right font-mono tabular-nums font-semibold text-ok" title={formatRawBytes(me.remaining_bytes)}>
            {formatBytes(me.remaining_bytes)}
          </dd>
        </div>
        <div className="flex items-center justify-between gap-2 px-4 py-3">
          <dt className="text-ink-muted">
            <div>活跃网页会话</div>
            <div className="text-xs text-ink-subtle">同一设备可能有多个会话</div>
          </dt>
          <dd className="text-right font-mono tabular-nums font-semibold text-ink">{me.sessions}</dd>
        </div>
      </dl>
      <p className="text-sm text-ink-muted">{me.last_transfer
        ? `最近${me.last_transfer.method === 'PUT' ? '上传' : '下载'}成功 · ${formatLocalDateTime(me.last_transfer.time)} · ${formatBytes(me.last_transfer.bytes)}`
        : '暂无近期成功附件传输记录'}</p>
    </section>
  );

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight text-ink">我的接入</h1>
          <p className="mt-1 text-sm text-ink-muted">
            {hasActivity ? '查看个人空间、最近传输和设备连接参数。' : '准备好连接参数后，按设备教程完成首次附件同步。'}
          </p>
        </div>

        <div className="flex items-center gap-2.5">
          <span className="font-mono text-xs text-ink-subtle">
            更新于 {formatClockTime(lastRefreshedAt)}
          </span>
          <button
            type="button"
            onClick={() => {
              void handleRefreshProfile();
            }}
            disabled={refreshBusy}
            className="inline-flex min-h-11 items-center gap-1.5 rounded-lg border border-line-strong bg-surface px-3.5 py-2 text-sm font-medium text-ink hover:bg-canvas disabled:opacity-60"
          >
            <RefreshIcon className="h-4 w-4" />
            <span>{refreshBusy ? '正在刷新…' : '刷新状态'}</span>
          </button>
        </div>
      </div>

      {refreshError && (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-warn-border bg-warn-soft px-4 py-3 text-sm text-warn"
        >
          <span>{refreshError}</span>
          <button
            type="button"
            onClick={() => {
              void handleRefreshProfile();
            }}
            disabled={refreshBusy}
            className="inline-flex min-h-9 items-center rounded-md border border-warn-border bg-surface px-3 py-1 text-xs font-medium text-warn hover:bg-canvas"
          >
            重新加载
          </button>
        </div>
      )}

      {(quotaState === 'low' || quotaState === 'full' || quotaState === 'over') && (
        <div role="alert" className="rounded-xl border border-danger-border bg-danger-soft px-4 py-3 text-sm text-danger">
          {quotaState === 'low' && (
            <>个人存储空间剩余不足 5%，当前可用 {formatBytes(me.remaining_bytes)}。可清理附件或申请扩容。</>
          )}
          {quotaState === 'full' && '空间已用满。新附件将无法上传，可申请扩容。'}
          {quotaState === 'over' && (
            <>当前已用空间（{formatBytes(me.used_bytes)}）已超过个人配额上限（{formatBytes(me.quota_bytes)}）。已有附件仍可下载，新附件上传将返回 507，可申请扩容或在 Zotero 中清理附件。</>
          )}
          <button className="ml-2 font-semibold underline" onClick={() => setQuotaOpen(true)}>{quotaAction}</button>
        </div>
      )}
      <div className="grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(18rem,0.58fr)]">
        <div className="surface-card min-w-0 rounded-2xl lg:col-start-1 lg:row-start-1">
          {connectionCard}
          {guide}
        </div>
        {quotaCard}
      </div>

      {quotaOpen && <QuotaForm me={me} onClose={() => setQuotaOpen(false)} onSaved={handleRefreshProfile} />}
      <ConfirmModal
        open={confirmResetOpen}
        title="确认重置 WebDAV 专用密码"
        description={
          <div className="space-y-2 text-sm">
            <p>
              重置后，账号 <strong className="font-mono">{me.username}</strong> 的<strong>旧密码将立即失效</strong>。
            </p>
            <p className="text-ink-muted">
              请在所有已配置同步的电脑、手机和平板 Zotero 客户端中更新为新生成的专用密码。
            </p>
          </div>
        }
        confirmLabel="确认重置密码"
        busyLabel="正在重置…"
        tone="danger"
        busy={issuingBusy}
        error={credentialError}
        onConfirm={() => {
          void executeIssueOrReset();
        }}
        onClose={() => {
          if (!issuingBusy) {
            setConfirmResetOpen(false);
            setCredentialError(null);
          }
        }}
      />

      <OneTimeSecretModal
        secret={secretModal}
        onAcknowledge={() => setSecretModal(null)}
      />
    </div>
  );
}
