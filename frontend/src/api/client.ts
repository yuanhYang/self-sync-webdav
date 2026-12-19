import type {
  BackupRequest,
  BackupResult,
  CreatedUser,
  DavPassword,
  Envelope,
  LoginRequest,
  LoginResult,
  LogsQueryParams,
  MaintenanceStatus,
  Me,
  Overview,
  PatchedUser,
  PatchUserRequest,
  PurgeAttachmentsRequest,
  PurgeResult,
  QuotaRequest,
  ResetWebPassword,
  ResetWebPasswordRequest,
  StatusProbe,
  SyncLogPage,
  UserList,
  CreateUserRequest,
  IssuedRegistrationInvite,
  RegisterRequest,
  RegistrationEmailRequest,
  RegistrationSettings,
  RegistrationStatus,
} from '../types/api';

export interface ApiErrorInit {
  status: number;
  code: number;
  message: string;
  retryAfterSeconds?: number | null;
  isNetworkError?: boolean;
  isGatewayNonJson?: boolean;
  probeStatus?: string;
}

export class ApiError extends Error {
  readonly status: number;
  readonly code: number;
  readonly retryAfterSeconds: number | null;
  readonly isNetworkError: boolean;
  readonly isGatewayNonJson: boolean;
  readonly probeStatus?: string;

  constructor(init: ApiErrorInit) {
    super(init.message);
    this.name = 'ApiError';
    this.status = init.status;
    this.code = init.code;
    this.retryAfterSeconds = init.retryAfterSeconds ?? null;
    this.isNetworkError = init.isNetworkError ?? false;
    this.isGatewayNonJson = init.isGatewayNonJson ?? false;
    this.probeStatus = init.probeStatus;
  }
}

