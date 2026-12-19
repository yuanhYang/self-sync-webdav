export type QuotaUnit = 'MB' | 'GB';

export function accountQuotaState(usedBytes: number, quotaBytes: number) {
  if (quotaBytes <= 0) return 'unknown';
  if (usedBytes > quotaBytes) return 'over';
  if (usedBytes === quotaBytes) return 'full';
  if (quotaBytes - usedBytes < quotaBytes / 20) return 'low';
  if (usedBytes / quotaBytes > 0.85) return 'near';
  return 'normal';
}

const SI_UNITS = ['B', 'KB', 'MB', 'GB', 'TB'] as const;

const USERNAME_PATTERN = /^[a-z0-9][a-z0-9_-]{0,63}$/;

/**
 * Formats byte counts using decimal SI units (1 MB = 1,000,000 B, 1 GB = 1,000,000,000 B)
 * to match backend TOTAL_QUOTA_BYTES (200,000,000,000 = 200 GB) and 50 MB = 50,000,000 B.
 * Unloaded values render as "—" per docs/FRONTEND.md §2.2.
 */
export function formatBytes(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined || !Number.isFinite(bytes)) {
    return '—';
  }
  if (bytes === 0) {
    return '0 B';
  }
  const sign = bytes < 0 ? '-' : '';
  let abs = Math.abs(bytes);
  let unitIndex = 0;
  while (abs >= 1000 && unitIndex < SI_UNITS.length - 1) {
    abs /= 1000;
    unitIndex += 1;
  }
  const unit = SI_UNITS[unitIndex] ?? 'B';
  if (unitIndex === 0) {
    return `${sign}${Math.round(abs)} ${unit}`;
  }
  const fixed = abs >= 100 ? abs.toFixed(1) : abs.toFixed(2);
  const trimmed = fixed.replace(/\.0+$/, '').replace(/(\.\d*[1-9])0+$/, '$1');
  return `${sign}${trimmed} ${unit}`;
}

export function formatRawBytes(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined || !Number.isFinite(bytes)) {
    return '—';
  }
  return `${Math.round(bytes).toLocaleString('en-US')} B`;
}

export function quotaMultiplier(unit: QuotaUnit): number {
  return unit === 'GB' ? 1_000_000_000 : 1_000_000;
}

export interface ParsedQuota {
  ok: boolean;
  bytes: number;
  error?: string;
}

/**
 * Converts decimal input + MB/GB to a positive safe integer of bytes.
 * Example: "50" + "MB" -> 50,000,000.
 */
export function parseQuotaInput(rawAmount: string, unit: QuotaUnit): ParsedQuota {
  const trimmed = rawAmount.trim();
  if (trimmed === '') {
    return { ok: false, bytes: 0, error: '请输入配额数值' };
  }
  if (!/^\d+(\.\d+)?$/.test(trimmed)) {
    return { ok: false, bytes: 0, error: '配额必须是大于 0 的数字' };
  }
  const numeric = Number(trimmed);
  if (!Number.isFinite(numeric) || numeric <= 0) {
    return { ok: false, bytes: 0, error: '配额必须是正数' };
  }
  const rawBytes = numeric * quotaMultiplier(unit);
  const rounded = Math.round(rawBytes);
  if (Math.abs(rawBytes - rounded) > 1e-4) {
    return { ok: false, bytes: 0, error: '小数位数过多，无法折算为整数字节' };
  }
  if (!Number.isSafeInteger(rounded) || rounded <= 0) {
    return { ok: false, bytes: 0, error: '配额超出安全整数范围' };
  }
  return { ok: true, bytes: rounded };
}

export function bytesToQuotaDraft(quotaBytes: number): { amount: string; unit: QuotaUnit } {
  if (quotaBytes >= 1_000_000_000 && quotaBytes % 10_000_000 === 0) {
    return {
      amount: String(quotaBytes / 1_000_000_000),
      unit: 'GB',
    };
  }
  return {
    amount: String(quotaBytes / 1_000_000),
    unit: 'MB',
  };
}

export function isValidUsername(username: string): boolean {
  return (
    USERNAME_PATTERN.test(username) &&
    !username.includes('/') &&
    !username.includes('\\') &&
    !username.includes(':') &&
    !username.endsWith('.') &&
    !username.endsWith(' ')
  );
}

export function utf8ByteLength(value: string): number {
  return new TextEncoder().encode(value).length;
}

export function validateOptionalWebPassword(password: string): string | null {
  if (password === '') {
    return null;
  }
  const bytes = utf8ByteLength(password);
  if (bytes < 12 || bytes > 72) {
    return `网页密码长度须为 12–72 字节（当前 ${bytes} 字节）`;
  }
  return null;
}

