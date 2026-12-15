import { Folder } from 'lucide-react';
import { useEffect, useState, type ReactNode } from 'react';
import type { Pip } from './api';

export const STAGES = ['assess', 'plan', 'translate', 'test', 'apply', 'migrate', 'verify'];

export function cx(...c: (string | false | null | undefined)[]) {
  return c.filter(Boolean).join(' ');
}

/** plural(2, 'review') is "2 reviews"; plural(1, 'database') is "1 database". */
export function plural(n: number, word: string, many?: string) {
  return `${n} ${n === 1 ? word : many ?? word + 's'}`;
}

/** pct turns a 0..1 rate into "86%". */
export function pct(rate: number) {
  return `${Math.round((rate ?? 0) * 100)}%`;
}

const cardTone = { line: 'border-line', warn: 'border-warn/40', bad: 'border-bad/40', tgt: 'border-tgt/30' };

/** Card is a bordered section with an optional header. flush drops the body's padding (for tables and lists). */
export function Card({ title, actions, children, className, flush, tone = 'line' }: {
  title?: ReactNode; actions?: ReactNode; children: ReactNode; className?: string; flush?: boolean; tone?: keyof typeof cardTone;
}) {
  return (
    <section className={cx('min-w-0 rounded-lg border bg-surface', cardTone[tone], className)}>
      {(title || actions) && (
        <header className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 border-b border-zone px-4 py-2.5">
          <h3 className="min-w-0 font-semibold">{title}</h3>
          <div className="flex flex-wrap items-center gap-2">{actions}</div>
        </header>
      )}
      <div className={flush ? undefined : 'p-4'}>{children}</div>
    </section>
  );
}

type Tone = 'muted' | 'ok' | 'warn' | 'bad' | 'accent' | 'tgt';

const chipTone: Record<Tone, string> = {
  muted: 'bg-zone text-muted', ok: 'bg-ok-bg text-ok', warn: 'bg-warn-bg text-warn',
  bad: 'bg-bad-bg text-bad', accent: 'bg-accent-bg text-accent', tgt: 'bg-tgt-bg text-tgt',
};

export function Chip({ children, tone = 'muted', mono }: { children: ReactNode; tone?: Tone; mono?: boolean }) {
  return <span className={cx('inline-flex items-center gap-1 rounded px-2 py-px text-[11.5px] font-normal whitespace-nowrap', mono && 'font-mono', chipTone[tone])}>{children}</span>;
}

const classTone: Record<string, Tone> = { easy: 'ok', medium: 'warn', hard: 'bad' };

/** ClassChip shows a database's difficulty: easy, medium or hard. */
export function ClassChip({ c }: { c: string }) {
  if (!c) return <span className="text-xs font-normal text-muted">not assessed yet</span>;
  return <Chip tone={classTone[c] ?? 'muted'}>{c}</Chip>;
}

/** Badge is the small count of things waiting for a person. */
export function Badge({ n }: { n: number }) {
  if (!n) return null;
  return <span className="rounded-full bg-warn-bg px-1.5 font-mono text-[11px] font-normal text-warn">{n}</span>;
}

const pipStyle: Record<Pip, string> = {
  done: 'bg-ok', running: 'bg-accent animate-pulse', waiting: 'bg-warn', failed: 'bg-bad', todo: 'bg-line',
  skipped: 'bg-surface border border-dashed border-line',
};

/** StageBar draws the seven stages as one bar, with "4 of 7 · test" under it until all are done.
 *  Skipped stages (migrate and verify of a database read from schema files) never run: with the
 *  others done, the bar says the schema is migrated. */
export function StageBar({ pips }: { pips: Pip[] }) {
  const n = STAGES.length;
  const at = pips.findIndex((p) => p !== 'done' && p !== 'skipped');
  const skipped = pips.includes('skipped');
  const label = at >= 0 ? `${at} of ${n} stages done, ${STAGES[at]} ${pips[at] === 'todo' ? 'not started' : pips[at]}`
    : skipped ? 'Schema migrated. No data: read from files' : `All ${n} stages done`;
  return (
    <div className="min-w-[110px]">
      <div role="img" aria-label={label} title={label} className="flex h-1.5 overflow-hidden rounded-full bg-line">
        {pips.map((p, i) => <i key={i} className={cx('box-border block flex-1', pipStyle[p])} />)}
      </div>
      {at >= 0 && <div className="mt-[3px] text-[11px] text-muted">{at + 1} of {n} · {STAGES[at]}</div>}
      {at < 0 && skipped && <div className="mt-[3px] text-[11px] text-muted">Schema migrated. No data: read from files</div>}
    </div>
  );
}

/** StatusChip is a migration's status. One read from schema files and applied is finished: "schema applied". */
export function StatusChip({ m }: { m: { status: string; finished?: boolean } }) {
  if (m.finished && m.status === 'APPLIED') return <Chip tone="ok">schema applied</Chip>;
  return <Chip tone={statusTone(m.status)}>{statusLabel(m.status)}</Chip>;
}

