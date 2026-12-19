import { useCallback, useEffect, useId, useMemo, useState, type FormEvent } from 'react';
import { api, getSessionEpoch, isApiError, isStaleSessionError } from '../api/client';
import { ConfirmModal } from '../components/ConfirmModal';
import { EyeIcon, EyeOffIcon, MoreHorizontalIcon, RefreshIcon } from '../components/Icons';
import { Modal } from '../components/Modal';
import { OneTimeSecretModal, type SecretPayload } from '../components/OneTimeSecretModal';
import { RegistrationSettingsModal } from '../components/RegistrationSettingsModal';
import { SkeletonBlock } from '../components/Skeleton';
import { useRetryCountdown } from '../hooks/useRetryCountdown';
import { QuotaInbox } from '../components/QuotaRequests';
import { Link, useRouter } from '../router';
import { useSession } from '../state/session';
import { CodeQuotaBelowUsage, type PatchUserRequest, type Role, type User } from '../types/api';
import {
  bytesToQuotaDraft,
  expandDavUrl,
  formatBytes,
  formatClockTime,
  formatLocalDateTime,
  formatRawBytes,
  isValidUsername,
  parseQuotaInput,
  validateOptionalWebPassword,
  validateRequiredWebPassword,
  type QuotaUnit,
} from '../utils/format';

type StatusFilter = 'all' | 'active' | 'disabled';
const defaultCreateQuota = { amount: '2', unit: 'GB' } as const;

function normalizeStatusFilter(raw: string | null): StatusFilter {
  if (raw === 'active' || raw === 'disabled') {
    return raw;
  }
  return 'all';
}