export function isApiError(error: unknown): error is ApiError {
  return error instanceof ApiError;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

function isEnvelope(value: unknown): value is Envelope<unknown> {
  return (
    isRecord(value) &&
    typeof value.code === 'number' &&
    typeof value.message === 'string' &&
    'data' in value
  );
}

function extractProbeStatus(data: unknown): string | undefined {
  if (isRecord(data) && typeof data.status === 'string') {
    return data.status;
  }
  return undefined;
}

export function parseRetryAfterHeader(headerValue: string | null): number | null {
  if (!headerValue) {
    return null;
  }
  const trimmed = headerValue.trim();
  if (!/^\d+$/.test(trimmed)) {
    return null;
  }
  const seconds = Number.parseInt(trimmed, 10);
  if (!Number.isSafeInteger(seconds) || seconds <= 0) {
    return null;
  }
  return seconds;
}

// Session epoch & global 401 notification:
// Incrementing the epoch invalidates any in-flight responses from a previous identity
// and aborts tracked background controllers so stale data can never leak across accounts.
let sessionEpoch = 1;
const activeControllers = new Set<AbortController>();
const inflightGetMap = new Map<string, Promise<unknown>>();
let unauthorizedListener: (() => void) | null = null;
let suppressUnauthorizedRedirect = false;

export function getSessionEpoch(): number {
  return sessionEpoch;
}

export function bumpSessionEpoch(): number {
  sessionEpoch += 1;
  for (const controller of activeControllers) {
    controller.abort();
  }
  activeControllers.clear();
  inflightGetMap.clear();
  return sessionEpoch;
}

export function setUnauthorizedListener(listener: (() => void) | null): void {
  unauthorizedListener = listener;
}

/**
 * Temporarily suppresses automatic 401 session redirect (used when an admin resets
 * their own web password and must first save the one-time generated password).
 */
export function setSuppressUnauthorizedRedirect(suppress: boolean): void {
  suppressUnauthorizedRedirect = suppress;
}

export class StaleSessionError extends Error {
  constructor() {
    super('会话已切换，忽略过期响应');
    this.name = 'StaleSessionError';
  }
}

export function isStaleSessionError(error: unknown): error is StaleSessionError {
  return error instanceof StaleSessionError || (error instanceof DOMException && error.name === 'AbortError');
}

interface RequestOptions {
  method?: 'GET' | 'POST' | 'PATCH' | 'DELETE';
  body?: unknown;
  signal?: AbortSignal;
  /** Skip triggering the global session-expired redirect on 401 (e.g. login or initial /me probe). */
  skipAuthRedirect?: boolean;
  /** Do not abort or reject on session epoch change (used for public probes). */
  ignoreSessionEpoch?: boolean;
}

export interface ApiResponseMeta<T> {
  status: number;
  data: T;
  epoch: number;
}

async function requestWithMeta<T>(path: string, options: RequestOptions = {}): Promise<ApiResponseMeta<T>> {
  const method = options.method ?? 'GET';
  const startEpoch = sessionEpoch;
  const controller = new AbortController();
  if (!options.ignoreSessionEpoch) {
    activeControllers.add(controller);
  }

  const onExternalAbort = (): void => {
    controller.abort();
  };
  if (options.signal) {
    if (options.signal.aborted) {
      controller.abort();
    } else {
      options.signal.addEventListener('abort', onExternalAbort, { once: true });
    }
  }

  const headers: Record<string, string> = {
    Accept: 'application/json',
  };
  let serializedBody: string | undefined;
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json';
    serializedBody = JSON.stringify(options.body);
  }

  let response: Response;
  try {
    response = await fetch(path, {
      method,
      credentials: 'same-origin',
      headers,
      body: serializedBody,
      signal: controller.signal,
    });
  } catch (err) {
    activeControllers.delete(controller);
    options.signal?.removeEventListener('abort', onExternalAbort);
    if (!options.ignoreSessionEpoch && sessionEpoch !== startEpoch) {
      throw new StaleSessionError();
    }
    if (err instanceof DOMException && err.name === 'AbortError') {
      throw err;
    }
    throw new ApiError({
      status: 0,
      code: 0,
      message: '暂时无法连接服务器，请检查网络或服务状态',
      isNetworkError: true,
    });
  }

  activeControllers.delete(controller);
  options.signal?.removeEventListener('abort', onExternalAbort);

  if (!options.ignoreSessionEpoch && sessionEpoch !== startEpoch) {
    throw new StaleSessionError();
  }

  const retryAfterSeconds = parseRetryAfterHeader(response.headers.get('Retry-After'));
  const contentType = response.headers.get('Content-Type') ?? '';
  const isJsonContent = contentType.toLowerCase().includes('application/json');

  let rawText = '';
  try {
    rawText = await response.text();
  } catch {
    throw new ApiError({
      status: response.status,
      code: response.status || 0,
      message: `读取服务响应失败 (HTTP ${response.status})`,
      retryAfterSeconds,
      isNetworkError: true,
    });
  }

  if (!options.ignoreSessionEpoch && sessionEpoch !== startEpoch) {
    throw new StaleSessionError();
  }

  if (!isJsonContent || rawText.trim() === '') {
    throw new ApiError({
      status: response.status,
      code: response.status,
      message:
        response.status >= 500
          ? `网关或服务暂时不可用 (HTTP ${response.status})`
          : `服务返回了非预期的响应格式 (HTTP ${response.status})`,
      retryAfterSeconds,
      isGatewayNonJson: true,
    });
  }

  let parsed: unknown;
  try {
    parsed = JSON.parse(rawText) as unknown;
  } catch {
    throw new ApiError({
      status: response.status,
      code: response.status,
      message: `服务响应解析失败 (HTTP ${response.status})`,
      retryAfterSeconds,
      isGatewayNonJson: true,
    });
  }

  if (!isEnvelope(parsed)) {
    throw new ApiError({
      status: response.status,
      code: response.status,
      message: `服务响应结构异常 (HTTP ${response.status})`,
      retryAfterSeconds,
      isGatewayNonJson: true,
    });
  }

  const isHttpSuccess = response.status >= 200 && response.status < 300;
  if (!isHttpSuccess || parsed.code !== 0) {
    const probeStatus = extractProbeStatus(parsed.data);
    if (
      response.status === 401 &&
      !options.skipAuthRedirect &&
      !suppressUnauthorizedRedirect &&
      sessionEpoch === startEpoch
    ) {
      unauthorizedListener?.();
    }
    const friendlyMessage =
      probeStatus === 'initializing'
        ? '服务正在初始化，请稍后重试'
        : probeStatus === 'recovery_required'
          ? '存储需要重启对账恢复（recovery_required），暂时停止写入'
          : parsed.message || `请求失败 (HTTP ${response.status})`;

    throw new ApiError({
      status: response.status,
      code: parsed.code !== 0 ? parsed.code : response.status,
      message: friendlyMessage,
      retryAfterSeconds,
      probeStatus,
    });
  }

  return {
    status: response.status,
    data: parsed.data as T,
    epoch: startEpoch,
  };
}