export function statusTone(s: string): 'ok' | 'warn' | 'bad' | 'accent' | 'muted' {
  if (s === 'VERIFIED') return 'ok';
  if (s === 'FAILED') return 'bad';
  if (['WAITING', 'NEEDS_REVIEW', 'HELD'].includes(s)) return 'warn';
  if (s.endsWith('ING') || s === 'SUBMITTED') return 'accent';
  return 'muted';
}

/** statusLabel is a migration status in plain words: "NEEDS_REVIEW" is "needs review". */
export function statusLabel(s: string) {
  return s.toLowerCase().replace(/_/g, ' ');
}

type ButtonKind = 'default' | 'primary' | 'danger' | 'accent';

// A filled (primary) button means a person is needed; the outlines are optional actions.
const buttonKind: Record<ButtonKind, string> = {
  default: 'border-line bg-surface text-ink hover:bg-zone',
  primary: 'border-accent bg-accent text-surface hover:opacity-90 font-medium',
  danger: 'border-bad/60 text-bad bg-surface hover:bg-bad-bg',
  accent: 'border-accent bg-surface text-accent hover:bg-accent-bg font-medium',
};

function buttonCls(kind: ButtonKind, small?: boolean) {
  return cx('inline-flex items-center justify-center gap-1.5 rounded-md border whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50',
    small ? 'min-h-8 px-2.5 text-[12.5px]' : 'min-h-9 px-3.5 text-[13.5px]', buttonKind[kind]);
}

export function Button({ children, onClick, kind = 'default', disabled, title, small, type = 'button' }: {
  children: ReactNode; onClick?: () => void; kind?: ButtonKind; disabled?: boolean; title?: string; small?: boolean; type?: 'button' | 'submit';
}) {
  return <button type={type} title={title} disabled={disabled} onClick={onClick} className={buttonCls(kind, small)}>{children}</button>;
}

/** LinkButton is a link drawn as a button. */
export function LinkButton({ children, href, kind = 'default', small }: { children: ReactNode; href: string; kind?: ButtonKind; small?: boolean }) {
  return <a href={href} className={buttonCls(kind, small)}>{children}</a>;
}

/** Toggle is a row of filters, one of them on: links when an option has an href, buttons otherwise. */
export function Toggle({ label, options }: { label: string; options: { label: ReactNode; on: boolean; href?: string; onClick?: () => void }[] }) {
  return (
    <div role="group" aria-label={label} className="flex flex-wrap gap-1 text-[13px]">
      {options.map((o, i) => {
        const cls = cx('flex min-h-8 items-center gap-1.5 rounded-md border px-3', o.on ? 'border-accent bg-accent-bg font-semibold text-ink' : 'border-line bg-surface text-muted hover:bg-zone');
        return o.href
          ? <a key={i} href={o.href} aria-current={o.on ? 'true' : undefined} className={cls}>{o.label}</a>
          : <button key={i} type="button" aria-pressed={o.on} onClick={o.onClick} className={cls}>{o.label}</button>;
      })}
    </div>
  );
}

export const inputCls = 'box-border min-h-10 w-full rounded-md border border-line bg-surface px-3 text-ink placeholder:text-muted/70 focus:border-accent focus:outline-2 focus:outline-accent-bg disabled:bg-zone disabled:text-muted';
export const th = 'px-2 py-2 text-left font-medium';
export const linkCls = 'text-accent hover:underline';

export function Code({ children, className }: { children: string; className?: string }) {
  return <pre className={cx('overflow-x-auto rounded-md border border-line bg-bg p-3 font-mono text-[12px] leading-relaxed whitespace-pre', className)}>{children}</pre>;
}

export function Empty({ children }: { children: ReactNode }) {
  return <p className="px-4 py-6 text-center text-sm text-muted">{children}</p>;
}

export function Notice({ tone = 'muted', children }: { tone?: 'ok' | 'bad' | 'warn' | 'muted'; children: ReactNode }) {
  const t = { ok: 'border-ok/40 bg-ok-bg text-ok', bad: 'border-bad/40 bg-bad-bg text-bad', warn: 'border-warn/40 bg-warn-bg text-warn', muted: 'border-line bg-zone text-muted' }[tone];
  return <div role={tone === 'bad' ? 'alert' : 'status'} className={cx('rounded-md border px-3 py-2 text-[13px] break-words', t)}>{children}</div>;
}

/** ActionResult shows what a person's action answered, or why it failed. */
export function ActionResult({ act }: { act: { msg?: string; err?: string } }) {
  if (act.err) return <Notice tone="bad">{act.err}</Notice>;
  if (act.msg) return <Notice tone="ok"><span className="whitespace-pre-wrap">{act.msg}</span></Notice>;
  return null;
}

