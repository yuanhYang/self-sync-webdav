import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { api, isApiError } from '../api/client';
import { AuthLayout } from '../components/AuthLayout';
import { useRetryCountdown } from '../hooks/useRetryCountdown';
import { Link, useRouter } from '../router';
import { useSession } from '../state/session';
import type { RegistrationStatus } from '../types/api';
import { isValidUsername, validateRequiredWebPassword } from '../utils/format';

const field = 'mt-1.5 block min-h-11 w-full rounded-xl border border-line-strong bg-surface px-3.5 py-2 text-base text-ink focus:border-brand disabled:bg-canvas';
const secondaryButton = 'inline-flex min-h-11 items-center justify-center rounded-xl border border-line-strong px-3.5 py-2 text-sm font-medium text-ink transition-colors hover:bg-canvas disabled:opacity-60';

export default function RegisterPage({ recovery }: { recovery: boolean }) {
  const { navigate } = useRouter();
  const { showFlash } = useSession();
  const [status, setStatus] = useState<RegistrationStatus | null>(null);
  const [loadError, setLoadError] = useState('');
  const [loadAttempt, setLoadAttempt] = useState(0);
  const [refreshing, setRefreshing] = useState(true);
  const [email, setEmail] = useState('');
  const [invite, setInvite] = useState('');
  const [code, setCode] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [confirmation, setConfirmation] = useState('');
  const [sentTo, setSentTo] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState<'send' | 'register' | null>(null);
  const sendCountdown = useRetryCountdown();
  const registerCountdown = useRetryCountdown();

  const refreshSettings = useCallback(() => {
    setLoadAttempt((attempt) => attempt + 1);
  }, []);

  useEffect(() => {
    const onVisible = () => {
      if (document.visibilityState === 'visible') refreshSettings();
    };
    window.addEventListener('focus', refreshSettings);
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      window.removeEventListener('focus', refreshSettings);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [refreshSettings]);

  useEffect(() => {
    const controller = new AbortController();
    setRefreshing(true);
    void api.registrationStatus(controller.signal).then((latest) => {
      if (!controller.signal.aborted) {
        setStatus(latest);
        setLoadError('');
      }
    }, (err: unknown) => {
      if (!controller.signal.aborted) {
        setLoadError(isApiError(err) ? err.message : '无法读取注册设置，请重试');
      }
    }).finally(() => {
      if (!controller.signal.aborted) setRefreshing(false);
    });
    return () => controller.abort();
  }, [loadAttempt]);

  const address = email.trim();
  const inviteCode = invite.trim();
  const inviteMissing = !recovery && status?.invite_required === true && !inviteCode;

  const sendCode = async (): Promise<void> => {
    if (busy || sendCountdown.isCoolingDown || !address || inviteMissing) return;
    setError('');
    setBusy('send');
    try {
      const result = recovery
        ? await api.sendPasswordResetCode(address)
        : await api.sendRegistrationCode({ email: address, invite_code: inviteCode });
      setCode('');
      setSentTo(address);
      sendCountdown.start(result.retry_after_seconds);
    } catch (err) {
      setError(isApiError(err) ? err.message : '无法发送验证码，请稍后重试');
      if (isApiError(err) && err.retryAfterSeconds) sendCountdown.start(err.retryAfterSeconds);
    } finally {
      setBusy(null);
    }
  };

  const submit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    if (busy || registerCountdown.isCoolingDown) return;
    const name = username.trim();
    const validation = validateRequiredWebPassword(password);
    if (!recovery && !isValidUsername(name)) {
      setError('用户名需以小写字母或数字开头，可含下划线与连字符，最长 64 个字符。');
      return;
    }
    if (validation) {
      setError(validation);
      return;
    }
    if (password !== confirmation) {
      setError('两次输入的密码不一致，请重新确认。');
      return;
    }
    setError('');
    setBusy('register');
    try {
      if (recovery) {
        await api.resetPassword({ email: address, code: code.trim(), password });
        showFlash('info', '网页密码已重置，请用新密码登录。');
      } else {
        await api.register({ email: address, invite_code: inviteCode, code: code.trim(), username: name, password });
        showFlash('info', '账号已创建，请用用户名和网页密码登录。');
      }
      navigate('/login', { replace: true });
    } catch (err) {
      setError(isApiError(err) ? err.message : '提交失败，请稍后重试');
      if (isApiError(err) && err.retryAfterSeconds) registerCountdown.start(err.retryAfterSeconds);
    } finally {
      setBusy(null);
    }
  };

  return (
    <AuthLayout>
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h1 className="text-xl font-semibold tracking-tight text-ink">
          {recovery ? '找回网页密码' : '创建 Zotero 同步账号'}
        </h1>
        <Link to="/login" className="text-sm font-medium text-brand hover:underline">
          返回登录
        </Link>
      </div>

      {!status && !loadError && (
        <p role="status" className="mt-5 text-sm text-ink-muted">
          {recovery ? '正在加载…' : '正在读取注册设置…'}
        </p>
      )}
      {loadError && (
        <div className="mt-4 flex flex-wrap items-center gap-2 text-sm">
          <p role="alert" className="text-danger">{loadError}</p>
          <button
            type="button"
            className="text-brand hover:underline disabled:text-ink-muted"
            disabled={refreshing}
            onClick={refreshSettings}
          >
            {refreshing ? '正在重试…' : '重试'}
          </button>
        </div>
      )}
      {status && !status.enabled && (
        <p className="mt-5 text-sm text-ink-muted">
          {recovery ? '暂时无法通过邮箱找回密码，请联系管理员。' : '暂未开放自助注册，请联系管理员开通账号。'}
        </p>
      )}
      {status?.enabled && (
        <form className="mt-5 space-y-4" onSubmit={(event) => { void submit(event); }}>
          {recovery && (
            <p className="text-sm text-ink-muted">
              请输入注册时验证的邮箱。没有绑定邮箱的账号，请联系管理员重置密码。
            </p>
          )}
          <fieldset disabled={busy !== null} className="space-y-4">
            <label className="block text-sm font-medium text-ink">
              邮箱
              <input
                className={field}
                type="email"
                autoComplete="email"
                maxLength={254}
                required
                value={email}
                onChange={(event) => {
                  setEmail(event.target.value);
                  setCode('');
                }}
              />
            </label>
            <div className="flex items-end gap-2">
              <label className="min-w-0 flex-1 text-sm font-medium text-ink">
                邮箱验证码
                <input
                  className={field + ' font-mono'}
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  pattern="[0-9]{6}"
                  maxLength={6}
                  required
                  value={code}
                  onChange={(event) => setCode(event.target.value)}
                />
              </label>
              <button
                type="button"
                className={secondaryButton}
                disabled={sendCountdown.isCoolingDown || !address || inviteMissing}
                onClick={() => { void sendCode(); }}
              >
                {busy === 'send'
                  ? '发送中…'
                  : sendCountdown.isCoolingDown
                    ? `${sendCountdown.remainingSeconds} 秒后重发`
                    : '发送验证码'}
              </button>
            </div>
            {inviteMissing && address && (
              <p className="text-sm text-ink-muted">
                请先填写下方的<a href="#registration-invite" className="text-brand underline">邀请码</a>，再发送验证码。
              </p>
            )}
            {sentTo && sentTo === address && (
              <p role="status" className="text-sm text-ink-muted">
                {recovery
                  ? `如果 ${sentTo} 已绑定账号，你将收到重置验证码。`
                  : `验证邮件已提交至 ${sentTo}。`}
                验证码 10 分钟内有效，未收到可查看垃圾邮件。
              </p>
            )}
            <div className="space-y-4 border-t border-line pt-4">
              {!recovery && (
                <label className="block text-sm font-medium text-ink">
                  用户名
                  <input
                    className={field}
                    autoComplete="username"
                    autoCapitalize="none"
                    spellCheck={false}
                    required
                    maxLength={64}
                    value={username}
                    onChange={(event) => setUsername(event.target.value)}
                  />
                </label>
              )}
              <label className="block text-sm font-medium text-ink">
                {recovery ? '新密码' : '网页密码'}{' '}
                <span className="font-normal text-ink-muted">12 至 72 字节</span>
                <input
                  className={field}
                  type="password"
                  autoComplete="new-password"
                  required
                  value={password}
                  onChange={(event) => setPassword(event.target.value)}
                />
              </label>
              <label className="block text-sm font-medium text-ink">
                确认密码
                <input
                  className={field}
                  type="password"
                  autoComplete="new-password"
                  required
                  value={confirmation}
                  onChange={(event) => setConfirmation(event.target.value)}
                />
              </label>
            </div>
            {!recovery && (
              <label className="block text-sm font-medium text-ink">
                邀请码{status.invite_required ? '（必填）' : '（选填）'}
                <input
                  id="registration-invite"
                  className={field}
                  autoComplete="off"
                  spellCheck={false}
                  maxLength={32}
                  required={status.invite_required}
                  value={invite}
                  onChange={(event) => setInvite(event.target.value)}
                />
              </label>
            )}
          </fieldset>
          {error && (
            <p role="alert" className="rounded-xl border border-danger-border bg-danger-soft px-3.5 py-2.5 text-sm text-danger">
              {error}
            </p>
          )}
          <button
            type="submit"
            disabled={busy !== null || registerCountdown.isCoolingDown}
            className="min-h-11 w-full rounded-xl bg-brand px-4 py-2.5 font-medium text-white shadow-xs transition-colors hover:bg-brand-hover disabled:opacity-60"
          >
            {busy === 'register'
              ? '正在提交…'
              : registerCountdown.isCoolingDown
                ? `${registerCountdown.remainingSeconds} 秒后重试`
                : recovery
                  ? '重置密码'
                  : '创建账号'}
          </button>
        </form>
      )}
    </AuthLayout>
  );
}
