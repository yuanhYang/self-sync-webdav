export function SkeletonBlock({ className = '' }: { className?: string }) {
  return <div className={`animate-pulse rounded-lg bg-line/70 ${className}`} aria-hidden="true" />;
}

export function PageBootSkeleton() {
  return (
    <div className="min-h-dvh bg-canvas p-4 md:p-6" aria-busy="true" aria-label="正在加载账号信息">
      <div className="mx-auto max-w-5xl space-y-6">
        <div className="flex items-center justify-between rounded-xl border border-line bg-surface px-5 py-4">
          <SkeletonBlock className="h-6 w-40" />
          <SkeletonBlock className="h-9 w-24" />
        </div>
        <div className="rounded-xl border border-line bg-surface p-6 space-y-4">
          <SkeletonBlock className="h-7 w-48" />
          <SkeletonBlock className="h-4 w-72 max-w-full" />
          <div className="grid grid-cols-1 gap-4 pt-2 md:grid-cols-2">
            <SkeletonBlock className="h-32 w-full" />
            <SkeletonBlock className="h-32 w-full" />
          </div>
        </div>
      </div>
    </div>
  );
}
