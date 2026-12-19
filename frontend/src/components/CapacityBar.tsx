import { accountQuotaState, formatBytes, formatRawBytes } from '../utils/format';

export interface AccountCapacityBarProps {
  usedBytes: number | null;
  quotaBytes: number | null;
  compact?: boolean;
}

export function AccountCapacityBar({
  usedBytes,
  quotaBytes,
  compact = false,
}: AccountCapacityBarProps) {
  if (usedBytes === null || quotaBytes === null || quotaBytes <= 0) {
    return (
      <div className="space-y-1.5">
        <div className="flex items-baseline justify-between gap-2 text-sm">
          <span className="text-ink-muted">空间用量</span>
          <span className="font-mono text-ink">—</span>
        </div>
        <div className="h-2.5 w-full overflow-hidden rounded-full bg-canvas-subtle ring-1 ring-inset ring-ink/5" />
      </div>
    );
  }

  const ratio = usedBytes / quotaBytes;
  const clampedPercent = Math.min(100, Math.max(0, ratio * 100));
  const state = accountQuotaState(usedBytes, quotaBytes);
  const urgent = state === 'low' || state === 'full' || state === 'over';

  const barColor = urgent ? 'bg-danger' : state === 'near' ? 'bg-warn' : 'bg-ok';
  const statusText = {
    unknown: '—',
    over: `已超额 ${formatBytes(usedBytes - quotaBytes)}`,
    full: '空间已用满',
    low: '剩余不足 5%',
    near: '超过 85% 预警',
    normal: '正常',
  }[state];

  const statusToneClass =
    urgent
      ? 'text-danger bg-danger-soft border-danger-border'
      : state === 'near'
        ? 'text-warn bg-warn-soft border-warn-border'
        : 'text-ok bg-ok-soft border-ok-border';

  return (
    <div className={compact ? 'space-y-1.5' : 'space-y-2.5'}>
      <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
        <span
          className="font-mono tabular-nums text-ink"
          title={`${formatRawBytes(usedBytes)} / ${formatRawBytes(quotaBytes)}`}
        >
          {formatBytes(usedBytes)} / {formatBytes(quotaBytes)}
        </span>
        <span
          className={`inline-flex items-center rounded-full border px-2.5 py-0.5 text-xs font-medium ${statusToneClass}`}
        >
          {statusText}
        </span>
      </div>
      <div
        className={`${compact ? 'h-2' : 'h-3'} w-full overflow-hidden rounded-full bg-canvas-subtle ring-1 ring-inset ring-ink/5`}
        role="progressbar"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(clampedPercent)}
        aria-label="空间使用率"
      >
        <div
          className={`h-full rounded-full transition-all duration-200 ${barColor}`}
          style={{ width: `${clampedPercent.toFixed(2)}%` }}
        />
      </div>
    </div>
  );
}

export interface GlobalBudgetBarProps {
  totalQuotaBytes: number;
  usedBytes: number;
  reservedBytes: number;
  remainingBudgetBytes: number;
}

const GAUGE_TICKS = ['0%', '25%', '50%', '75%', '100%'] as const;

export function GlobalBudgetBar({
  totalQuotaBytes,
  usedBytes,
  reservedBytes,
  remainingBudgetBytes,
}: GlobalBudgetBarProps) {
  const occupied = usedBytes + reservedBytes;
  const overBudgetBytes = occupied > totalQuotaBytes ? occupied - totalQuotaBytes : 0;
  const denominator = Math.max(totalQuotaBytes, occupied, 1);

  const usedPct = Math.min(100, (usedBytes / denominator) * 100);
  const reservedPct = Math.min(100 - usedPct, (reservedBytes / denominator) * 100);
  const remainingPct = Math.max(0, 100 - usedPct - reservedPct);

  return (
    <div className="space-y-4">
      {overBudgetBytes > 0 && (
        <div
          role="alert"
          className="rounded-xl border border-danger-border bg-danger-soft px-4 py-3 text-sm text-danger"
        >
          当前已提交与在途预留之和已超出应用总预算{' '}
          <span className="font-mono font-semibold">
            {formatBytes(overBudgetBytes)}（{formatRawBytes(overBudgetBytes)}）
          </span>
          。进度条已限制在 100%，新上传将被拒绝直至空间释放或上调总预算。
        </div>
      )}

      <div className="space-y-1.5">
        <div
          className="flex h-3.5 w-full overflow-hidden rounded-full bg-canvas-subtle ring-1 ring-inset ring-ink/5"
          role="img"
          aria-label={`全局存储容量条：已提交 ${formatBytes(usedBytes)}，在途预留 ${formatBytes(reservedBytes)}，剩余预算 ${formatBytes(remainingBudgetBytes)}`}
        >
          {usedPct > 0 && (
            <div
              className="h-full bg-brand transition-all duration-200"
              style={{ width: `${usedPct.toFixed(3)}%` }}
              title={`已提交: ${formatRawBytes(usedBytes)}`}
            />
          )}
          {reservedPct > 0 && (
            <div
              className="h-full bg-warn transition-all duration-200"
              style={{ width: `${reservedPct.toFixed(3)}%` }}
              title={`在途预留: ${formatRawBytes(reservedBytes)}`}
            />
          )}
          {remainingPct > 0 && (
            <div
              className="h-full bg-ok/20 transition-all duration-200"
              style={{ width: `${remainingPct.toFixed(3)}%` }}
              title={`剩余预算: ${formatRawBytes(remainingBudgetBytes)}`}
            />
          )}
        </div>

        <div
          aria-hidden="true"
          className="flex items-center justify-between px-0.5 font-mono text-[11px] text-ink-subtle select-none"
        >
          {GAUGE_TICKS.map((tick) => (
            <span key={tick} className="flex flex-col items-center gap-0.5">
              <span className="h-1 w-px bg-line-strong" />
              <span>{tick}</span>
            </span>
          ))}
        </div>
      </div>

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <div
          className="surface-inset rounded-xl px-4 py-3"
          title={formatRawBytes(usedBytes)}
        >
          <div className="flex items-center gap-2 text-xs font-medium text-ink-muted">
            <span className="h-2.5 w-2.5 rounded-full bg-brand" aria-hidden="true" />
            <span>已提交附件</span>
          </div>
          <div className="mt-1.5 font-mono text-lg font-semibold tracking-tight text-ink">
            {formatBytes(usedBytes)}
          </div>
        </div>

        <div
          className="surface-inset rounded-xl px-4 py-3"
          title={formatRawBytes(reservedBytes)}
        >
          <div className="flex items-center gap-2 text-xs font-medium text-ink-muted">
            <span className="h-2.5 w-2.5 rounded-full bg-warn" aria-hidden="true" />
            <span>在途上传预留</span>
          </div>
          <div className="mt-1.5 font-mono text-lg font-semibold tracking-tight text-ink">
            {formatBytes(reservedBytes)}
          </div>
        </div>

        <div
          className="surface-inset rounded-xl px-4 py-3"
          title={formatRawBytes(remainingBudgetBytes)}
        >
          <div className="flex items-center gap-2 text-xs font-medium text-ink-muted">
            <span className="h-2.5 w-2.5 rounded-full bg-ok" aria-hidden="true" />
            <span>剩余应用预算</span>
          </div>
          <div className="mt-1.5 font-mono text-lg font-semibold tracking-tight text-ok">
            {formatBytes(remainingBudgetBytes)}
          </div>
        </div>
      </div>
    </div>
  );
}
