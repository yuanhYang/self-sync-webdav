import { useState, type RefObject } from 'react';
import { ExternalLinkIcon } from './Icons';

interface Props {
  expanded: boolean;
  onToggle: () => void;
  toggleRef: RefObject<HTMLButtonElement | null>;
  isHttps: boolean;
}

export function ZoteroSetupGuide({expanded, onToggle, toggleRef, isHttps}: Props) {
  const [mobile, setMobile] = useState(() => /Android|iPad|iPhone/i.test(navigator.userAgent));
  const steps = mobile ? [
    ['打开文件同步设置', '在 Zotero 的文献库中打开设置，进入 Account → File Syncing。'],
    ['填写连接参数', isHttps
      ? '在 My Library 中选择 WebDAV，粘贴完整 HTTPS 地址，再填入用户名和 WebDAV 专用密码。'
      : '先通过 HTTPS 打开本页，再将完整地址、用户名和 WebDAV 专用密码填入 My Library 的 WebDAV 设置。'],
    ['验证并下载', '验证服务器并保存设置，打开个人文献库中一份已同步的附件，确认可以下载。'],
  ] : [
    ['打开同步设置', '在 Zotero 的「编辑 → 设置 → 同步」中登录 Zotero 账号。macOS 从 Zotero 菜单进入设置。'],
    ['填写连接参数', '在「文件同步」中为个人文献库选择 WebDAV。协议选 HTTPS，复制主机路径，填入用户名和 WebDAV 专用密码。'],
    ['验证并上传', '点击「验证服务器」。验证成功后，同步一份小附件，在本页查看最近上传记录。'],
  ];
  return (
    <section aria-labelledby="me-guide-heading" className="min-w-0 border-t border-line">
      <h2 id="me-guide-heading">
        <button type="button" ref={toggleRef} onClick={onToggle} aria-expanded={expanded} aria-controls="me-guide-content"
          className="flex w-full scroll-mt-20 items-center justify-between gap-3 px-4 py-4 text-left transition-colors hover:bg-canvas/50 md:px-6">
          <span className="font-semibold">Zotero 配置教程</span>
          <span className="text-sm font-medium text-brand">{expanded ? '收起' : '展开'}</span>
        </button>
      </h2>
      <div hidden={!expanded} id="me-guide-content" className="px-4 pb-4 md:px-6 md:pb-6">
        <div role="group" aria-label="选择配置设备" className="inline-flex max-w-full gap-1 rounded-xl bg-canvas-subtle p-1">
          {['电脑端', '手机与平板'].map((label, i) => {
            const selected = mobile === (i === 1);
            return <button key={label} type="button" aria-pressed={selected} onClick={() => setMobile(i === 1)}
              className={`min-h-10 rounded-lg px-4 text-sm font-medium transition-colors ${selected ? 'bg-surface text-brand shadow-xs' : 'text-ink-muted hover:text-ink'}`}>{label}</button>;
          })}
        </div>
        <ol className="my-4 space-y-4">
          {steps.map(([title, instruction], index) => (
            <li key={title} className="flex gap-3">
              <span aria-hidden="true" className="grid size-6 shrink-0 place-items-center rounded-full bg-brand-soft ring-1 ring-brand-border/60 text-xs font-semibold text-brand">{index + 1}</span>
              <div><h3 className="text-sm font-semibold leading-6">{title}</h3>
                <p className="mt-0.5 max-w-prose text-sm leading-relaxed text-ink-muted">{instruction}</p></div>
            </li>
          ))}
        </ol>
        <details className="border-t border-line text-sm">
          <summary className="cursor-pointer py-3 font-medium text-ink">验证失败？查看排查方法</summary>
          <ul className="mb-4 list-disc space-y-2 pl-5 text-ink-muted">
            <li><strong>401</strong>　核对用户名和 WebDAV 专用密码。重置密码后，各设备都需更新。</li>
            <li><strong>404 / 405</strong>　复制本页的账号地址，Zotero 会自动追加 /zotero/。</li>
            <li><strong>手机无法连接</strong>　检查 HTTPS 地址和证书是否有效。</li>
            <li><strong>507</strong>　查看个人剩余空间；个人配额充足时，请管理员检查全局配额和数据盘。</li>
          </ul>
        </details>
        <p className="border-t border-line pt-3 text-xs leading-relaxed text-ink-muted">
          WebDAV 用于个人文献库附件。群组附件使用 Zotero Storage，条目元数据由 Zotero 同步。{' '}
          <a className="inline-flex items-center gap-1 font-medium text-brand hover:underline" href="https://www.zotero.org/support/sync" target="_blank" rel="noopener noreferrer">官方同步说明<ExternalLinkIcon className="size-3.5" /></a>
        </p>
      </div>
    </section>
  );
}
