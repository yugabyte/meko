import { Check, PencilLine, X } from 'lucide-react';
import { useEffect, useState } from 'react';
import { api, dbHref, go, href, q, useData, type Review } from '../api';
import { ActionResult, Button, Card, Chip, Code, Empty, Notice, Toggle, ago, cx, linkCls, useAction } from '../ui';
import { kindName } from './Database';
import type { ProjectProps } from './Project';

const kindLabel: Record<string, string> = {
  implement_test_prompt: 'implement, test, prompt', create_ddl: 'new type / function', escalate: 'escalation',
  ddl_problem: 'DDL problem',
};

type Level = 'high' | 'medium' | 'low';
// How sure the translation's author was: the chip in the list, and the band on the review.
const LEVEL: Record<Level, { n: number; tone: 'ok' | 'warn' | 'bad'; band: string; text: string; on: string; off: string }> = {
  high: { n: 3, tone: 'ok', band: 'border-ok/40 bg-ok-bg', text: 'text-ok', on: 'bg-ok', off: 'bg-ok/25' },
  medium: { n: 2, tone: 'warn', band: 'border-warn/40 bg-warn-bg', text: 'text-warn', on: 'bg-warn', off: 'bg-warn/25' },
  low: { n: 1, tone: 'bad', band: 'border-bad/40 bg-bad-bg', text: 'text-bad', on: 'bg-bad', off: 'bg-bad/25' },
};
const level = (c?: string) => LEVEL[(c ?? '').toLowerCase() as Level];

const objectName = (r: Review) => r.object.replace(/^construct:/, '');
const typeOf = (r: Review) => kindName(r.object_kind) || kindLabel[r.kind] || r.kind;

function tests(r: Review) {
  const p = r.proposal ?? {};
  return p.tests_total ? `${p.tests_passed ?? 0} of ${p.tests_total} tests pass` : '';
}

/** Reviews is the project's review inbox: the translations waiting for a person on the left, the chosen one on the right. */
export default function Reviews({ p, reload, id }: ProjectProps & { id?: string }) {
  const [filter, setFilter] = useState<'open' | 'decided'>('open');
  const { data: all, reload: again } = useData<Review[]>(`reviews?project=${q(p.name)}&status=`);
  const open = all?.filter((r) => r.status === 'open');
  const decided = all?.filter((r) => r.status !== 'open');
  const list = filter === 'open' ? open : decided;
  const selected = id ? Number(id) : list?.[0]?.id;
  // A review opened by its link shows in the list it belongs to.
  const linked = id ? all?.find((r) => r.id === Number(id)) : undefined;
  useEffect(() => { if (linked) setFilter(linked.status === 'open' ? 'open' : 'decided'); }, [linked?.id, linked?.status]);
  // Another list: its first review shows, not the one picked in the other list.
  const pick = (f: 'open' | 'decided') => { setFilter(f); if (id) go('p', p.name, 'reviews'); };
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <p className="text-[12.5px] text-muted">Translations the factory wasn't sure of. Nothing here is applied to a target database until you decide.</p>
        <Toggle label="Which reviews" options={[
          { label: `Open ${open?.length ?? ''}`, on: filter === 'open', onClick: () => pick('open') },
          { label: `Decided ${decided?.length ?? ''}`, on: filter === 'decided', onClick: () => pick('decided') },
        ]} />
      </div>
      <div className="flex flex-wrap items-start gap-4">
        <div className="flex min-w-0 flex-[1_1_260px] flex-col overflow-hidden rounded-lg border border-line bg-surface">
          {list?.length === 0 && <Empty>{filter === 'open' ? 'Nothing waits for you.' : 'Nothing decided yet.'}</Empty>}
          {list?.map((r) => {
            const lv = level(r.confidence);
            return (
              <a key={r.id} href={href('p', p.name, 'reviews', String(r.id))} aria-current={r.id === selected ? 'true' : undefined}
                className={cx('flex flex-col gap-1.5 border-b border-l-[3px] border-b-zone px-3.5 py-3 last:border-b-0',
                  r.id === selected ? 'border-l-accent bg-accent-bg/40' : 'border-l-transparent hover:bg-bg')}>
                <span className="font-mono text-[13px] font-medium break-all">{objectName(r)}</span>
                <span className="flex flex-wrap gap-x-1.5 gap-y-1 text-[11.5px] text-muted"><span>{typeOf(r)}</span><span>{r.migration_id.replace('/', ' / ')}</span></span>
                <span className="flex flex-wrap items-center gap-1.5 text-xs text-muted">
                  {lv && <Chip tone={lv.tone}><span className="font-medium">{r.confidence} confidence</span></Chip>}
                  {r.status !== 'open' && <Chip tone={r.status === 'rejected' ? 'bad' : 'ok'}>{r.status}</Chip>}
                  <span>{[tests(r), ago(r.created_at)].filter(Boolean).join(' · ')}</span>
                </span>
              </a>
            );
          })}
        </div>
        <div className="min-w-0 flex-[3_1_520px]">
          {selected ? <ReviewDetail key={selected} project={p.name} id={selected} onDecided={() => { again(); reload(); }} /> : null}
        </div>
      </div>
    </div>
  );
}