export default function UsersPage() {
  const { searchParams, setSearchParams } = useRouter();
  const {
    me,
    usersCache,
    setUsersCacheData,
    setOverviewCacheData,
    invalidateOverviewCache,
    refreshMe,
    isWritesPausedForAdmin,
    beginSelfWebPasswordReset,
    finishSelfWebPasswordResetToLogin,
  } = useSession();

  const writeCountdown = useRetryCountdown();

  const searchQuery = searchParams.get('q') ?? '';
  const statusFilter = normalizeStatusFilter(searchParams.get('status'));

  const [loading, setLoading] = useState<boolean>(() => usersCache.data === null);
  const [refreshing, setRefreshing] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [actionSuccessBanner, setActionSuccessBanner] = useState<string | null>(null);
  const [justCreatedUser, setJustCreatedUser] = useState<{ id: number; username: string } | null>(null);
  const [registrationSettingsOpen, setRegistrationSettingsOpen] = useState(false);

  // One-time credential modal state (preserved across viewport resize)
  const [secretModal, setSecretModal] = useState<SecretPayload | null>(null);
  const [secretRequiresRelogin, setSecretRequiresRelogin] = useState(false);

  // Row detail drawer/modal (used on medium/narrow viewports or keyboard inspection)
  const [detailUserId, setDetailUserId] = useState<number | null>(null);
  const [openActionMenu, setOpenActionMenu] = useState<{
    userId: number;
    top: number;
    right: number;
    openUpward: boolean;
  } | null>(null);

  useEffect(() => {
    if (!openActionMenu) {
      return undefined;
    }
    const handleMouseDown = (event: MouseEvent): void => {
      const target = event.target;
      if (target instanceof Element && target.closest('[data-row-action-menu]')) {
        return;
      }
      setOpenActionMenu(null);
    };
    const handleKeyDown = (event: KeyboardEvent): void => {
      if (event.key === 'Escape') {
        setOpenActionMenu(null);
      }
    };
    const handleDismiss = (): void => {
      setOpenActionMenu(null);
    };
    document.addEventListener('mousedown', handleMouseDown);
    document.addEventListener('keydown', handleKeyDown);
    window.addEventListener('resize', handleDismiss);
    window.addEventListener('scroll', handleDismiss, true);
    return () => {
      document.removeEventListener('mousedown', handleMouseDown);
      document.removeEventListener('keydown', handleKeyDown);
      window.removeEventListener('resize', handleDismiss);
      window.removeEventListener('scroll', handleDismiss, true);
    };
  }, [openActionMenu]);

  // 1. Create account modal state
  const [createOpen, setCreateOpen] = useState(false);
  const [createUsername, setCreateUsername] = useState('');
  const [createRole, setCreateRole] = useState<Role>('user');
  const [createQuotaAmount, setCreateQuotaAmount] = useState<string>(defaultCreateQuota.amount);
  const [createQuotaUnit, setCreateQuotaUnit] = useState<QuotaUnit>(defaultCreateQuota.unit);
  const [createWebPassword, setCreateWebPassword] = useState('');
  const [createShowPassword, setCreateShowPassword] = useState(false);
  const [createBusy, setCreateBusy] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);

  // 2. Edit quota (+ optional status) modal state
  const [editUserId, setEditUserId] = useState<number | null>(null);
  const [editQuotaAmount, setEditQuotaAmount] = useState('');
  const [editQuotaUnit, setEditQuotaUnit] = useState<QuotaUnit>('MB');
  const [editIsActive, setEditIsActive] = useState(true);
  const [editBusy, setEditBusy] = useState(false);
  const [editQuotaFieldError, setEditQuotaFieldError] = useState<string | null>(null);
  const [editGeneralError, setEditGeneralError] = useState<string | null>(null);

  // 3. Toggle active/disabled confirm modal
  const [toggleTargetId, setToggleTargetId] = useState<number | null>(null);
  const [toggleDesiredActive, setToggleDesiredActive] = useState(false);
  const [toggleBusy, setToggleBusy] = useState(false);
  const [toggleError, setToggleError] = useState<string | null>(null);

  // 4. Issue / Reset DAV password state
  const [davConfirmResetUserId, setDavConfirmResetUserId] = useState<number | null>(null);
  const [davBusyUserId, setDavBusyUserId] = useState<number | null>(null);
  const [davError, setDavError] = useState<string | null>(null);
  const [rowErrorMap, setRowErrorMap] = useState<Record<number, string>>({});

  // 5. Reset web password modal
  const [webResetUserId, setWebResetUserId] = useState<number | null>(null);
  const [webResetMode, setWebResetMode] = useState<'generate' | 'manual'>('generate');
  const [webResetManualPassword, setWebResetManualPassword] = useState('');
  const [webResetShowPassword, setWebResetShowPassword] = useState(false);
  const [webResetBusy, setWebResetBusy] = useState(false);
  const [webResetError, setWebResetError] = useState<string | null>(null);

  // 6. Purge disabled account attachments modal
  const [purgeUserId, setPurgeUserId] = useState<number | null>(null);
  const [purgeConfirmInput, setPurgeConfirmInput] = useState('');
  const [purgeBusy, setPurgeBusy] = useState(false);
  const [purgeError, setPurgeError] = useState<string | null>(null);

  const formUid = useId();

  const fetchUsers = useCallback(
    async (isBackground: boolean): Promise<User[] | null> => {
      const startEpoch = getSessionEpoch();
      if (isBackground) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }
      try {
        const res = await api.listUsers();
        if (getSessionEpoch() !== startEpoch) {
          return null;
        }
        setUsersCacheData(res.users);
        setLoadError(null);
        return res.users;
      } catch (err) {
        if (isStaleSessionError(err) || getSessionEpoch() !== startEpoch) {
          return null;
        }
        setLoadError(isApiError(err) ? err.message : '读取账号列表失败');
        return null;
      } finally {
        if (getSessionEpoch() === startEpoch) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [setUsersCacheData],
  );

  const syncOverviewAndSelfAfterMutation = useCallback(
    async (affectedUserId?: number, refreshOverview = false): Promise<void> => {
      const tasks: Promise<unknown>[] = [fetchUsers(true)];
      if (refreshOverview) {
        invalidateOverviewCache();
        tasks.push(
          api
            .overview()
            .then((ov) => setOverviewCacheData(ov))
            .catch(() => undefined),
        );
      }
      if (me && affectedUserId === me.id) {
        tasks.push(refreshMe().catch(() => undefined));
      }
      await Promise.allSettled(tasks);
    },
    [fetchUsers, invalidateOverviewCache, me, refreshMe, setOverviewCacheData],
  );

  useEffect(() => {
    void fetchUsers(usersCache.data !== null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const users = usersCache.data ?? [];

  const findUser = useCallback(
    (id: number | null): User | null => {
      if (id === null) {
        return null;
      }
      return users.find((u) => u.id === id) ?? null;
    },
    [users],
  );

  const filteredUsers = useMemo(() => {
    const keyword = searchQuery.trim().toLowerCase();
    return users.filter((u) => {
      if (statusFilter === 'active' && !u.is_active) {
        return false;
      }
      if (statusFilter === 'disabled' && u.is_active) {
        return false;
      }
      if (keyword !== '' && !u.username.toLowerCase().includes(keyword)) {
        return false;
      }
      return true;
    });
  }, [users, searchQuery, statusFilter]);

  const updateFilters = (nextQuery: string, nextStatus: StatusFilter): void => {
    const next = new URLSearchParams(searchParams);
    if (nextQuery.trim() !== '') {
      next.set('q', nextQuery);
    } else {
      next.delete('q');
    }
    if (nextStatus !== 'all') {
      next.set('status', nextStatus);
    } else {
      next.delete('status');
    }
    setSearchParams(next, { replace: true, preserveScroll: true });
  };

  const handleMutationError = (
    err: unknown,
    fallback: string,
    setTargetError: (msg: string) => void,
  ): void => {
    if (isApiError(err)) {
      if (err.retryAfterSeconds !== null && (err.status === 429 || err.status === 503)) {
        writeCountdown.start(err.retryAfterSeconds);
      }
      setTargetError(err.message);
    } else {
      setTargetError(fallback);
    }
  };

  // --- Operation 1: Create User ---
  const openCreateModal = (): void => {
    setCreateUsername('');
    setCreateRole('user');
    setCreateQuotaAmount(defaultCreateQuota.amount);
    setCreateQuotaUnit(defaultCreateQuota.unit);
    setCreateWebPassword('');
    setCreateShowPassword(false);
    setCreateError(null);
    setCreateOpen(true);
  };

  const createQuotaPreview = useMemo(
    () => parseQuotaInput(createQuotaAmount, createQuotaUnit),
    [createQuotaAmount, createQuotaUnit],
  );

  const handleCreateSubmit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    if (createBusy || writeCountdown.isCoolingDown) {
      return;
    }
    const cleanUsername = createUsername.trim();
    if (!isValidUsername(cleanUsername)) {
      setCreateError('账号名需为小写字母或数字开头，可含下划线与连字符，最长 64 字符');
      return;
    }
    if (!createQuotaPreview.ok) {
      setCreateError(createQuotaPreview.error ?? '请输入有效配额');
      return;
    }
    const pwErr = validateOptionalWebPassword(createWebPassword);
    if (pwErr) {
      setCreateError(pwErr);
      return;
    }

    setCreateBusy(true);
    setCreateError(null);
    try {
      const { status, user: created } = await api.createUser({
        username: cleanUsername,
        role: createRole,
        quota_bytes: createQuotaPreview.bytes,
        web_password: createWebPassword,
      });
      if (status === 201) {
        setCreateOpen(false);
        setJustCreatedUser({ id: created.id, username: created.username });
        setActionSuccessBanner(
          `已创建账号 ${created.username}（配额 ${formatBytes(created.quota_bytes)}，${
            created.has_web_login ? '已设网页登录密码' : '纯 WebDAV 账号'
          }）。如需在 Zotero 同步，请为其签发 WebDAV 专用密码。`,
        );
        await syncOverviewAndSelfAfterMutation(created.id, true);
      }
    } catch (err) {
      handleMutationError(err, '创建账号失败，请检查网络后重试', setCreateError);
    } finally {
      setCreateBusy(false);
    }
  };

  // --- Operation 2: Edit Quota (+ optional is_active in single PATCH) ---
  const openEditQuotaModal = (target: User): void => {
    const draft = bytesToQuotaDraft(target.quota_bytes);
    setEditUserId(target.id);
    setEditQuotaAmount(draft.amount);
    setEditQuotaUnit(draft.unit);
    setEditIsActive(target.is_active);
    setEditQuotaFieldError(null);
    setEditGeneralError(null);
  };

  const editTarget = findUser(editUserId);
  const editQuotaPreview = useMemo(
    () => parseQuotaInput(editQuotaAmount, editQuotaUnit),
    [editQuotaAmount, editQuotaUnit],
  );

  const handleEditSubmit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    if (!editTarget || editBusy || writeCountdown.isCoolingDown) {
      return;
    }
    setEditQuotaFieldError(null);
    setEditGeneralError(null);

    if (!editQuotaPreview.ok) {
      setEditQuotaFieldError(editQuotaPreview.error ?? '请输入有效配额');
      return;
    }

    const payload: PatchUserRequest = {};
    if (editQuotaPreview.bytes !== editTarget.quota_bytes) {
      payload.quota_bytes = editQuotaPreview.bytes;
    }
    if (editIsActive !== editTarget.is_active) {
      payload.is_active = editIsActive;
    }

    if (payload.quota_bytes === undefined && payload.is_active === undefined) {
      setEditGeneralError('未修改任何字段');
      return;
    }

    setEditBusy(true);
    try {
      const updated = await api.patchUser(editTarget.id, payload);
      setEditUserId(null);
      setActionSuccessBanner(
        `已更新账号 ${updated.username}：配额 ${formatBytes(updated.quota_bytes)}，状态「${
          updated.is_active ? '启用中' : '已停用'
        }」。`,
      );
      await syncOverviewAndSelfAfterMutation(updated.id, true);
    } catch (err) {
      if (isApiError(err) && err.status === 409 && err.code === CodeQuotaBelowUsage) {
        // Keep input, refresh latest usage, attach error beside quota box (docs/FRONTEND.md §4.2).
        setEditQuotaFieldError(err.message);
        await fetchUsers(true);
      } else {
        handleMutationError(err, '保存修改失败，请重试', setEditGeneralError);
      }
    } finally {
      setEditBusy(false);
    }
  };

  // --- Operation 3: Enable / Disable Confirmation ---
  const openToggleModal = (target: User): void => {
    setToggleTargetId(target.id);
    setToggleDesiredActive(!target.is_active);
    setToggleError(null);
  };

  const toggleTarget = findUser(toggleTargetId);

  const handleConfirmToggle = async (): Promise<void> => {
    if (!toggleTarget || toggleBusy || writeCountdown.isCoolingDown) {
      return;
    }
    setToggleBusy(true);
    setToggleError(null);
    try {
      const updated = await api.patchUser(toggleTarget.id, { is_active: toggleDesiredActive });
      setToggleTargetId(null);
      setActionSuccessBanner(
        `账号 ${updated.username} 已${updated.is_active ? '启用' : '停用'}。`,
      );
      await syncOverviewAndSelfAfterMutation(updated.id, false);
    } catch (err) {
      handleMutationError(err, '更新账号状态失败', setToggleError);
    } finally {
      setToggleBusy(false);
    }
  };

  // --- Operation 4: Issue / Reset DAV Password ---
  const executeIssueDav = async (target: Pick<User, 'id' | 'username'>): Promise<void> => {
    if (davBusyUserId !== null || writeCountdown.isCoolingDown) {
      return;
    }
    setDavBusyUserId(target.id);
    if (justCreatedUser?.id === target.id) {
      setJustCreatedUser(null);
      setActionSuccessBanner(null);
    }
    setRowErrorMap((prev) => {
      const next = { ...prev };
      delete next[target.id];
      return next;
    });
    try {
      const res = await api.issueUserDavPassword(target.id);
      setSecretRequiresRelogin(false);
      setSecretModal({
        kind: 'dav',
        username: target.username,
        password: res.dav_password,
        fullDavUrl: expandDavUrl(`/dav/${target.username}/`),
      });
      await syncOverviewAndSelfAfterMutation(target.id, false);
    } catch (err) {
      if (isApiError(err) && err.status === 409) {
        await fetchUsers(true);
        setRowErrorMap((prev) => ({
          ...prev,
          [target.id]: `${err.message}，已为您刷新账号凭据状态，请重新选择操作。`,
        }));
      } else {
        const msg = isApiError(err) ? err.message : '签发 DAV 密码失败，请刷新确认凭据状态';
        if (isApiError(err) && err.retryAfterSeconds !== null && (err.status === 429 || err.status === 503)) {
          writeCountdown.start(err.retryAfterSeconds);
        }
        setRowErrorMap((prev) => ({ ...prev, [target.id]: msg }));
      }
    } finally {
      setDavBusyUserId(null);
    }
  };

  const davResetTarget = findUser(davConfirmResetUserId);

  const executeResetDav = async (): Promise<void> => {
    if (!davResetTarget || davBusyUserId !== null || writeCountdown.isCoolingDown) {
      return;
    }
    setDavBusyUserId(davResetTarget.id);
    setDavError(null);
    try {
      const res = await api.resetUserDavPassword(davResetTarget.id);
      setDavConfirmResetUserId(null);
      setSecretRequiresRelogin(false);
      setSecretModal({
        kind: 'dav',
        username: davResetTarget.username,
        password: res.dav_password,
        fullDavUrl: expandDavUrl(`/dav/${davResetTarget.username}/`),
      });
      await syncOverviewAndSelfAfterMutation(davResetTarget.id, false);
    } catch (err) {
      if (isApiError(err) && err.status === 409) {
        await fetchUsers(true);
        setDavConfirmResetUserId(null);
        setRowErrorMap((prev) => ({
          ...prev,
          [davResetTarget.id]: `${err.message}，已刷新凭据状态，请重新选择操作。`,
        }));
      } else {
        handleMutationError(err, '重置 DAV 密码失败，请核对凭据状态', setDavError);
      }
    } finally {
      setDavBusyUserId(null);
    }
  };

  // --- Operation 5: Reset Web Password ---
  const openWebResetModal = (target: User): void => {
    setWebResetUserId(target.id);
    setWebResetMode('generate');
    setWebResetManualPassword('');
    setWebResetShowPassword(false);
    setWebResetError(null);
  };

  const webResetTarget = findUser(webResetUserId);

  const handleWebResetSubmit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    if (!webResetTarget || webResetBusy || writeCountdown.isCoolingDown) {
      return;
    }

    const passwordToSubmit = webResetMode === 'generate' ? '' : webResetManualPassword;
    if (webResetMode === 'manual') {
      const pwErr = validateRequiredWebPassword(passwordToSubmit);
      if (pwErr) {
        setWebResetError(pwErr);
        return;
      }
    }

    const isResettingSelf = me !== null && webResetTarget.id === me.id;
    if (isResettingSelf) {
      beginSelfWebPasswordReset();
    }

    setWebResetBusy(true);
    setWebResetError(null);
    try {
      const res = await api.resetUserWebPassword(webResetTarget.id, { password: passwordToSubmit });
      setWebResetUserId(null);

      if (typeof res.web_password === 'string' && res.web_password !== '') {
        setSecretRequiresRelogin(isResettingSelf);
        setSecretModal({
          kind: 'web',
          username: webResetTarget.username,
          password: res.web_password,
        });
        if (!isResettingSelf) {
          await syncOverviewAndSelfAfterMutation(webResetTarget.id, false);
        }
      } else if (isResettingSelf) {
        finishSelfWebPasswordResetToLogin();
      } else {
        setActionSuccessBanner(
          `已更新 ${webResetTarget.username} 的网页登录密码，并已退出其全部活跃网页会话。`,
        );
        await syncOverviewAndSelfAfterMutation(webResetTarget.id, false);
      }
    } catch (err) {
      handleMutationError(err, '重置网页密码失败', setWebResetError);
    } finally {
      setWebResetBusy(false);
    }
  };

  // --- Operation 6: Purge Disabled Account Attachments ---
  const openPurgeModal = (target: User): void => {
    setPurgeUserId(target.id);
    setPurgeConfirmInput('');
    setPurgeError(null);
  };

  const purgeTarget = findUser(purgeUserId);

  const handlePurgeSubmit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    if (!purgeTarget || purgeBusy || writeCountdown.isCoolingDown) {
      return;
    }
    if (purgeConfirmInput !== purgeTarget.username) {
      setPurgeError(`请精确输入完整用户名 ${purgeTarget.username}`);
      return;
    }

    setPurgeBusy(true);
    setPurgeError(null);
    try {
      const res = await api.purgeUserAttachments(purgeTarget.id, {
        confirm: purgeConfirmInput,
      });
      setPurgeUserId(null);
      setActionSuccessBanner(
        `已清理停用账号 ${res.username} 的附件，释放空间 ${formatBytes(res.released_bytes)}（${formatRawBytes(
          res.released_bytes,
        )}）。`,
      );
      await syncOverviewAndSelfAfterMutation(res.id, true);
    } catch (err) {
      if (isApiError(err)) {
        if (err.status === 409) {
          await fetchUsers(true);
          setPurgeError(`${err.message}（已刷新账号最新状态）`);
        } else if (err.isNetworkError) {
          setPurgeError('网络连接已中断，清理结果待核实。请先刷新并核对账号用量与状态，再决定后续操作。');
        } else {
          handleMutationError(err, '附件清理失败', setPurgeError);
        }
      } else {
        setPurgeError('清理请求未完成，请先刷新核对账号用量与状态。');
      }
    } finally {
      setPurgeBusy(false);
    }
  };

  const detailTarget = findUser(detailUserId);
  const menuUser = openActionMenu ? findUser(openActionMenu.userId) : null;
  const mutationsBlocked = isWritesPausedForAdmin || writeCountdown.isCoolingDown;

  const renderRowActionButtons = (u: User, inModal = false) => {
    const isIssuingThis = davBusyUserId === u.id;
    return (
      <div className={`flex flex-wrap items-center gap-1.5 ${inModal ? 'justify-start' : 'justify-end'}`}>
        <button
          type="button"
          onClick={() => openEditQuotaModal(u)}
          disabled={mutationsBlocked}
          className="inline-flex min-h-10 items-center rounded-lg border border-line-strong bg-surface px-2.5 py-1.5 text-xs font-medium text-ink hover:bg-canvas disabled:opacity-50"
        >
          修改配额
        </button>

        {u.is_active && (
          u.has_dav_password ? (
            <button
              type="button"
              onClick={() => {
                setDavError(null);
                setDavConfirmResetUserId(u.id);
              }}
              disabled={mutationsBlocked || isIssuingThis}
              className="inline-flex min-h-10 items-center rounded-lg border border-line-strong bg-surface px-2.5 py-1.5 text-xs font-medium text-ink hover:bg-canvas disabled:opacity-50"
            >
              重置 DAV 密码
            </button>
          ) : (
            <button
              type="button"
              onClick={() => {
                void executeIssueDav(u);
              }}
              disabled={mutationsBlocked || isIssuingThis}
              className="inline-flex min-h-10 items-center rounded-lg bg-brand px-2.5 py-1.5 text-xs font-medium text-white hover:bg-brand-hover disabled:opacity-50"
            >
              {isIssuingThis ? '正在签发…' : '签发 DAV 密码'}
            </button>
          )
        )}

        <button
          type="button"
          onClick={() => openWebResetModal(u)}
          disabled={mutationsBlocked}
          className="inline-flex min-h-10 items-center rounded-lg border border-line-strong bg-surface px-2.5 py-1.5 text-xs font-medium text-ink hover:bg-canvas disabled:opacity-50"
        >
          网页密码
        </button>

        <button
          type="button"
          onClick={() => openToggleModal(u)}
          disabled={mutationsBlocked}
          className={`inline-flex min-h-10 items-center rounded-lg border px-2.5 py-1.5 text-xs font-medium disabled:opacity-50 ${
            u.is_active
              ? 'border-warn-border bg-warn-soft text-warn hover:bg-warn-soft/80'
              : 'border-ok-border bg-ok-soft text-ok hover:bg-ok-soft/80'
          }`}
        >
          {u.is_active ? '停用' : '启用'}
        </button>

        {!u.is_active && (
          <button
            type="button"
            onClick={() => openPurgeModal(u)}
            disabled={mutationsBlocked}
            className="inline-flex min-h-10 items-center rounded-lg border border-danger-border bg-danger-soft px-2.5 py-1.5 text-xs font-medium text-danger hover:bg-danger-soft/80 disabled:opacity-50"
          >
            清理附件
          </button>
        )}
      </div>
    );
  };

  return (
    <div className="space-y-5">
      {/* Header & Primary Action (On narrow <768px: Title & "新建账号" come first per docs/FRONTEND.md §2.2) */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight text-ink">账号管理</h1>
          <p className="mt-1 text-sm text-ink-muted">
            管理研究成员账号、分配个人配额、签发两类独立凭据及回收停用账号空间。
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2.5">
          <Link
            to={searchParams.get('panel') === 'quota' ? '/admin/users' : '/admin/users?panel=quota'}
            className="inline-flex min-h-11 items-center rounded-lg border border-brand-border bg-brand-soft/60 px-3.5 py-2 text-sm font-medium text-brand transition-colors hover:bg-brand-soft"
          >
            {searchParams.get('panel') === 'quota' ? '收起扩容申请' : '扩容申请'}
          </Link>
          <button type="button" onClick={() => setRegistrationSettingsOpen(true)}
            className="inline-flex min-h-11 items-center rounded-lg border border-line-strong bg-surface px-3.5 py-2 text-sm font-medium text-ink hover:bg-canvas">
            注册设置
          </button>
          <button
            type="button"
            onClick={() => {
              void fetchUsers(usersCache.data !== null);
            }}
            disabled={refreshing}
            className="inline-flex min-h-11 items-center gap-1.5 rounded-lg border border-line-strong bg-surface px-3.5 py-2 text-sm font-medium text-ink hover:bg-canvas disabled:opacity-60"
          >
            <RefreshIcon className="h-4 w-4" />
            <span>{refreshing ? '刷新中…' : '刷新'}</span>
          </button>

          <button
            type="button"
            onClick={openCreateModal}
            disabled={mutationsBlocked}
            className="inline-flex min-h-11 items-center justify-center rounded-lg bg-brand px-4 py-2 text-sm font-medium text-white hover:bg-brand-hover disabled:opacity-50 xl:hidden"
          >
            新建账号
          </button>
        </div>
      </div>

      {searchParams.get('panel') === 'quota' && <QuotaInbox onReviewed={id => syncOverviewAndSelfAfterMutation(id, true)} />}
      {registrationSettingsOpen && (
        <RegistrationSettingsModal paused={mutationsBlocked} onClose={() => setRegistrationSettingsOpen(false)} />
      )}

      {writeCountdown.isCoolingDown && (
        <div
          role="status"
          className="rounded-xl border border-warn-border bg-warn-soft px-4 py-2.5 text-sm text-warn"
        >
          服务当前繁忙或处于维护等待期，请等待 {writeCountdown.remainingSeconds} 秒后再提交变更。
        </div>
      )}

      {actionSuccessBanner && (
        <div
          role="status"
          className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-ok-border bg-ok-soft px-4 py-3 text-sm text-ok"
        >
          <span>{actionSuccessBanner}</span>
          <div className="flex items-center gap-2.5">
            {justCreatedUser && (
              <button
                type="button"
                onClick={() => {
                  void executeIssueDav(justCreatedUser);
                }}
                disabled={mutationsBlocked || davBusyUserId === justCreatedUser.id}
                className="inline-flex min-h-9 items-center rounded-lg bg-brand px-3 py-1.5 text-xs font-medium text-white hover:bg-brand-hover disabled:opacity-50"
              >
                {davBusyUserId === justCreatedUser.id ? '正在签发…' : '立即签发 DAV 密码'}
              </button>
            )}
            <button
              type="button"
              onClick={() => {
                setActionSuccessBanner(null);
                setJustCreatedUser(null);
              }}
              className="text-xs font-medium underline"
            >
              知道了
            </button>
          </div>
        </div>
      )}

      {loadError && usersCache.data !== null && (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-warn-border bg-warn-soft px-4 py-3 text-sm text-warn"
        >
          <span>
            刷新失败（保留 {formatClockTime(usersCache.updatedAt)} 数据）：{loadError}
          </span>
          <button
            type="button"
            onClick={() => {
              void fetchUsers(true);
            }}
            className="inline-flex min-h-9 items-center rounded-md border border-warn-border bg-surface px-3 py-1 text-xs font-medium text-warn"
          >
            重新加载
          </button>
        </div>
      )}

      {/* Toolbar: Search, Status Filter, and on wide (>=1200px) "新建账号" together */}
      <div className="surface-card rounded-2xl p-3.5 md:p-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-1 flex-wrap items-center gap-3">
            <div className="min-w-[200px] flex-1 max-w-sm">
              <label htmlFor={`${formUid}-search`} className="sr-only">
                搜索用户名
              </label>
              <input
                id={`${formUid}-search`}
                type="search"
                value={searchQuery}
                onChange={(e) => updateFilters(e.target.value, statusFilter)}
                placeholder="按用户名搜索…"
                className="min-h-11 w-full rounded-lg border border-line-strong bg-surface px-3.5 py-2 font-mono text-sm text-ink placeholder:font-sans placeholder:text-ink-subtle focus:border-brand"
              />
            </div>

            <div
              role="group"
              aria-label="账号状态筛选"
              className="inline-flex rounded-xl bg-canvas-subtle p-1"
            >
              {(
                [
                  ['all', '全部'],
                  ['active', '启用中'],
                  ['disabled', '已停用'],
                ] as const
              ).map(([val, label]) => (
                <button
                  key={val}
                  type="button"
                  onClick={() => updateFilters(searchQuery, val)}
                  aria-pressed={statusFilter === val}
                  className={`min-h-9 rounded-md px-3 py-1 text-xs font-medium transition-colors ${
                    statusFilter === val
                      ? 'bg-surface text-brand shadow-2xs font-semibold'
                      : 'text-ink-muted hover:text-ink'
                  }`}
                >
                  {label}
                </button>
              ))}
            </div>

            {(searchQuery.trim() !== '' || statusFilter !== 'all') && (
              <button
                type="button"
                onClick={() => updateFilters('', 'all')}
                className="min-h-9 px-2 text-xs font-medium text-brand hover:underline"
              >
                清除筛选
              </button>
            )}
          </div>

          <button
            type="button"
            onClick={openCreateModal}
            disabled={mutationsBlocked}
            className="hidden xl:inline-flex min-h-11 items-center justify-center rounded-lg bg-brand px-4 py-2 text-sm font-medium text-white hover:bg-brand-hover disabled:opacity-50"
          >
            新建账号
          </button>
        </div>
      </div>

      {/* Content */}
      {loading && usersCache.data === null ? (
        <div className="surface-card rounded-2xl p-6 space-y-3" aria-busy="true">
          <SkeletonBlock className="h-12 w-full" />
          <SkeletonBlock className="h-12 w-full" />
          <SkeletonBlock className="h-12 w-full" />
        </div>
      ) : loadError && usersCache.data === null ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-danger-border bg-danger-soft px-4 py-4 text-sm text-danger"
        >
          <span>无法读取账号列表：{loadError}</span>
          <button
            type="button"
            onClick={() => {
              void fetchUsers(false);
            }}
            className="inline-flex min-h-10 items-center rounded-lg bg-danger px-4 py-2 text-xs font-medium text-white hover:bg-danger-hover"
          >
            重新加载
          </button>
        </div>
      ) : filteredUsers.length === 0 ? (
        <div className="surface-card rounded-2xl px-4 py-10 text-center space-y-2">
          <p className="text-sm text-ink-muted">
            {users.length === 0 ? '暂无账号记录' : '当前筛选无匹配账号'}
          </p>
          {users.length > 0 && (
            <button
              type="button"
              onClick={() => updateFilters('', 'all')}
              className="inline-flex min-h-10 items-center rounded-lg border border-line-strong bg-surface px-3.5 py-1.5 text-xs font-medium text-brand hover:bg-canvas"
            >
              清除筛选条件
            </button>
          )}
        </div>
      ) : (
        <>
          {/* Wide >= 1200px full comparison table with sticky header */}
          <div className="hidden xl:block surface-card rounded-2xl overflow-clip">
            <div className="max-h-[72vh] overflow-auto">
              <table className="w-full border-collapse text-left text-sm">
                <thead className="sticky top-0 z-10 border-b border-line bg-canvas-subtle/80 backdrop-blur-xs text-xs font-semibold text-ink-muted">
                  <tr>
                    <th scope="col" className="px-4 py-3">账号与角色</th>
                    <th scope="col" className="px-3 py-3">状态</th>
                    <th scope="col" className="px-3 py-3 text-right">已用 / 配额</th>
                    <th scope="col" className="px-3 py-3">网页登录 / DAV 密码</th>
                    <th scope="col" className="px-3 py-3 text-right">活跃会话</th>
                    <th scope="col" className="px-3 py-3">更新时间</th>
                    <th scope="col" className="px-4 py-3 text-right">操作</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {filteredUsers.map((u) => {
                    const rowError = rowErrorMap[u.id];
                    const over = u.used_bytes > u.quota_bytes;
                    const ratio = u.quota_bytes > 0 ? u.used_bytes / u.quota_bytes : 0;

                    return (
                      <tr key={u.id} className="transition-colors hover:bg-canvas/70 align-middle">
                        <td className="px-4 py-3">
                          <div className="flex items-center gap-2">
                            <Link
                              to={`/admin/logs?user=${encodeURIComponent(u.username)}`}
                              className="font-mono font-semibold text-brand hover:underline"
                            >
                              {u.username}
                            </Link>
                            <span
                              className={`rounded border px-1.5 py-0.5 text-[11px] font-medium ${
                                u.role === 'admin'
                                  ? 'border-brand-border bg-brand-soft text-brand'
                                  : 'border-line bg-canvas text-ink-muted'
                              }`}
                            >
                              {u.role === 'admin' ? '管理员' : '普通用户'}
                            </span>
                          </div>
                          {rowError && (
                            <div role="alert" className="mt-1.5 text-xs text-danger">
                              {rowError}
                            </div>
                          )}
                        </td>

                        <td className="px-3 py-3 whitespace-nowrap">
                          <span
                            className={`inline-flex items-center rounded-md border px-2 py-0.5 text-xs font-medium ${
                              u.is_active
                                ? 'border-ok-border bg-ok-soft text-ok'
                                : 'border-line-strong bg-canvas text-ink-muted'
                            }`}
                          >
                            {u.is_active ? '启用中' : '已停用'}
                          </span>
                        </td>

                        <td className="px-3 py-3 text-right font-mono tabular-nums whitespace-nowrap">
                          <div className={over ? 'font-semibold text-danger' : 'text-ink'}>
                            {formatBytes(u.used_bytes)} / {formatBytes(u.quota_bytes)}
                          </div>
                          <div className="mt-1 ml-auto h-1.5 w-28 overflow-hidden rounded-full bg-canvas-subtle">
                            <div
                              className={`h-full ${
                                over || ratio >= 1 ? 'bg-danger' : ratio > 0.85 ? 'bg-warn' : 'bg-ok'
                              }`}
                              style={{ width: `${Math.min(100, ratio * 100).toFixed(1)}%` }}
                            />
                          </div>
                        </td>

                        <td className="px-3 py-3 text-xs space-y-1 whitespace-nowrap">
                          <div>
                            <span className="text-ink-muted">网页：</span>
                            <span className={u.has_web_login ? 'text-ink font-medium' : 'text-ink-subtle'}>
                              {u.has_web_login ? '已设置' : '未设（纯 DAV）'}
                            </span>
                          </div>
                          <div>
                            <span className="text-ink-muted">DAV：</span>
                            <span className={u.has_dav_password ? 'text-ok font-medium' : 'text-warn font-medium'}>
                              {u.has_dav_password ? '已签发' : '未签发'}
                            </span>
                          </div>
                        </td>

                        <td className="px-3 py-3 text-right font-mono tabular-nums">{u.sessions}</td>

                        <td className="px-3 py-3 font-mono text-xs text-ink-muted whitespace-nowrap">
                          {formatLocalDateTime(u.updated_at)}
                        </td>

                        <td className="px-4 py-3 text-right whitespace-nowrap">
                          <div className="inline-flex items-center justify-end gap-1.5" data-row-action-menu="">
                            <button
                              type="button"
                              onClick={() => openEditQuotaModal(u)}
                              disabled={mutationsBlocked}
                              className="inline-flex min-h-9 items-center rounded-lg border border-line-strong bg-surface px-2.5 py-1.5 text-xs font-medium text-ink transition-colors hover:bg-canvas disabled:opacity-50"
                            >
                              修改配额
                            </button>
                            <button
                              type="button"
                              aria-label={`更多操作 · ${u.username}`}
                              aria-haspopup="menu"
                              aria-expanded={openActionMenu?.userId === u.id}
                              onClick={(event) => {
                                if (openActionMenu?.userId === u.id) {
                                  setOpenActionMenu(null);
                                  return;
                                }
                                const rect = event.currentTarget.getBoundingClientRect();
                                const openUpward = window.innerHeight - rect.bottom < 220;
                                setOpenActionMenu({
                                  userId: u.id,
                                  top: openUpward ? Math.max(12, rect.top - 6) : rect.bottom + 6,
                                  right: Math.max(12, window.innerWidth - rect.right),
                                  openUpward,
                                });
                              }}
                              className="inline-flex min-h-9 min-w-9 items-center justify-center rounded-lg border border-line-strong bg-surface text-ink-muted transition-colors hover:bg-canvas hover:text-ink"
                            >
                              <MoreHorizontalIcon className="h-4 w-4" />
                            </button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </div>

          {/* Medium (768–1199px) compact table prioritizing Account, Status, Usage, and Details */}
          <div className="hidden md:block xl:hidden surface-card rounded-2xl overflow-hidden">
            <table className="w-full border-collapse text-left text-sm">
              <thead className="border-b border-line bg-canvas-subtle/80 text-xs font-semibold text-ink-muted">
                <tr>
                  <th scope="col" className="px-4 py-3">账号与角色</th>
                  <th scope="col" className="px-3 py-3">状态</th>
                  <th scope="col" className="px-3 py-3 text-right">已用 / 配额</th>
                  <th scope="col" className="px-4 py-3 text-right">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {filteredUsers.map((u) => {
                  const rowError = rowErrorMap[u.id];
                  return (
                    <tr key={u.id} className="transition-colors hover:bg-canvas/70">
                      <td className="px-4 py-3">
                        <div className="flex items-center gap-2">
                          <span className="font-mono font-semibold text-ink">{u.username}</span>
                          <span className="rounded border border-line bg-canvas px-1.5 py-0.5 text-[11px] text-ink-muted">
                            {u.role === 'admin' ? '管理员' : '普通用户'}
                          </span>
                        </div>
                        {rowError && (
                          <div role="alert" className="mt-1 text-xs text-danger">
                            {rowError}
                          </div>
                        )}
                      </td>
                      <td className="px-3 py-3">
                        <span
                          className={`inline-flex items-center rounded-md border px-2 py-0.5 text-xs font-medium ${
                            u.is_active
                              ? 'border-ok-border bg-ok-soft text-ok'
                              : 'border-line-strong bg-canvas text-ink-muted'
                          }`}
                        >
                          {u.is_active ? '启用中' : '已停用'}
                        </span>
                      </td>
                      <td className="px-3 py-3 text-right font-mono tabular-nums">
                        {formatBytes(u.used_bytes)} / {formatBytes(u.quota_bytes)}
                      </td>
                      <td className="px-4 py-3 text-right">
                        <div className="inline-flex items-center gap-2">
                          <button
                            type="button"
                            onClick={() => openEditQuotaModal(u)}
                            disabled={mutationsBlocked}
                            className="inline-flex min-h-11 items-center rounded-lg border border-line-strong bg-surface px-3 py-1.5 text-xs font-medium text-ink hover:bg-canvas disabled:opacity-50"
                          >
                            修改配额
                          </button>
                          <button
                            type="button"
                            onClick={() => setDetailUserId(u.id)}
                            className="inline-flex min-h-11 items-center rounded-lg bg-brand-soft px-3 py-1.5 text-xs font-semibold text-brand hover:bg-brand-soft/80"
                          >
                            详情与操作
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          {/* Narrow (< 768px) two-line summary cards + "详情" */}
          <ul className="md:hidden space-y-3">
            {filteredUsers.map((u) => {
              const rowError = rowErrorMap[u.id];
              return (
                <li
                  key={u.id}
                  className="surface-card rounded-2xl p-4 space-y-2.5"
                >
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-2 min-w-0">
                      <span className="truncate font-mono text-base font-semibold text-ink">
                        {u.username}
                      </span>
                      <span
                        className={`shrink-0 rounded border px-2 py-0.5 text-xs font-medium ${
                          u.is_active
                            ? 'border-ok-border bg-ok-soft text-ok'
                            : 'border-line-strong bg-canvas text-ink-muted'
                        }`}
                      >
                        {u.is_active ? '启用中' : '已停用'}
                      </span>
                    </div>
                    <button
                      type="button"
                      onClick={() => setDetailUserId(u.id)}
                      aria-label={`查看 ${u.username} 的详情与操作`}
                      className="inline-flex min-h-11 shrink-0 items-center rounded-lg border border-brand-border bg-brand-soft px-3.5 py-2 text-xs font-semibold text-brand"
                    >
                      详情
                    </button>
                  </div>

                  <div className="flex items-center justify-between gap-2 text-xs text-ink-muted">
                    <span>
                      {u.role === 'admin' ? '管理员' : '普通用户'} · DAV{' '}
                      {u.has_dav_password ? '已签发' : '未签发'}
                    </span>
                    <span className="font-mono text-ink tabular-nums">
                      {formatBytes(u.used_bytes)} / {formatBytes(u.quota_bytes)}
                    </span>
                  </div>

                  {rowError && (
                    <div role="alert" className="text-xs text-danger">
                      {rowError}
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        </>
      )}

      {/* Row Detail & Full Actions Modal (Medium & Narrow viewports) */}
      <Modal
        open={detailTarget !== null}
        title={detailTarget ? `账号详情 · ${detailTarget.username}` : '账号详情'}
        onClose={() => setDetailUserId(null)}
      >
        {detailTarget && (
          <div className="space-y-4 text-sm">
            <dl className="divide-y divide-line rounded-lg border border-line bg-canvas/60">
              <div className="flex justify-between gap-2 px-3.5 py-2.5">
                <dt className="text-ink-muted">用户名 / 角色</dt>
                <dd className="font-mono text-ink">
                  {detailTarget.username}（{detailTarget.role === 'admin' ? '管理员' : '普通用户'}）
                </dd>
              </div>
              <div className="flex justify-between gap-2 px-3.5 py-2.5">
                <dt className="text-ink-muted">状态</dt>
                <dd>{detailTarget.is_active ? '启用中' : '已停用'}</dd>
              </div>
              <div className="flex justify-between gap-2 px-3.5 py-2.5">
                <dt className="text-ink-muted">已用 / 配额</dt>
                <dd className="text-right font-mono">
                  <div>
                    {formatBytes(detailTarget.used_bytes)} / {formatBytes(detailTarget.quota_bytes)}
                  </div>
                  <div className="text-xs text-ink-subtle">
                    {formatRawBytes(detailTarget.used_bytes)} / {formatRawBytes(detailTarget.quota_bytes)}
                  </div>
                </dd>
              </div>
              <div className="flex justify-between gap-2 px-3.5 py-2.5">
                <dt className="text-ink-muted">网页登录 / DAV 密码</dt>
                <dd>
                  网页{detailTarget.has_web_login ? '已设置' : '未设'} · DAV{' '}
                  {detailTarget.has_dav_password ? '已签发' : '未签发'}
                </dd>
              </div>
              <div className="flex justify-between gap-2 px-3.5 py-2.5">
                <dt className="text-ink-muted">活跃网页会话</dt>
                <dd className="font-mono">{detailTarget.sessions}</dd>
              </div>
              <div className="flex justify-between gap-2 px-3.5 py-2.5">
                <dt className="text-ink-muted">创建时间</dt>
                <dd className="font-mono text-xs">{formatLocalDateTime(detailTarget.created_at)}</dd>
              </div>
              <div className="flex justify-between gap-2 px-3.5 py-2.5">
                <dt className="text-ink-muted">更新时间</dt>
                <dd className="font-mono text-xs">{formatLocalDateTime(detailTarget.updated_at)}</dd>
              </div>
            </dl>

            {rowErrorMap[detailTarget.id] && (
              <div
                role="alert"
                className="rounded-lg border border-danger-border bg-danger-soft px-3.5 py-2.5 text-xs text-danger"
              >
                {rowErrorMap[detailTarget.id]}
              </div>
            )}

            <div className="space-y-2">
              <div className="text-xs font-semibold text-ink-muted">账号操作</div>
              {renderRowActionButtons(detailTarget, true)}
            </div>

            <div className="border-t border-line pt-3 flex items-center justify-between">
              <Link
                to={`/admin/logs?user=${encodeURIComponent(detailTarget.username)}`}
                className="text-sm font-medium text-brand hover:underline"
              >
                查看该账号同步日志 →
              </Link>
              <button
                type="button"
                onClick={() => setDetailUserId(null)}
                className="inline-flex min-h-10 items-center rounded-lg border border-line-strong bg-surface px-4 py-1.5 text-xs font-medium text-ink"
              >
                关闭
              </button>
            </div>
          </div>
        )}
      </Modal>

      {/* Modal 1: Create Account */}
      <Modal
        open={createOpen}
        title="新建账号"
        onClose={() => {
          if (!createBusy) {
            setCreateOpen(false);
          }
        }}
        disableBackdropClose={createBusy}
      >
        <form
          onSubmit={(e) => {
            void handleCreateSubmit(e);
          }}
          noValidate
          className="space-y-4"
        >
          <div>
            <label htmlFor={`${formUid}-create-user`} className="block text-sm font-medium text-ink">
              用户名
            </label>
            <input
              id={`${formUid}-create-user`}
              type="text"
              required
              autoCapitalize="none"
              autoCorrect="off"
              spellCheck={false}
              value={createUsername}
              onChange={(e) => setCreateUsername(e.target.value)}
              disabled={createBusy}
              placeholder="例如 alice"
              className="mt-1.5 block min-h-11 w-full rounded-lg border border-line-strong bg-surface px-3.5 py-2 font-mono text-sm text-ink focus:border-brand"
            />
            <p className="mt-1 text-xs text-ink-muted">
              小写字母或数字开头，可含下划线（_）与连字符（-），最长 64 字符。
            </p>
          </div>

          <div>
            <label htmlFor={`${formUid}-create-role`} className="block text-sm font-medium text-ink">
              账号角色
            </label>
            <select
              id={`${formUid}-create-role`}
              value={createRole}
              onChange={(e) => setCreateRole(e.target.value === 'admin' ? 'admin' : 'user')}
              disabled={createBusy}
              className="mt-1.5 block min-h-11 w-full rounded-lg border border-line-strong bg-surface px-3 py-2 text-sm text-ink focus:border-brand"
            >
              <option value="user">普通用户（user）</option>
              <option value="admin">管理员（admin）</option>
            </select>
          </div>

          <div>
            <label htmlFor={`${formUid}-create-quota`} className="block text-sm font-medium text-ink">
              个人配额（十进制换算）
            </label>
            <div className="mt-1.5 flex items-center gap-2">
              <input
                id={`${formUid}-create-quota`}
                type="text"
                inputMode="decimal"
                required
                value={createQuotaAmount}
                onChange={(e) => setCreateQuotaAmount(e.target.value)}
                disabled={createBusy}
                className="block min-h-11 flex-1 rounded-lg border border-line-strong bg-surface px-3.5 py-2 font-mono text-sm text-ink focus:border-brand"
              />
              <select
                aria-label="新建账号配额单位"
                value={createQuotaUnit}
                onChange={(e) => setCreateQuotaUnit(e.target.value === 'GB' ? 'GB' : 'MB')}
                disabled={createBusy}
                className="min-h-11 rounded-lg border border-line-strong bg-surface px-3 py-2 font-mono text-sm text-ink focus:border-brand"
              >
                <option value="MB">MB</option>
                <option value="GB">GB</option>
              </select>
            </div>
            <p className="mt-1 font-mono text-xs text-ink-muted">
              {createQuotaPreview.ok
                ? `请求字节数：${formatRawBytes(createQuotaPreview.bytes)}`
                : createQuotaPreview.error}
            </p>
          </div>

          <div>
            <label htmlFor={`${formUid}-create-pw`} className="block text-sm font-medium text-ink">
              网页登录密码（可选）
            </label>
            <div className="relative mt-1.5 flex items-center">
              <input
                id={`${formUid}-create-pw`}
                type={createShowPassword ? 'text' : 'password'}
                autoComplete="new-password"
                value={createWebPassword}
                onChange={(e) => setCreateWebPassword(e.target.value)}
                disabled={createBusy}
                placeholder="留空则创建纯 WebDAV 账号"
                className="block min-h-11 w-full rounded-lg border border-line-strong bg-surface py-2 pl-3.5 pr-12 font-mono text-sm text-ink placeholder:font-sans placeholder:text-ink-subtle focus:border-brand"
              />
              <button
                type="button"
                onClick={() => setCreateShowPassword((prev) => !prev)}
                aria-label={createShowPassword ? '隐藏网页密码' : '显示网页密码'}
                className="absolute right-1 inline-flex min-h-10 min-w-10 items-center justify-center rounded-md text-ink-muted hover:bg-canvas"
              >
                {createShowPassword ? <EyeOffIcon className="h-4 w-4" /> : <EyeIcon className="h-4 w-4" />}
              </button>
            </div>
            <p className="mt-1 text-xs text-ink-muted">
              留空时该账号不能登录网页（由管理员签发并交付 DAV 配置）；若填写须为 12–72 UTF-8 字节。
            </p>
          </div>

          {createError && (
            <div
              role="alert"
              className="rounded-lg border border-danger-border bg-danger-soft px-3.5 py-2.5 text-sm text-danger"
            >
              {createError}
            </div>
          )}

          <div className="flex flex-col-reverse gap-2.5 pt-2 sm:flex-row sm:justify-end">
            <button
              type="button"
              onClick={() => setCreateOpen(false)}
              disabled={createBusy}
              className="inline-flex min-h-11 items-center justify-center rounded-lg border border-line-strong bg-surface px-4 py-2 text-sm font-medium text-ink hover:bg-canvas"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={createBusy || mutationsBlocked}
              className="inline-flex min-h-11 items-center justify-center rounded-lg bg-brand px-5 py-2 text-sm font-medium text-white hover:bg-brand-hover disabled:opacity-60"
            >
              {createBusy ? '正在创建…' : '创建账号'}
            </button>
          </div>
        </form>
      </Modal>

      {/* Modal 2: Edit Quota (+ optional is_active in single PATCH) */}
      <Modal
        open={editTarget !== null}
        title={editTarget ? `修改配额 · ${editTarget.username}` : '修改配额'}
        onClose={() => {
          if (!editBusy) {
            setEditUserId(null);
          }
        }}
        disableBackdropClose={editBusy}
      >
        {editTarget && (
          <form
            onSubmit={(e) => {
              void handleEditSubmit(e);
            }}
            noValidate
            className="space-y-4"
          >
            <div className="rounded-lg border border-line bg-canvas/70 px-3.5 py-2.5 text-sm space-y-1">
              <div className="flex justify-between gap-2">
                <span className="text-ink-muted">当前已用空间</span>
                <span className="font-mono font-semibold text-ink">
                  {formatBytes(editTarget.used_bytes)}（{formatRawBytes(editTarget.used_bytes)}）
                </span>
              </div>
              <div className="flex justify-between gap-2">
                <span className="text-ink-muted">当前有效配额</span>
                <span className="font-mono text-ink">
                  {formatBytes(editTarget.quota_bytes)}（{formatRawBytes(editTarget.quota_bytes)}）
                </span>
              </div>
            </div>

            <div>
              <label htmlFor={`${formUid}-edit-quota`} className="block text-sm font-medium text-ink">
                新个人配额（十进制换算）
              </label>
              <div className="mt-1.5 flex items-center gap-2">
                <input
                  id={`${formUid}-edit-quota`}
                  type="text"
                  inputMode="decimal"
                  required
                  value={editQuotaAmount}
                  onChange={(e) => {
                    setEditQuotaAmount(e.target.value);
                    setEditQuotaFieldError(null);
                  }}
                  disabled={editBusy}
                  aria-invalid={editQuotaFieldError !== null}
                  aria-describedby={editQuotaFieldError ? `${formUid}-edit-quota-err` : undefined}
                  className={`block min-h-11 flex-1 rounded-lg border bg-surface px-3.5 py-2 font-mono text-sm text-ink focus:border-brand ${
                    editQuotaFieldError ? 'border-danger' : 'border-line-strong'
                  }`}
                />
                <select
                  aria-label="新配额单位"
                  value={editQuotaUnit}
                  onChange={(e) => {
                    setEditQuotaUnit(e.target.value === 'GB' ? 'GB' : 'MB');
                    setEditQuotaFieldError(null);
                  }}
                  disabled={editBusy}
                  className="min-h-11 rounded-lg border border-line-strong bg-surface px-3 py-2 font-mono text-sm text-ink focus:border-brand"
                >
                  <option value="MB">MB</option>
                  <option value="GB">GB</option>
                </select>
              </div>
              <p className="mt-1 font-mono text-xs text-ink-muted">
                {editQuotaPreview.ok
                  ? `折算为：${formatRawBytes(editQuotaPreview.bytes)}`
                  : editQuotaPreview.error}
              </p>
              {editQuotaFieldError && (
                <p id={`${formUid}-edit-quota-err`} role="alert" className="mt-1.5 text-sm font-medium text-danger">
                  {editQuotaFieldError}
                </p>
              )}
            </div>

            <div className="rounded-lg border border-line p-3">
              <label className="flex items-start gap-2.5 text-sm text-ink">
                <input
                  type="checkbox"
                  checked={editIsActive}
                  onChange={(e) => setEditIsActive(e.target.checked)}
                  disabled={editBusy}
                  className="mt-1 h-4 w-4 rounded border-line-strong text-brand"
                />
                <span>
                  <span className="font-medium">启用该账号</span>
                  <span className="block text-xs text-ink-muted">
                    若同时更改启用状态，将与配额放在同一次事务请求中提交。取消勾选将立即退出其会话并拒绝 DAV 访问。
                  </span>
                </span>
              </label>
            </div>

            {editGeneralError && (
              <div
                role="alert"
                className="rounded-lg border border-danger-border bg-danger-soft px-3.5 py-2.5 text-sm text-danger"
              >
                {editGeneralError}
              </div>
            )}

            <div className="flex flex-col-reverse gap-2.5 pt-2 sm:flex-row sm:justify-end">
              <button
                type="button"
                onClick={() => setEditUserId(null)}
                disabled={editBusy}
                className="inline-flex min-h-11 items-center justify-center rounded-lg border border-line-strong bg-surface px-4 py-2 text-sm font-medium text-ink hover:bg-canvas"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={editBusy || mutationsBlocked}
                className="inline-flex min-h-11 items-center justify-center rounded-lg bg-brand px-5 py-2 text-sm font-medium text-white hover:bg-brand-hover disabled:opacity-60"
              >
                {editBusy ? '正在保存…' : '保存更改'}
              </button>
            </div>
          </form>
        )}
      </Modal>

      {/* Modal 3: Confirm Enable / Disable */}
      <ConfirmModal
        open={toggleTarget !== null}
        title={
          toggleTarget
            ? `${toggleDesiredActive ? '启用' : '停用'}账号 · ${toggleTarget.username}`
            : '确认变更状态'
        }
        description={
          toggleTarget ? (
            toggleDesiredActive ? (
              <p className="text-sm">
                确认重新启用账号 <strong className="font-mono">{toggleTarget.username}</strong>？启用后该账号可恢复网页登录与 WebDAV 同步（如已签发专用密码）。
              </p>
            ) : (
              <div className="space-y-2 text-sm">
                <p>
                  确认停用账号 <strong className="font-mono">{toggleTarget.username}</strong>？
                </p>
                <p className="text-ink-muted">
                  停用将使该账号所有活跃网页会话立即失效，并拒绝后续 WebDAV 认证；现有已提交附件将继续保留。
                </p>
              </div>
            )
          ) : null
        }
        confirmLabel={toggleDesiredActive ? '确认启用' : '确认停用'}
        busyLabel={toggleDesiredActive ? '正在启用…' : '正在停用…'}
        tone={toggleDesiredActive ? 'primary' : 'danger'}
        busy={toggleBusy}
        error={toggleError}
        onConfirm={() => {
          void handleConfirmToggle();
        }}
        onClose={() => {
          if (!toggleBusy) {
            setToggleTargetId(null);
            setToggleError(null);
          }
        }}
      />

      {/* Modal 4: Confirm Reset DAV Password */}
      <ConfirmModal
        open={davResetTarget !== null}
        title={davResetTarget ? `重置 DAV 密码 · ${davResetTarget.username}` : '重置 DAV 密码'}
        description={
          davResetTarget && (
            <div className="space-y-2 text-sm">
              <p>
                确认轮换账号 <strong className="font-mono">{davResetTarget.username}</strong> 的 WebDAV 专用密码？
              </p>
              <p className="text-ink-muted">
                旧密码将立即失效，请将生成的新密码交付给该账号持有人以更新所有同步设备。
              </p>
            </div>
          )
        }
        confirmLabel="确认重置 DAV 密码"
        busyLabel="正在重置…"
        tone="danger"
        busy={davBusyUserId !== null}
        error={davError}
        onConfirm={() => {
          void executeResetDav();
        }}
        onClose={() => {
          if (davBusyUserId === null) {
            setDavConfirmResetUserId(null);
            setDavError(null);
          }
        }}
      />

      {/* Modal 5: Reset Web Password */}
      <Modal
        open={webResetTarget !== null}
        title={webResetTarget ? `重置网页登录密码 · ${webResetTarget.username}` : '重置网页密码'}
        onClose={() => {
          if (!webResetBusy) {
            setWebResetUserId(null);
          }
        }}
        disableBackdropClose={webResetBusy}
      >
        {webResetTarget && (
          <form
            onSubmit={(e) => {
              void handleWebResetSubmit(e);
            }}
            noValidate
            className="space-y-4"
          >
            <div className="rounded-lg border border-warn-border bg-warn-soft px-3.5 py-2.5 text-sm text-warn space-y-1">
              <div>
                提交后，账号 <strong className="font-mono">{webResetTarget.username}</strong> 的所有活跃网页会话将立即退出。
              </div>
              {me && webResetTarget.id === me.id && (
                <div className="font-semibold">
                  注意：您正在重置当前登录的管理员账号密码！若选择系统生成，请务必在下一步弹窗中先保存新密码再前往登录页。
                </div>
              )}
            </div>

            <fieldset className="space-y-2">
              <legend className="text-sm font-medium text-ink">新密码来源</legend>
              <label className="flex items-center gap-2.5 rounded-lg border border-line p-3 text-sm">
                <input
                  type="radio"
                  name="web-reset-mode"
                  checked={webResetMode === 'generate'}
                  onChange={() => {
                    setWebResetMode('generate');
                    setWebResetError(null);
                  }}
                  disabled={webResetBusy}
                />
                <span>由系统生成高强度随机密码（提交后一次性显示）</span>
              </label>
              <label className="flex items-center gap-2.5 rounded-lg border border-line p-3 text-sm">
                <input
                  type="radio"
                  name="web-reset-mode"
                  checked={webResetMode === 'manual'}
                  onChange={() => {
                    setWebResetMode('manual');
                    setWebResetError(null);
                  }}
                  disabled={webResetBusy}
                />
                <span>手动输入新网页密码（12–72 字节）</span>
              </label>
            </fieldset>

            {webResetMode === 'manual' && (
              <div>
                <label htmlFor={`${formUid}-web-manual-pw`} className="block text-sm font-medium text-ink">
                  新网页登录密码
                </label>
                <div className="relative mt-1.5 flex items-center">
                  <input
                    id={`${formUid}-web-manual-pw`}
                    type={webResetShowPassword ? 'text' : 'password'}
                    autoComplete="new-password"
                    value={webResetManualPassword}
                    onChange={(e) => setWebResetManualPassword(e.target.value)}
                    disabled={webResetBusy}
                    placeholder="请输入 12–72 字节的新密码"
                    className="block min-h-11 w-full rounded-lg border border-line-strong bg-surface py-2 pl-3.5 pr-12 font-mono text-sm text-ink focus:border-brand"
                  />
                  <button
                    type="button"
                    onClick={() => setWebResetShowPassword((prev) => !prev)}
                    aria-label={webResetShowPassword ? '隐藏密码' : '显示密码'}
                    className="absolute right-1 inline-flex min-h-10 min-w-10 items-center justify-center rounded-md text-ink-muted hover:bg-canvas"
                  >
                    {webResetShowPassword ? <EyeOffIcon className="h-4 w-4" /> : <EyeIcon className="h-4 w-4" />}
                  </button>
                </div>
              </div>
            )}

            {webResetError && (
              <div
                role="alert"
                className="rounded-lg border border-danger-border bg-danger-soft px-3.5 py-2.5 text-sm text-danger"
              >
                {webResetError}
              </div>
            )}

            <div className="flex flex-col-reverse gap-2.5 pt-2 sm:flex-row sm:justify-end">
              <button
                type="button"
                onClick={() => setWebResetUserId(null)}
                disabled={webResetBusy}
                className="inline-flex min-h-11 items-center justify-center rounded-lg border border-line-strong bg-surface px-4 py-2 text-sm font-medium text-ink hover:bg-canvas"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={webResetBusy || mutationsBlocked}
                className="inline-flex min-h-11 items-center justify-center rounded-lg bg-brand px-5 py-2 text-sm font-medium text-white hover:bg-brand-hover disabled:opacity-60"
              >
                {webResetBusy ? '正在重置…' : '确认重置网页密码'}
              </button>
            </div>
          </form>
        )}
      </Modal>

      {/* Modal 6: Purge Disabled Account Attachments */}
      <Modal
        open={purgeTarget !== null}
        title={purgeTarget ? `清理已停用账号附件 · ${purgeTarget.username}` : '清理附件'}
        onClose={() => {
          if (!purgeBusy) {
            setPurgeUserId(null);
          }
        }}
        disableBackdropClose={purgeBusy}
      >
        {purgeTarget && (
          <form
            onSubmit={(e) => {
              void handlePurgeSubmit(e);
            }}
            noValidate
            className="space-y-4"
          >
            <div className="rounded-lg border border-danger-border bg-danger-soft px-3.5 py-3 text-sm text-danger space-y-1.5">
              <div className="font-semibold">将永久清理该账号的附件，此操作不可恢复！</div>
              <div>
                目标账号：<strong className="font-mono">{purgeTarget.username}</strong>
              </div>
              <div>
                当前已用空间：{' '}
                <strong className="font-mono">
                  {formatBytes(purgeTarget.used_bytes)}（{formatRawBytes(purgeTarget.used_bytes)}）
                </strong>
              </div>
            </div>

            <div>
              <label htmlFor={`${formUid}-purge-confirm`} className="block text-sm font-medium text-ink">
                请输入完整用户名 <code className="font-mono font-semibold text-danger">{purgeTarget.username}</code> 以确认清理
              </label>
              <input
                id={`${formUid}-purge-confirm`}
                type="text"
                autoComplete="off"
                spellCheck={false}
                value={purgeConfirmInput}
                onChange={(e) => {
                  setPurgeConfirmInput(e.target.value);
                  setPurgeError(null);
                }}
                disabled={purgeBusy}
                placeholder={purgeTarget.username}
                className="mt-1.5 block min-h-11 w-full rounded-lg border border-line-strong bg-surface px-3.5 py-2 font-mono text-sm text-ink focus:border-danger"
              />
            </div>

            {purgeError && (
              <div
                role="alert"
                className="rounded-lg border border-danger-border bg-danger-soft px-3.5 py-2.5 text-sm text-danger"
              >
                {purgeError}
              </div>
            )}

            <div className="flex flex-col-reverse gap-2.5 pt-2 sm:flex-row sm:justify-end">
              <button
                type="button"
                onClick={() => setPurgeUserId(null)}
                disabled={purgeBusy}
                className="inline-flex min-h-11 items-center justify-center rounded-lg border border-line-strong bg-surface px-4 py-2 text-sm font-medium text-ink hover:bg-canvas"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={purgeBusy || mutationsBlocked || purgeConfirmInput !== purgeTarget.username}
                className="inline-flex min-h-11 items-center justify-center rounded-lg bg-danger px-5 py-2 text-sm font-medium text-white hover:bg-danger-hover disabled:opacity-50"
              >
                {purgeBusy ? '正在清理…' : '永久清理附件'}
              </button>
            </div>
          </form>
        )}
      </Modal>

      {/* Floating Desktop Row Overflow Action Menu */}
      {openActionMenu && menuUser && (
        <div
          data-row-action-menu=""
          role="menu"
          aria-label={`${menuUser.username} 的更多操作`}
          style={{
            right: openActionMenu.right,
            ...(openActionMenu.openUpward
              ? { bottom: window.innerHeight - openActionMenu.top }
              : { top: openActionMenu.top }),
          }}
          className="fixed z-40 w-48 rounded-xl border border-line bg-surface p-1.5 shadow-xl animate-modal-pop"
        >
          {menuUser.is_active && (
            menuUser.has_dav_password ? (
              <button
                type="button"
                role="menuitem"
                disabled={mutationsBlocked || davBusyUserId === menuUser.id}
                onClick={() => {
                  setOpenActionMenu(null);
                  setDavError(null);
                  setDavConfirmResetUserId(menuUser.id);
                }}
                className="flex w-full items-center rounded-lg px-3 py-2 text-left text-xs font-medium text-ink transition-colors hover:bg-canvas disabled:opacity-50"
              >
                重置 DAV 密码
              </button>
            ) : (
              <button
                type="button"
                role="menuitem"
                disabled={mutationsBlocked || davBusyUserId === menuUser.id}
                onClick={() => {
                  setOpenActionMenu(null);
                  void executeIssueDav(menuUser);
                }}
                className="flex w-full items-center rounded-lg px-3 py-2 text-left text-xs font-semibold text-brand transition-colors hover:bg-brand-soft/60 disabled:opacity-50"
              >
                {davBusyUserId === menuUser.id ? '正在签发…' : '签发 DAV 密码'}
              </button>
            )
          )}

          <button
            type="button"
            role="menuitem"
            disabled={mutationsBlocked}
            onClick={() => {
              setOpenActionMenu(null);
              openWebResetModal(menuUser);
            }}
            className="flex w-full items-center rounded-lg px-3 py-2 text-left text-xs font-medium text-ink transition-colors hover:bg-canvas disabled:opacity-50"
          >
            网页密码
          </button>

          <button
            type="button"
            role="menuitem"
            onClick={() => {
              setOpenActionMenu(null);
              setDetailUserId(menuUser.id);
            }}
            className="flex w-full items-center rounded-lg px-3 py-2 text-left text-xs font-medium text-ink transition-colors hover:bg-canvas"
          >
            查看账号详情
          </button>

          <div className="my-1 border-t border-line" />

          <button
            type="button"
            role="menuitem"
            disabled={mutationsBlocked}
            onClick={() => {
              setOpenActionMenu(null);
              openToggleModal(menuUser);
            }}
            className={`flex w-full items-center rounded-lg px-3 py-2 text-left text-xs font-medium transition-colors disabled:opacity-50 ${
              menuUser.is_active
                ? 'text-warn hover:bg-warn-soft'
                : 'text-ok hover:bg-ok-soft'
            }`}
          >
            {menuUser.is_active ? '停用' : '启用'}
          </button>

          {!menuUser.is_active && (
            <button
              type="button"
              role="menuitem"
              disabled={mutationsBlocked}
              onClick={() => {
                setOpenActionMenu(null);
                openPurgeModal(menuUser);
              }}
              className="flex w-full items-center rounded-lg px-3 py-2 text-left text-xs font-medium text-danger transition-colors hover:bg-danger-soft disabled:opacity-50"
            >
              清理附件
            </button>
          )}
        </div>
      )}

      {/* One-time Password Delivery Modal */}
      <OneTimeSecretModal
        secret={secretModal}
        confirmLabel={secretRequiresRelogin ? '我已保存，前往重新登录' : '我已保存'}
        onAcknowledge={() => {
          setSecretModal(null);
          if (secretRequiresRelogin) {
            setSecretRequiresRelogin(false);
            finishSelfWebPasswordResetToLogin();
          }
        }}
      />
    </div>
  );
}