/** MekoBox says what a form makes in Meko: the project, then a row per folder. */
export function MekoBox({ title, rows }: { title: ReactNode; rows: { folder: string; text: ReactNode }[] }) {
  return (
    <div className="rounded-lg border border-line bg-bg text-[13px]">
      <div className="flex items-center gap-2 border-b border-zone px-3.5 py-2.5">
        <Folder size={16} className="shrink-0 text-ok" aria-hidden="true" /><span className="min-w-0 break-words">{title}</span>
      </div>
      <dl className="grid grid-cols-[minmax(96px,auto)_1fr] gap-x-4 gap-y-2 py-3 pr-3.5 pl-[38px]">
        {rows.map((r) => (
          <div key={r.folder} className="contents">
            <dt className="font-mono text-[12.5px]">{r.folder}</dt>
            <dd className="min-w-0 break-words text-muted">{r.text}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

/** useAction runs a person's action and reports its result or error. */
export function useAction(): [(fn: () => Promise<any>) => Promise<void>, { busy: boolean; msg?: string; err?: string }] {
  const [s, setS] = useState<{ busy: boolean; msg?: string; err?: string }>({ busy: false });
  const run = async (fn: () => Promise<any>) => {
    setS({ busy: true });
    try {
      const r = await fn();
      setS({ busy: false, msg: typeof r?.result === 'string' ? r.result : 'Done.' });
    } catch (e: any) {
      setS({ busy: false, err: String(e?.message ?? e) });
    }
  };
  return [run, s];
}

export function ago(iso?: string): string {
  if (!iso) return '';
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 60) return `${Math.max(0, Math.round(s))}s ago`;
  if (s < 3600) return `${Math.round(s / 60)}m ago`;
  if (s < 86400) return `${Math.round(s / 3600)}h ago`;
  return new Date(iso).toLocaleDateString();
}

// behindMeko says whether Meko serves this page (at /ext/…), so Meko's own pages are on this site.
const behindMeko = () => location.pathname.includes('/ext/');

/** LinkMekoCloud is the one way to link from the factory: Meko's own settings page, where a person
 *  signs in. It opens in a new tab, so the page the person was on stays open and goes on by itself
 *  once Meko is linked. Behind Meko (/ext/…) that page is on the same site; at the factory's own
 *  address it isn't, so it says where to go instead. */
export function LinkMekoCloud({ kind = 'primary' }: { kind?: ButtonKind }) {
  if (behindMeko()) {
    return <a href="/settings/meko-cloud" target="_blank" rel="noopener" className={buttonCls(kind)}>Link Meko Cloud</a>;
  }
  return <span className="text-[12.5px] text-muted">In Meko: Settings › Meko Cloud, or run <code className="font-mono">meko cloud-link</code></span>;
}

/** MekoLink opens a page of the Meko this factory runs behind (the whole window, not the frame). At
 *  the factory's own address that page isn't on this site, so it is plain text. */
export function MekoLink({ path, children, className }: { path: string; children: ReactNode; className?: string }) {
  if (!behindMeko()) return <span className={className}>{children}</span>;
  return <a href={path} target="_top" className={cx(linkCls, className)}>{children}</a>;
}

/** Dialog is a form in a centred card over the dimmed page. Escape, like Cancel, closes it. */
export function Dialog({ title, sub, onClose, onSubmit, children, footer }: {
  title: ReactNode; sub: ReactNode; onClose: () => void; onSubmit: () => void; children: ReactNode; footer: ReactNode;
}) {
  useEffect(() => {
    const on = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose(); };
    window.addEventListener('keydown', on);
    return () => window.removeEventListener('keydown', on);
  });
  return (
    <div className="fixed inset-0 z-20 flex flex-col items-center overflow-y-auto bg-black/40 px-4 py-10">
      <form role="dialog" aria-modal="true" aria-labelledby="dialog-title" onSubmit={(e) => { e.preventDefault(); onSubmit(); }}
        className="flex w-full max-w-[620px] flex-col rounded-[10px] border border-line bg-surface shadow-2xl">
        <div className="border-b border-zone px-6 pt-5 pb-4">
          <h2 id="dialog-title" className="text-lg font-semibold break-words">{title}</h2>
          <p className="mt-1 text-[12.5px] text-muted">{sub}</p>
        </div>
        <div className="flex flex-col gap-6 px-6 py-5">{children}</div>
        <div className="flex flex-wrap justify-end gap-2 border-t border-zone px-6 py-4">{footer}</div>
      </form>
    </div>
  );
}

/** RadioCard is one choice of a radio group, drawn as a box that lights up when chosen. */
export function RadioCard({ name, checked, onChange, title, sub, children }: {
  name: string; checked: boolean; onChange: () => void; title: string; sub: ReactNode; children?: ReactNode;
}) {
  return (
    <div className={cx('flex flex-col gap-3 rounded-md border p-3', checked ? 'border-accent bg-accent-bg/40' : 'border-line')}>
      <label className="flex cursor-pointer items-start gap-2.5">
        <input type="radio" name={name} checked={checked} onChange={onChange} className="mt-[3px]" />
        <span><span className="font-medium">{title}</span><br /><span className="text-[12.5px] text-muted">{sub}</span></span>
      </label>
      {checked && children}
    </div>
  );
}