function ReviewDetail({ project, id, onDecided }: { project: string; id: number; onDecided: () => void }) {
  const { data: r, error, reload } = useData<Review>(`reviews/${id}`);
  const [mode, setMode] = useState<'view' | 'edit' | 'reject'>('view');
  const [sql, setSql] = useState('');
  const [note, setNote] = useState('');
  const [saveRule, setSaveRule] = useState(false);
  const [run, act] = useAction();
  useEffect(() => { setMode('view'); setNote(''); }, [id]);
  if (error && !r) return <Notice tone="bad">{error}</Notice>;
  if (!r) return null;
  const p = r.proposal ?? {};
  const decide = (action: string) => run(async () => {
    const res = await api(`reviews/${r.id}/decide`, { action, note, sql: action === 'edit' ? sql : undefined, save_rule: action === 'edit' && saveRule });
    reload();
    onDecided();
    setMode('view');
    return res;
  });
  const open = r.status === 'open';
  const candidate: string = (p.sql as string) ?? '';
  // A proposal is whatever its author wrote: show a line that isn't text as text, never crash on it.
  const line = (v: unknown): string => typeof v === 'string' ? v
    : v && typeof v === 'object' && 'name' in v && 'error' in v ? `${(v as any).name}: ${(v as any).error}` : JSON.stringify(v);
  const failures: string[] = Array.isArray(p.failures) ? p.failures.map(line) : [];
  const lv = level(r.confidence);
  const type = kindName(r.object_kind);
  // The sentence beside the confidence: only what the proposal says about its tests and attempts.
  const evidence = [tests(r), p.attempts ? `after ${p.attempts} attempt${p.attempts === 1 ? '' : 's'}` : ''].filter(Boolean).join(' ');
  return (
    <Card flush
      title={<span className="flex flex-wrap items-center gap-2">
        {type && <span className="rounded bg-zone px-2 py-px text-[11.5px] font-medium">{type}</span>}
        <span className="font-mono font-medium break-all">{r.migration_id.split('/')[1] ?? r.migration_id} · {objectName(r)}</span>
      </span>}
      actions={<><span className="text-[11.5px] text-muted">#{r.id} · {kindLabel[r.kind] ?? r.kind} · {ago(r.created_at)}</span>
        <a href={dbHref(project, r.migration_id)} className={cx(linkCls, 'text-[12.5px]')}>Open the database</a></>}>
      <div className="flex flex-col gap-3.5 p-4">
        {lv && (
          <div className={cx('flex flex-wrap items-center gap-x-4 gap-y-3 rounded-lg border px-3.5 py-3', lv.band)}>
            <div className="flex flex-col gap-1">
              <span className="text-[11.5px] text-muted">Confidence</span>
              <span className="flex items-center gap-2">
                <span className={cx('text-lg font-semibold capitalize', lv.text)}>{r.confidence}</span>
                <span role="img" aria-label={`${lv.n} of 3`} className="flex gap-[3px]">
                  {[1, 2, 3].map((i) => <i key={i} className={cx('block h-1.5 w-[18px] rounded-sm', i <= lv.n ? lv.on : lv.off)} />)}
                </span>
              </span>
            </div>
            {evidence && <span className="flex-[1_1_280px] text-[13px] leading-normal">{evidence}.</span>}
          </div>
        )}
        {r.signature && (
          <div className="text-[12.5px] text-muted">
            {r.kind === 'implement_test_prompt'
              ? <>Sent to review because of <span className="font-mono text-ink break-all">{r.signature}</span>, which had no rule yet.</>
              : <>Construct <span className="font-mono text-ink break-all">{r.signature}</span></>}
          </div>
        )}
        {p.test_result && (
          <Notice tone={String(p.test_result).match(/^(\d+) \/ \1 tests passed|^passed/) ? 'ok' : 'muted'}>
            Tests on a test branch of the target{p.sandbox_branch ? <> (<span className="font-mono">{p.sandbox_branch}</span>)</> : ''}: {String(p.test_result)}
          </Notice>
        )}
        {p.notes && <p className="text-[13px]"><b>Notes:</b> {String(p.notes)}</p>}
        {p.model && <p className="text-[12px] text-muted">Written by model {String(p.model)}</p>}

        {(p.tsql || candidate) && (
          <div className="grid grid-cols-[repeat(auto-fit,minmax(min(260px,100%),1fr))] gap-3">
            {p.tsql && <div className="min-w-0"><div className="mb-1 text-[11.5px] font-semibold text-muted">T-SQL (source)</div><Code className="max-h-96">{String(p.tsql)}</Code></div>}
            {candidate && <div className="min-w-0"><div className="mb-1 text-[11.5px] font-semibold text-muted">PostgreSQL (proposed)</div><Code className="max-h-96 border-ok/40">{candidate}</Code></div>}
          </div>
        )}
        {p.rule && !p.tsql && <div><div className="mb-1 text-[11.5px] font-semibold text-muted">Proposed rule</div><Code>{JSON.stringify(p.rule, null, 2)}</Code></div>}
        {failures.length > 0 && (
          <div>
            <div className="mb-1 text-[11.5px] font-semibold text-muted">Failing tests ({failures.length}{p.tests_total ? ` of ${p.tests_total}` : ''})</div>
            <ul className="flex flex-col divide-y divide-bad/25 rounded-md border border-bad/40 bg-bad-bg text-[12.5px]">
              {failures.map((f, i) => <li key={i} className="px-3 py-2 break-words">{f}</li>)}
            </ul>
          </div>
        )}
        {Array.isArray(p.history) && p.history.length > 0 && (
          <details><summary className="cursor-pointer text-[13px] text-accent">Attempt history ({p.history.length})</summary>
            <ul className="mt-1 list-disc pl-5 text-[12px] text-muted">{p.history.map((h: unknown, i: number) => <li key={i}>{line(h)}</li>)}</ul></details>
        )}
        {p.tests_sql && (
          <details><summary className="cursor-pointer text-[13px] text-accent">{p.tests_total ? `All ${p.tests_total} tests` : 'Tests'}</summary>
            <Code className="mt-2 max-h-80">{String(p.tests_sql)}</Code></details>
        )}

        {open ? (
          <div className="flex flex-col gap-2.5 border-t border-zone pt-3.5">
            {mode === 'edit' && (
              <>
                <label htmlFor="rv-sql" className="text-[11.5px] font-semibold text-muted">Your PostgreSQL</label>
                <textarea id="rv-sql" value={sql} onChange={(e) => setSql(e.target.value)} rows={14} spellCheck={false} className="w-full rounded-md border border-line bg-bg p-2 font-mono text-[12px]" />
              </>
            )}
            {mode === 'edit' && r.signature && (
              <label className="flex items-start gap-1.5 text-[12.5px] text-muted">
                <input type="checkbox" checked={saveRule} onChange={(e) => setSaveRule(e.target.checked)} className="mt-[3px]" />
                Also save my SQL as the rule for this pattern, even if one already covers it (it becomes the new version when promoted)
              </label>
            )}
            <input value={note} onChange={(e) => setNote(e.target.value)} aria-label={mode === 'reject' ? 'Why you reject it' : 'Note'}
              placeholder={mode === 'reject' ? 'Why (stored with the rejected example)' : 'Note (optional): the domain fact behind your decision'}
              className="min-h-9 rounded-md border border-line bg-bg px-2 text-[13px]" />
            <div className="flex flex-wrap gap-2">
              {mode === 'view' && <>
                <Button kind="primary" disabled={act.busy} onClick={() => decide('accept')}><Check size={14} aria-hidden="true" /> Accept</Button>
                <Button disabled={act.busy} onClick={() => { setSql(candidate); setMode('edit'); }}><PencilLine size={14} aria-hidden="true" /> Edit the PostgreSQL</Button>
                <Button kind="danger" disabled={act.busy} onClick={() => setMode('reject')}><X size={14} aria-hidden="true" /> Reject</Button>
              </>}
              {mode === 'edit' && <><Button kind="primary" disabled={act.busy} onClick={() => decide('edit')}>Save edit</Button><Button onClick={() => setMode('view')}>Cancel</Button></>}
              {mode === 'reject' && <><Button kind="danger" disabled={act.busy} onClick={() => decide('reject')}>Reject</Button><Button onClick={() => setMode('view')}>Cancel</Button></>}
            </div>
            <p className="text-xs leading-normal text-muted">Accept or edit saves a private rule for this database, which you can promote from Rules. Reject saves it as an example the factory never proposes again. An escalation accepted with no SQL is left out of the schema.</p>
          </div>
        ) : (
          <Notice tone={r.status === 'rejected' ? 'bad' : 'ok'}>Decided: {r.status}{p.decision_note ? `, ${p.decision_note}` : ''}</Notice>
        )}
        <ActionResult act={act} />
      </div>
    </Card>
  );
}
