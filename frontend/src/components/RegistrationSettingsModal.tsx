import { useEffect, useRef, useState } from 'react';
import { api, isApiError } from '../api/client';
import type { IssuedRegistrationInvite, RegistrationSettings } from '../types/api';
import { formatLocalDateTime } from '../utils/format';
import { CopyButton } from './CopyButton';
import { Modal } from './Modal';

const button = 'inline-flex min-h-10 items-center justify-center rounded-lg border border-line-strong px-3 py-2 text-sm font-medium text-ink hover:bg-canvas disabled:opacity-50';

export function RegistrationSettingsModal({ onClose, paused }: { onClose: () => void; paused: boolean }) {
  const [settings, setSettings] = useState<RegistrationSettings | null>(null);
  const [required, setRequired] = useState(true);
  const [issued, setIssued] = useState<IssuedRegistrationInvite | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [loadAttempt, setLoadAttempt] = useState(0);
  const codeRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    const controller = new AbortController();
    void api.registrationSettings(controller.signal).then((data) => {
      setSettings(data);
      setRequired(data.invite_required);
    }, (err: unknown) => {
      if (!controller.signal.aborted) {
        setError(isApiError(err) ? err.message : '无法读取注册设置');
      }
    });
    return () => controller.abort();
  }, [loadAttempt]);

  useEffect(() => {
    const clearCode = () => setIssued(null);
    window.addEventListener('pagehide', clearCode);
    return () => window.removeEventListener('pagehide', clearCode);
  }, []);

  async function mutate(action: () => Promise<void>): Promise<void> {
    if (busy || paused) return;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await action();
    } catch (err) {
      setError(isApiError(err) ? err.message : '操作失败，请稍后重试');
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal open title="注册设置" onClose={() => { if (!busy) onClose(); }} disableBackdropClose={busy || issued !== null}>
      <div className="space-y-5">
        {error && <p role="alert" className="text-sm text-danger">{error}</p>}
        {notice && <p role="status" className="text-sm text-ok">{notice}</p>}
        {!settings ? (
          error ? (
            <button type="button" className={button} onClick={() => {
              setError('');
              setLoadAttempt((attempt) => attempt + 1);
            }}>重试</button>
          ) : <p role="status" className="text-sm text-ink-muted">正在读取注册设置…</p>
        ) : (
          <>
            <p className="text-sm text-ink-muted">
              {settings.enabled ? '自助注册已开放，所有新用户均须验证邮箱。' : '配置 SMTP 后可开放自助注册。'}
            </p>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <label className="flex min-h-10 items-center gap-2.5 text-sm font-medium text-ink">
                <input type="checkbox" className="h-4 w-4 accent-brand" checked={required}
                  disabled={busy || paused} onChange={(event) => setRequired(event.target.checked)} />
                注册时必须填写邀请码
              </label>
              <button type="button" className={button} disabled={busy || paused || required === settings.invite_required}
                onClick={() => { void mutate(async () => {
                  const saved = await api.setRegistrationInviteRequired(required);
                  setSettings({ ...settings, ...saved });
                  setNotice('注册设置已保存');
                }); }}>保存设置</button>
            </div>
            {paused && <p className="text-sm text-warn">维护期间暂停修改注册设置和邀请码。</p>}
            <section className="space-y-3 border-t border-line pt-4" aria-labelledby="registration-invites-heading">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h3 id="registration-invites-heading" className="text-sm font-semibold text-ink">有效邀请码</h3>
                  <p className="mt-1 text-xs text-ink-muted">每个邀请码可使用一次，7 天后过期。</p>
                </div>
                <button type="button" className={button} disabled={busy || paused || issued !== null}
                  onClick={() => { void mutate(async () => {
                    const invite = await api.issueRegistrationInvite();
                    setIssued(invite);
                    setSettings({ ...settings, invites: [
                      { id: invite.id, expires_at: invite.expires_at }, ...settings.invites,
                    ] });
                  }); }}>生成邀请码</button>
              </div>
              {issued && (
                <div className="space-y-2 rounded-lg border border-brand-border bg-brand-soft p-3">
                  <label htmlFor="issued-invite" className="text-sm font-medium text-ink">请复制邀请码，明文仅显示一次</label>
                  <input id="issued-invite" ref={codeRef} readOnly value={issued.code} onFocus={(event) => event.currentTarget.select()}
                    className="block min-h-10 w-full rounded-md border border-line bg-surface px-2.5 font-mono text-sm text-ink" />
                  <div className="flex flex-wrap gap-2">
                    <CopyButton label="复制邀请码" value={issued.code} fallbackSelectElement={() => codeRef.current} />
                    <button type="button" className={button} onClick={() => setIssued(null)}>完成</button>
                  </div>
                </div>
              )}
              {settings.invites.length ? (
                <ul className="divide-y divide-line">
                  {settings.invites.map((invite) => (
                    <li key={invite.id} className="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
                      <span className="text-ink">#{invite.id} <span className="text-ink-muted">· {formatLocalDateTime(invite.expires_at)} 到期</span></span>
                      <button type="button" className={button} aria-label={`撤销邀请码 #${invite.id}`} disabled={busy || paused}
                        onClick={() => { void mutate(async () => {
                          await api.revokeRegistrationInvite(invite.id);
                          if (issued?.id === invite.id) setIssued(null);
                          setSettings({ ...settings, invites: settings.invites.filter((item) => item.id !== invite.id) });
                          setNotice('邀请码已撤销');
                        }); }}>撤销</button>
                    </li>
                  ))}
                </ul>
              ) : <p className="text-sm text-ink-muted">暂无有效邀请码。</p>}
            </section>
          </>
        )}
      </div>
    </Modal>
  );
}
