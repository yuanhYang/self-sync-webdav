import { useEffect, useId, useState, type FormEvent } from 'react';
import { api, isApiError } from '../api/client';
import { AuthLayout } from '../components/AuthLayout';
import { CloseIcon, EyeIcon, EyeOffIcon } from '../components/Icons';
import { useRetryCountdown } from '../hooks/useRetryCountdown';
import { Link } from '../router';
import { useSession } from '../state/session';

export default function LoginPage() {
  const { completeLogin, flash, dismissFlash } = useSession();
  const countdown = useRetryCountdown();

  const usernameId = useId();
  const passwordId = useId();
  const errorId = useId();

  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [isTransportForbidden, setIsTransportForbidden] = useState(false);
  const [registrationEnabled, setRegistrationEnabled] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    void api.registrationStatus(controller.signal).then(
      (status) => setRegistrationEnabled(status.enabled),
      () => {},
    );
    return () => controller.abort();
  }, []);

  const handleSubmit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    if (submitting || countdown.isCoolingDown) {
      return;
    }

    const trimmedUser = username.trim();
    if (trimmedUser === '') {
      setErrorMessage('请输入用户名');
      setIsTransportForbidden(false);
      return;
    }
    if (password === '') {
      setErrorMessage('请输入网页登录密码');
      setIsTransportForbidden(false);
      return;
    }

    setSubmitting(true);
    setErrorMessage(null);
    setIsTransportForbidden(false);

    try {
      await api.login({
        username: trimmedUser,
        password, // Submit exact password without trimming whitespace
      });
      await completeLogin();
    } catch (err) {
      if (isApiError(err)) {
        if (err.retryAfterSeconds !== null && (err.status === 429 || err.status === 503)) {
          countdown.start(err.retryAfterSeconds);
        }
        if (err.status === 401) {
          setErrorMessage('用户名或密码有误');
        } else if (err.status === 403) {
          setIsTransportForbidden(true);
          setErrorMessage(err.message);
        } else {
          setErrorMessage(err.message);
        }
      } else {
        setErrorMessage('暂时无法连接服务，请稍后重试');
      }
    } finally {
      setSubmitting(false);
    }
  };

  const submitDisabled = submitting || countdown.isCoolingDown;

  const flashBanner = flash ? (
    <div
      role="status"
      className="mb-4 flex items-center justify-between gap-2 rounded-xl border border-warn-border bg-warn-soft px-4 py-3 text-sm text-warn"
    >
      <span>{flash.text}</span>
      <button
        type="button"
        onClick={dismissFlash}
        aria-label="关闭提示"
        className="inline-flex min-h-9 min-w-9 items-center justify-center rounded-md hover:bg-black/5"
      >
        <CloseIcon className="h-4 w-4" />
      </button>
    </div>
  ) : undefined;

  return (
    <AuthLayout banner={flashBanner}>
      <h1 className="text-xl font-semibold tracking-tight text-ink">账号登录</h1>
      <p className="mt-1 text-xs text-ink-muted">使用网页密码登录控制台，管理您的接入凭据与配额。</p>

      <form
        onSubmit={(e) => {
          void handleSubmit(e);
        }}
        noValidate
        className="mt-6 space-y-4"
      >
        <div>
          <label htmlFor={usernameId} className="block text-sm font-medium text-ink">
            用户名
          </label>
          <input
            id={usernameId}
            name="username"
            type="text"
            autoComplete="username"
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            required
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            disabled={submitting}
            aria-describedby={errorMessage ? errorId : undefined}
            className="mt-1.5 block min-h-11 w-full rounded-xl border border-line-strong bg-surface px-3.5 py-2 font-mono text-base text-ink placeholder:font-sans placeholder:text-ink-subtle focus:border-brand disabled:bg-canvas"
            placeholder="例如 alice"
          />
        </div>

        <div>
          <label htmlFor={passwordId} className="block text-sm font-medium text-ink">
            网页密码
          </label>
          <div className="relative mt-1.5 flex items-center">
            <input
              id={passwordId}
              name="password"
              type={showPassword ? 'text' : 'password'}
              autoComplete="current-password"
              required
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              disabled={submitting}
              aria-describedby={errorMessage ? errorId : undefined}
              className="block min-h-11 w-full rounded-xl border border-line-strong bg-surface py-2 pl-3.5 pr-12 font-mono text-base text-ink placeholder:font-sans placeholder:text-ink-subtle focus:border-brand disabled:bg-canvas"
              placeholder="请输入网页密码"
            />
            <button
              type="button"
              onClick={() => setShowPassword((prev) => !prev)}
              aria-label={showPassword ? '隐藏密码' : '显示密码'}
              aria-pressed={showPassword}
              className="absolute right-1 inline-flex min-h-10 min-w-10 items-center justify-center rounded-lg text-ink-muted hover:bg-canvas hover:text-ink"
            >
              {showPassword ? <EyeOffIcon className="h-5 w-5" /> : <EyeIcon className="h-5 w-5" />}
            </button>
          </div>
        </div>

        {errorMessage && (
          <div
            id={errorId}
            role="alert"
            className={`rounded-xl border px-3.5 py-2.5 text-sm ${
              isTransportForbidden
                ? 'border-warn-border bg-warn-soft text-warn'
                : 'border-danger-border bg-danger-soft text-danger'
            }`}
          >
            <div>{errorMessage}</div>
            {isTransportForbidden && typeof window !== 'undefined' && (
              <div className="mt-1.5 text-xs">
                当前访问来源为{' '}
                <code className="font-mono font-semibold">{window.location.origin}</code>
                ，请确认使用 HTTPS 域名访问站点，并检查反向代理转发配置。
              </div>
            )}
          </div>
        )}

        <button
          type="submit"
          disabled={submitDisabled}
          className="inline-flex min-h-11 w-full items-center justify-center rounded-xl bg-brand px-4 py-2.5 text-base font-medium text-white shadow-xs transition-colors hover:bg-brand-hover disabled:opacity-60"
        >
          {submitting
            ? '正在登录…'
            : countdown.isCoolingDown
              ? `请等待 ${countdown.remainingSeconds} 秒后重试`
              : '登录'}
        </button>

        <p className="text-center text-xs text-ink-muted leading-relaxed">
          网页登录使用网页密码；在 Zotero 中请使用 WebDAV 专用密码。
        </p>
      </form>
      <div className="mt-5 flex justify-between border-t border-line pt-4 text-sm">
        <Link to="/forgot-password" className="font-medium text-brand hover:underline">
          忘记密码？
        </Link>
        {registrationEnabled && (
          <Link to="/register" className="font-medium text-brand hover:underline">
            创建账号
          </Link>
        )}
      </div>
    </AuthLayout>
  );
}