async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const result = await requestWithMeta<T>(path, options);
  return result.data;
}

/**
 * Deduplicates concurrent identical GET requests within the same session epoch
 * so overlapping polls or components never stack duplicate network calls.
 */
function dedupedGet<T>(key: string, fetcher: () => Promise<T>): Promise<T> {
  const scopedKey = `${sessionEpoch}:${key}`;
  const existing = inflightGetMap.get(scopedKey);
  if (existing) {
    return existing as Promise<T>;
  }
  const promise = fetcher().finally(() => {
    inflightGetMap.delete(scopedKey);
  });
  inflightGetMap.set(scopedKey, promise);
  return promise;
}

function buildLogsUrl(params: LogsQueryParams): string {
  const search = new URLSearchParams();
  if (params.user && params.user.trim() !== '') {
    search.set('user', params.user.trim());
  }
  if (params.failures) {
    search.set('failures', '1');
  }
  if (params.before_id !== undefined && params.before_id > 0) {
    search.set('before_id', String(params.before_id));
  }
  const limit = params.limit ?? 50;
  search.set('limit', String(limit));
  const qs = search.toString();
  return qs ? `/api/v1/logs?${qs}` : '/api/v1/logs';
}

export const api = {
  submitQuota(target_bytes: number, reason: string) {
    return request<null>('/api/v1/me/quota-requests', { method: 'POST', body: {target_bytes, reason} });
  },
  pendingQuota(signal?: AbortSignal) {
    return request<QuotaRequest[]>('/api/v1/admin/quota-requests', {signal});
  },
  reviewQuota(id: number, status: 'approved' | 'rejected', granted_bytes: number, note: string) {
    return request<null>(`/api/v1/admin/quota-requests/${id}`, { method: 'POST', body: {status, granted_bytes, note} });
  },
  registrationStatus(signal?: AbortSignal): Promise<RegistrationStatus> {
    return request<RegistrationStatus>('/api/v1/auth/registration', { signal, skipAuthRedirect: true });
  },

  sendRegistrationCode(payload: RegistrationEmailRequest): Promise<{ retry_after_seconds: number }> {
    return request('/api/v1/auth/registration/code', { method: 'POST', body: payload, skipAuthRedirect: true });
  },

  sendPasswordResetCode(email: string): Promise<{ retry_after_seconds: number }> {
    return request('/api/v1/auth/password-reset/code', { method: 'POST', body: { email }, skipAuthRedirect: true });
  },

  resetPassword(payload: { email: string; code: string; password: string }): Promise<null> {
    return request('/api/v1/auth/password-reset', { method: 'POST', body: payload, skipAuthRedirect: true });
  },

  register(payload: RegisterRequest): Promise<null> {
    return request('/api/v1/auth/register', { method: 'POST', body: payload, skipAuthRedirect: true });
  },

  registrationSettings(signal?: AbortSignal): Promise<RegistrationSettings> {
    return request('/api/v1/admin/registration', { signal });
  },

  setRegistrationInviteRequired(required: boolean): Promise<RegistrationStatus> {
    return request('/api/v1/admin/registration', {
      method: 'PATCH',
      body: { invite_required: required },
    });
  },

  issueRegistrationInvite(): Promise<IssuedRegistrationInvite> {
    return request('/api/v1/admin/registration/invites', { method: 'POST' });
  },

  revokeRegistrationInvite(id: number): Promise<null> {
    return request('/api/v1/admin/registration/invites/' + id, { method: 'DELETE' });
  },

  // 1. GET /api/v1/health
  health(signal?: AbortSignal): Promise<StatusProbe> {
    return request<StatusProbe>('/api/v1/health', {
      signal,
      skipAuthRedirect: true,
      ignoreSessionEpoch: true,
    });
  },

  // 2. GET /api/v1/ready
  ready(signal?: AbortSignal): Promise<StatusProbe> {
    return request<StatusProbe>('/api/v1/ready', {
      signal,
      skipAuthRedirect: true,
      ignoreSessionEpoch: true,
    });
  },

  // 3. POST /api/v1/auth/login
  login(payload: LoginRequest): Promise<LoginResult> {
    return request<LoginResult>('/api/v1/auth/login', {
      method: 'POST',
      body: payload,
      skipAuthRedirect: true,
    });
  },

  // 4. POST /api/v1/auth/logout
  logout(): Promise<null> {
    return request<null>('/api/v1/auth/logout', {
      method: 'POST',
      skipAuthRedirect: true,
    });
  },

  // 5. GET /api/v1/me
  me(options?: { skipAuthRedirect?: boolean; signal?: AbortSignal }): Promise<Me> {
    if (options?.signal) {
      return request<Me>('/api/v1/me', {
        signal: options.signal,
        skipAuthRedirect: options.skipAuthRedirect,
      });
    }
    return dedupedGet(`me:${options?.skipAuthRedirect ? 'boot' : 'auth'}`, () =>
      request<Me>('/api/v1/me', {
        skipAuthRedirect: options?.skipAuthRedirect,
      }),
    );
  },

  // 6. POST /api/v1/me/dav-password
  issueOrResetMyDavPassword(): Promise<DavPassword> {
    return request<DavPassword>('/api/v1/me/dav-password', {
      method: 'POST',
    });
  },

  // 7. GET /api/v1/stats/overview
  overview(signal?: AbortSignal): Promise<Overview> {
    if (signal) {
      return request<Overview>('/api/v1/stats/overview', { signal });
    }
    return dedupedGet('overview', () => request<Overview>('/api/v1/stats/overview'));
  },

  // 8. GET /api/v1/users
  listUsers(signal?: AbortSignal): Promise<UserList> {
    if (signal) {
      return request<UserList>('/api/v1/users', { signal });
    }
    return dedupedGet('users', () => request<UserList>('/api/v1/users'));
  },

  // 9. POST /api/v1/users (HTTP 201)
  async createUser(payload: CreateUserRequest): Promise<{ status: number; user: CreatedUser }> {
    const res = await requestWithMeta<CreatedUser>('/api/v1/users', {
      method: 'POST',
      body: payload,
    });
    return { status: res.status, user: res.data };
  },

  // 10. PATCH /api/v1/users/{id}
  patchUser(id: number, payload: PatchUserRequest): Promise<PatchedUser> {
    return request<PatchedUser>(`/api/v1/users/${id}`, {
      method: 'PATCH',
      body: payload,
    });
  },

  // 11. POST /api/v1/users/{id}/issue-dav-password
  issueUserDavPassword(id: number): Promise<DavPassword> {
    return request<DavPassword>(`/api/v1/users/${id}/issue-dav-password`, {
      method: 'POST',
    });
  },

  // 12. POST /api/v1/users/{id}/reset-dav-password
  resetUserDavPassword(id: number): Promise<DavPassword> {
    return request<DavPassword>(`/api/v1/users/${id}/reset-dav-password`, {
      method: 'POST',
    });
  },

  // 13. POST /api/v1/users/{id}/reset-web-password
  resetUserWebPassword(id: number, payload: ResetWebPasswordRequest): Promise<ResetWebPassword> {
    return request<ResetWebPassword>(`/api/v1/users/${id}/reset-web-password`, {
      method: 'POST',
      body: payload,
    });
  },

  // 14. DELETE /api/v1/users/{id}/attachments (with JSON body {"confirm": username})
  purgeUserAttachments(id: number, payload: PurgeAttachmentsRequest): Promise<PurgeResult> {
    return request<PurgeResult>(`/api/v1/users/${id}/attachments`, {
      method: 'DELETE',
      body: payload,
    });
  },

  // 15. GET /api/v1/logs
  logs(params: LogsQueryParams, signal?: AbortSignal): Promise<SyncLogPage> {
    const url = buildLogsUrl(params);
    if (signal) {
      return request<SyncLogPage>(url, { signal });
    }
    return dedupedGet(`logs:${url}`, () => request<SyncLogPage>(url));
  },

  // 16. POST /api/v1/backup
  createBackup(payload: BackupRequest): Promise<BackupResult> {
    return request<BackupResult>('/api/v1/backup', {
      method: 'POST',
      body: payload,
    });
  },

  // 17. GET /api/v1/maintenance
  maintenanceStatus(signal?: AbortSignal): Promise<MaintenanceStatus> {
    if (signal) {
      return request<MaintenanceStatus>('/api/v1/maintenance', { signal });
    }
    return dedupedGet('maintenance', () => request<MaintenanceStatus>('/api/v1/maintenance'));
  },

  // 18. POST /api/v1/maintenance/{action}
  setMaintenance(action: 'enter' | 'exit'): Promise<MaintenanceStatus> {
    return request<MaintenanceStatus>(`/api/v1/maintenance/${action}`, {
      method: 'POST',
    });
  },
};
