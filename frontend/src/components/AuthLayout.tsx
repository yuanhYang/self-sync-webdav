import type { ReactNode } from 'react';
import { BrandLogo, ShieldCheckIcon } from './Icons';

const ARCHIVE_HIGHLIGHTS = [
  '支持桌面端与移动端 Zotero 原生 WebDAV 同步',
  '上传阶段流式 SHA-256 校验与原子替换提交',
  '网页登录与 WebDAV 专用凭据隔离，支持一致性热备份',
] as const;

const MOBILE_CAPABILITIES = ['原生 WebDAV', 'SHA-256 校验', '独立凭据'] as const;

export function AuthLayout({
  children,
  banner,
}: {
  children: ReactNode;
  banner?: ReactNode;
}) {
  return (
    <div className="min-h-dvh bg-canvas flex flex-col lg:grid lg:grid-cols-[minmax(0,0.92fr)_minmax(0,1.08fr)]">
      {/* Left Archival Brand Panel (Desktop >= 1024px) */}
      <aside className="hidden lg:flex flex-col justify-between auth-brand-panel text-white p-10 xl:p-14">
        <div className="flex items-center gap-3.5">
          <span className="inline-flex h-11 w-11 items-center justify-center rounded-xl bg-white/10 ring-1 ring-white/15 text-white">
            <BrandLogo className="h-6 w-6" />
          </span>
          <div>
            <div className="text-lg font-semibold tracking-tight text-white">Zotero 同步服务</div>
            <div className="font-mono text-[11px] tracking-widest text-white/60 uppercase">
              SELF-HOSTED WEBDAV ARCHIVE
            </div>
          </div>
        </div>

        <div className="my-auto max-w-md space-y-6 py-10">
          <h2 className="text-3xl font-semibold tracking-tight leading-snug text-white">
            私有文献库附件同步与空间管理
          </h2>
          <p className="text-sm leading-relaxed text-white/75">
            面向个人与小型研究团队的轻量 WebDAV 同步后端，兼顾数据完整性校验、配额隔离与低成本维护。
          </p>
          <ul className="space-y-3.5 pt-2">
            {ARCHIVE_HIGHLIGHTS.map((item) => (
              <li key={item} className="flex items-start gap-3 text-sm text-white/90">
                <ShieldCheckIcon className="mt-0.5 h-5 w-5 shrink-0 text-[#7AD3EE]" />
                <span>{item}</span>
              </li>
            ))}
          </ul>
        </div>

        <div className="flex items-center justify-between border-t border-white/10 pt-5 font-mono text-xs text-white/55">
          <span>HTTPS · WebDAV · SQLite WAL</span>
          <span>SHA-256 VERIFIED</span>
        </div>
      </aside>

      {/* Mobile / Tablet Archival Hero Header (< 1024px) */}
      <header className="lg:hidden auth-brand-panel text-white px-5 pt-8 pb-8 sm:pt-10 sm:pb-10">
        <div className="mx-auto max-w-[460px] space-y-4">
          <div className="flex items-center gap-3">
            <span className="inline-flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-white/10 ring-1 ring-white/15 text-white">
              <BrandLogo className="h-5 w-5" />
            </span>
            <div>
              <div className="text-lg font-semibold tracking-tight text-white">Zotero 同步服务</div>
              <div className="font-mono text-[10px] tracking-widest text-white/65 uppercase">
                SELF-HOSTED WEBDAV ARCHIVE
              </div>
            </div>
          </div>
          <p className="text-sm leading-relaxed text-white/85">
            私有文献库附件同步与空间管理
          </p>
          <div className="flex flex-wrap gap-2">
            {MOBILE_CAPABILITIES.map((cap) => (
              <span
                key={cap}
                className="inline-flex items-center rounded-full bg-white/10 ring-1 ring-white/15 px-2.5 py-0.5 text-[11px] font-medium text-white/90"
              >
                {cap}
              </span>
            ))}
          </div>
        </div>
      </header>

      {/* Form Container */}
      <main className="flex flex-1 flex-col items-center px-4 pt-6 pb-8 sm:px-8 sm:pt-8 lg:min-h-dvh lg:justify-center lg:py-8">
        <div className="w-full max-w-[460px]">
          {banner}

          <div className="surface-card rounded-2xl p-6 sm:p-8">
            {children}
          </div>

          <p className="mt-6 text-center font-mono text-[11px] tracking-wider text-ink-subtle lg:hidden">
            HTTPS · WebDAV · SHA-256 VERIFIED
          </p>
        </div>
      </main>
    </div>
  );
}