export function validateRequiredWebPassword(password: string): string | null {
  const bytes = utf8ByteLength(password);
  if (bytes < 12 || bytes > 72) {
    return `网页密码长度须为 12–72 字节（当前 ${bytes} 字节）`;
  }
  return null;
}

function zoteroDavPath(davUrl: string): string {
  const path = davUrl.startsWith('/') ? davUrl : `/${davUrl}`;
  return path.replace(/\/+$/, '');
}

export function expandDavUrl(davUrl: string, origin?: string): string {
  const base = origin ?? (typeof window !== 'undefined' ? window.location.origin : '');
  return `${base}${zoteroDavPath(davUrl)}`;
}

export function davHostAndPath(davUrl: string, host?: string): string {
  const resolvedHost = host ?? (typeof window !== 'undefined' ? window.location.host : '');
  return `${resolvedHost}${zoteroDavPath(davUrl)}`;
}

const localDateTimeFormatter = new Intl.DateTimeFormat('zh-CN', {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: false,
});

const localShortTimeFormatter = new Intl.DateTimeFormat('zh-CN', {
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: false,
});

export function formatLocalDateTime(rfc3339: string): string {
  const parsed = new Date(rfc3339);
  if (Number.isNaN(parsed.getTime())) {
    return rfc3339;
  }
  return localDateTimeFormatter.format(parsed);
}

export function formatClockTime(timestampMs: number | null): string {
  if (timestampMs === null) {
    return '—';
  }
  return localShortTimeFormatter.format(new Date(timestampMs));
}

export function formatDurationMs(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) {
    return '—';
  }
  if (ms < 1000) {
    return `${Math.round(ms)} ms`;
  }
  const seconds = ms / 1000;
  return `${seconds.toFixed(seconds >= 10 ? 1 : 2)} s (${Math.round(ms)} ms)`;
}

export type StatusTone = 'ok' | 'warn' | 'danger' | 'neutral';

export function formatAborted(aborted: boolean | null): { label: string; tone: StatusTone } {
  if (aborted === true) {
    return { label: '已中断', tone: 'danger' };
  }
  if (aborted === false) {
    return { label: '未中断', tone: 'ok' };
  }
  return { label: '未知', tone: 'neutral' };
}

export interface SyncStatusDiagnostic {
  label: string;
  tone: StatusTone;
  hint: string | null;
}

export function describeSyncStatus(statusCode: number): SyncStatusDiagnostic {
  if (statusCode >= 200 && statusCode < 300) {
    return { label: `${statusCode} 成功`, tone: 'ok', hint: null };
  }
  if (statusCode === 507) {
    return {
      label: '507 空间不足',
      tone: 'danger',
      hint: '检查个人配额、全局剩余预算及物理磁盘安全余量',
    };
  }
  if (statusCode === 408) {
    return {
      label: '408 请求超时',
      tone: 'warn',
      hint: '检查上传时长与网络速率（受 REQUEST_READ_TIMEOUT 约束）',
    };
  }
  if (statusCode === 413) {
    return {
      label: '413 文件超限',
      tone: 'warn',
      hint: '单个附件超出单次上传上限（MAX_UPLOAD_BYTES）',
    };
  }
  if (statusCode === 401 || statusCode === 403) {
    return {
      label: `${statusCode} 认证/权限拒绝`,
      tone: 'danger',
      hint: '检查 WebDAV 专用密码、账号启用状态及请求路径前缀',
    };
  }
  if (statusCode === 412) {
    return {
      label: '412 条件不满足',
      tone: 'warn',
      hint: '客户端条件请求（If-Match / If-None-Match）未命中',
    };
  }
  if (statusCode === 429) {
    return {
      label: '429 请求过频',
      tone: 'warn',
      hint: '触发 IP 速率限制，客户端稍后将重试',
    };
  }
  if (statusCode === 503) {
    return {
      label: '503 暂不可用',
      tone: 'warn',
      hint: '可能处于维护/热备份窗口或密码校验繁忙',
    };
  }
  if (statusCode >= 400 && statusCode < 500) {
    return {
      label: `${statusCode} 客户端错误`,
      tone: 'warn',
      hint: statusCode === 404 ? '目标文件或属性尚不存在（首次探测属正常现象）' : '客户端请求未能完成或提前断开',
    };
  }
  return {
    label: `${statusCode} 服务异常`,
    tone: 'danger',
    hint: '请结合 request_id 查看服务端结构化日志排查',
  };
}
