import { useEffect, useState } from 'react';
import { api } from '../api/client';
import type { Me, QuotaRequest } from '../types/api';
import { formatBytes, formatLocalDateTime } from '../utils/format';
import { Modal } from './Modal';

const field = 'block w-full rounded-md border border-line p-2 text-ink bg-surface mt-1';
const primary = 'rounded-md bg-brand px-4 py-2 font-medium text-white disabled:opacity-50';
const action = 'rounded-md border border-line px-3 py-2 font-medium text-brand';
const GB = 1_000_000_000;

type QuotaFormProps = ({ me: Me; request?: never } | { request: QuotaRequest; me?: never }) & {
  onClose: () => void;
  onSaved: () => Promise<void>;
};

export function QuotaForm({me, request, onClose, onSaved}: QuotaFormProps) {
  const account = request ?? me;
  const current = account.quota_bytes;
  const [amount, setAmount] = useState(request ? String(request.target_bytes / GB) : '');
  const [note, setNote] = useState('');
  const [decision, setDecision] = useState<'approved' | 'rejected'>('approved');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const pending = me?.quota_request?.status === 'pending' ? me.quota_request : null;
  const displayed = request ?? pending;
  const rejecting = !!request && decision === 'rejected';
  async function submit() {
    const bytes = Math.round(Number(amount) * GB);
    if (!rejecting && (!Number.isSafeInteger(bytes) || bytes <= current)) {
      setError('目标总配额必须大于当前配额。'); return;
    }
    if (rejecting && !note.trim()) { setError('请填写驳回原因。'); return; }
    setBusy(true); setError('');
    try {
      if (request) await api.reviewQuota(request.id, decision, rejecting ? 0 : bytes, note.trim());
      else await api.submitQuota(bytes, note.trim());
      await onSaved();
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : '提交失败，请刷新后重试。');
    } finally { setBusy(false); }
  }
  return <Modal open title={request ? '审批扩容申请' : pending ? '查看扩容申请' : '申请扩容'} onClose={() => { if (!busy) onClose(); }} disableBackdropClose={busy}>
    <form className="space-y-4 text-sm" onSubmit={e => { e.preventDefault(); if (!busy && !pending) void submit(); }}>
      <p>{account.username} · 已用 {formatBytes(account.used_bytes)} / 当前配额 {formatBytes(current)}</p>
      {displayed && <div className="rounded-lg bg-canvas p-3">
        <p>申请扩至 {formatBytes(displayed.target_bytes)} · {formatLocalDateTime(displayed.created_at)}</p>
        {displayed.reason && <p className="mt-1 break-words">{displayed.reason}</p>}
      </div>}
      {pending ? <p>待管理员处理</p> : <>
        {request && <label className="block">审批决定<select className={field} value={decision} onChange={e => setDecision(e.target.value === 'approved' ? 'approved' : 'rejected')}><option value="approved">批准扩容</option><option value="rejected">驳回申请</option></select></label>}
        {!rejecting && <label className="block">{request ? '批准后的总配额' : '希望扩至的总配额'}（GB）<input autoFocus type="number" required step="any" min="0" className={field} value={amount} onChange={e => setAmount(e.target.value)} /></label>}
        <label className="block">{rejecting ? '驳回原因' : '说明（选填）'}<textarea maxLength={500} required={rejecting} className={field} value={note} onChange={e => setNote(e.target.value)} /></label>
        {error && <p role="alert" className="text-danger">{error}</p>}
        <button type="submit" className={primary} disabled={busy}>{busy ? '正在保存…' : request ? '确认审批' : '提交申请'}</button>
      </>}
    </form>
  </Modal>;
}

export function QuotaInbox({onReviewed}: {onReviewed: (id: number) => Promise<void>}) {
  const [rows, setRows] = useState<QuotaRequest[] | null>(null);
  const [selected, setSelected] = useState<QuotaRequest | null>(null);
  const [version, setVersion] = useState(0);
  const [error, setError] = useState('');
  useEffect(() => {
    const controller = new AbortController();
    setError('');
    api.pendingQuota(controller.signal).then(result => { if (!controller.signal.aborted) setRows(result); })
      .catch(() => { if (!controller.signal.aborted) setError('申请列表读取失败'); });
    return () => controller.abort();
  }, [version]);
  return <section aria-label="扩容申请" className="surface-card rounded-2xl p-5 space-y-3">
    <div className="flex items-center justify-between"><h2 className="font-semibold">待处理扩容申请</h2><button className={action} onClick={() => setVersion(v => v+1)}>刷新申请</button></div>
    {error && <p role="alert">{error}</p>}
    {rows?.map(q => <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line pt-3" key={q.id}>
      <div><strong>{q.username}</strong><p className="text-sm text-ink-muted">已用 {formatBytes(q.used_bytes)} · 当前 {formatBytes(q.quota_bytes)} → 申请 {formatBytes(q.target_bytes)}</p></div>
      <button className={action} onClick={() => setSelected(q)}>处理申请</button>
    </div>)}
    {!error && !rows?.length && <p className="text-sm text-ink-muted">{rows ? '暂无待处理申请' : '正在读取…'}</p>}
    {selected && <QuotaForm request={selected} onClose={() => setSelected(null)} onSaved={async () => {
      setVersion(v => v+1); await onReviewed(selected.user_id);
    }}/>}
  </section>;
}
