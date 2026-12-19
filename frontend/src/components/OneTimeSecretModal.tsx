import { useEffect, useRef } from 'react';
import { CopyButton } from './CopyButton';
import { Modal } from './Modal';

export interface SecretPayload {
  kind: 'dav' | 'web';
  username: string;
  password: string;
  /** Full WebDAV URL for the Zotero address field. */
  fullDavUrl?: string;
}

export interface OneTimeSecretModalProps {
  secret: SecretPayload | null;
  confirmLabel?: string;
  onCopied?: () => void;
  onAcknowledge: () => void;
}

export function OneTimeSecretModal({
  secret,
  confirmLabel = '我已保存',
  onCopied,
  onAcknowledge,
}: OneTimeSecretModalProps) {
  const passwordInputRef = useRef<HTMLInputElement | null>(null);
  const bundleTextRef = useRef<HTMLTextAreaElement | null>(null);
  const ackRef = useRef(onAcknowledge);
  ackRef.current = onAcknowledge;

  // Wipe one-time plaintext immediately if the page is unloaded or discarded by the OS.
  useEffect(() => {
    if (!secret) {
      return undefined;
    }
    const handlePageHide = (): void => {
      ackRef.current();
    };
    window.addEventListener('pagehide', handlePageHide);
    return () => {
      window.removeEventListener('pagehide', handlePageHide);
    };
  }, [secret]);

  if (!secret) {
    return null;
  }

  const title =
    secret.kind === 'dav'
      ? `${secret.username} 的 WebDAV 密码`
      : `${secret.username} 的网页登录密码`;

  const connectionBundle =
    secret.kind === 'dav' && secret.fullDavUrl
      ? `WebDAV 地址: ${secret.fullDavUrl}\n用户名: ${secret.username}\nWebDAV 专用密码: ${secret.password}\n配置方式: Zotero -> 设置 -> 同步 -> 文件同步选择 WebDAV（HTTPS），地址末尾勿加 /zotero/`
      : '';

  return (
    <Modal open={true} title={title} onClose={onAcknowledge} disableBackdropClose={true}>
      <div className="space-y-4">
        <div className="rounded-lg border border-warn-border bg-warn-soft px-3.5 py-2.5 text-sm text-warn">
          此明文密码<strong>仅在当前弹窗显示一次</strong>，服务端仅保存不可逆哈希。关闭弹窗后无法再次查看，请立即保存到密码管理器或填入客户端。
        </div>

        {secret.kind === 'dav' && secret.fullDavUrl && (
          <div className="space-y-1.5">
            <div className="text-xs font-medium text-ink-muted">WebDAV 连接地址</div>
            <div className="rounded-lg border border-line bg-canvas px-3 py-2 font-mono text-sm break-all text-ink">
              {secret.fullDavUrl}
            </div>
          </div>
        )}

        <div className="space-y-1.5">
          <div className="text-xs font-medium text-ink-muted">用户名</div>
          <div className="rounded-lg border border-line bg-canvas px-3 py-2 font-mono text-sm text-ink">
            {secret.username}
          </div>
        </div>

        <div className="space-y-1.5">
          <label htmlFor="one-time-secret-field" className="block text-xs font-medium text-ink-muted">
            {secret.kind === 'dav' ? 'WebDAV 专用密码（16 位随机串）' : '新生成的网页登录密码'}
          </label>
          <div className="flex flex-wrap items-center gap-2">
            <input
              ref={passwordInputRef}
              id="one-time-secret-field"
              type="text"
              readOnly
              value={secret.password}
              onFocus={(e) => e.currentTarget.select()}
              className="min-h-11 flex-1 min-w-[200px] rounded-lg border border-brand-border bg-brand-soft/60 px-3 py-2 font-mono text-base font-semibold tracking-wider text-ink"
            />
            <CopyButton
              value={secret.password}
              label="复制密码"
              variant="primary"
              onCopied={onCopied}
              fallbackSelectElement={() => passwordInputRef.current}
            />
          </div>
        </div>

        {secret.kind === 'dav' && connectionBundle && (
          <div className="rounded-lg border border-line bg-canvas/70 p-3.5 space-y-2">
            <textarea
              ref={bundleTextRef}
              readOnly
              value={connectionBundle}
              rows={3}
              aria-label="完整 WebDAV 连接信息"
              onFocus={(e) => e.currentTarget.select()}
              className="w-full resize-none rounded border border-line bg-surface px-2.5 py-2 font-mono text-xs text-ink"
            />
            <div className="flex flex-wrap items-center justify-between gap-2">
              <CopyButton
                value={connectionBundle}
                label="复制连接信息"
                onCopied={onCopied}
                fallbackSelectElement={() => bundleTextRef.current}
              />
              <span className="text-xs text-warn">
                复制内容包含密码，请勿发往公开群聊
              </span>
            </div>
          </div>
        )}

        <div className="flex justify-end border-t border-line pt-4">
          <button
            type="button"
            onClick={onAcknowledge}
            className="inline-flex min-h-11 w-full sm:w-auto items-center justify-center rounded-lg bg-brand px-5 py-2.5 text-sm font-medium text-white hover:bg-brand-hover"
          >
            {confirmLabel}
          </button>
        </div>
      </div>
    </Modal>
  );
}
