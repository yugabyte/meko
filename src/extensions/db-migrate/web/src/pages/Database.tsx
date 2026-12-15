import { ChevronDown, ChevronRight, Copy, Play, RotateCcw, XCircle } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { api, dbHref, href, migPath, q, useData, type Connection, type FactoryEvent, type Migration, type Pip, type Review, type Task } from '../api';
import { ActionResult, Button, Chip, ClassChip, Code, LinkButton, LinkMekoCloud, Notice, StatusChip, Toggle, ago, cx, linkCls, pct, plural, useAction } from '../ui';
import type { ProjectProps } from './Project';

interface Detail extends Migration {
  assessment?: { class: string; hit_rate: number; known: number; total: number; reasons: string[]; tables: number;
    code_objects: Record<string, number>; objects?: { name: string; kind: string; sigs: string[] }[]; signatures: { sig: string; category: string; known: boolean; scope?: string; strategy?: string; objects: string[];
      learned_in?: string; approved_by?: string; promoted_by?: string; source?: string }[];
    run?: string; previous?: { class: string; hit_rate: number; known: number; total: number; run?: string }[];
    context_sources?: string[]; org_context_version?: number; fleet_context_version?: number };
  plan?: { source_gb: number; target_gb: number; copy_hours: number; translation_effort_hours: number; strategy: string; strategy_reason: string; target_cluster?: string;
    est_duration_hours: number; target_db?: string; table_order?: string[];
    size_not_estimated?: boolean }; // no stats.json: sizes and copy time are 0 and mean "not estimated"
  stage_runs: { id: number; stage: string; run_label: string; status: string; started_at: string; finished_at?: string; summary?: Record<string, any> }[];
  objects: { object: string; kind: string; status: string; pg_sql?: string; test_result?: string; rule_refs?: string[]; attempts: number; review_id?: number }[];
  reviews: Review[];
  tasks: Task[];
  files: Record<string, string>;
  /** The rules this database taught and the constructs Test left without one, as they stand now.
   *  test.json alone doesn't say: Test's last run lists only what had no rule when it started. */
  test_constructs?: StageView['constructs'];
}

type Sig = NonNullable<Detail['assessment']>['signatures'][number];

// What a translate or a test run made of every object: translate.json and test.json have the same
// rows, so an object can be followed from one stage to the next.
interface StageView {
  stage: string; at: string; branch?: string; gate?: string; problems?: string[]; counts: Record<string, number>;
  tables: { name: string; written: string; uses: string[]; drafted?: string[]; status: string; note?: string; waits_for?: string[] }[];
  objects: { object: string; kind: string; written: string; status: string; test_result?: string; attempts: number; rules?: string[]; review_id?: number; notes?: string }[];
  constructs: { sig: string; category: string; uses: number; handled: string; result?: string }[];
}

const KIND: Record<string, string> = { proc: 'stored procedure', procedure: 'stored procedure', func: 'function' };

/** kindName is a code object's type as people say it: "proc" is "stored procedure". */
export function kindName(kind?: string) {
  return kind ? KIND[kind] ?? kind : '';
}

// Where a known construct's rule came from: another database of the fleet (who approved and
// promoted it), this database, or the built-in set.
function provenance(s: Sig, self: string, project: string) {
  if (!s.known) return '';
  if (s.learned_in && s.learned_in !== self) {
    return (
      <>learned in <a className={linkCls} href={dbHref(project, s.learned_in)}>{s.learned_in}</a>
        {s.approved_by ? ` · approved by ${s.approved_by.replace('policy:auto_apply_if_tests_pass', 'tests (policy)')}` : ''}
        {s.promoted_by ? ` · promoted by ${s.promoted_by}` : ''}</>
    );
  }
  if (s.source === 'seed') return 'built in';
  if (s.learned_in === self) return 'learned here';
  // A rule promoted to global no longer says which database taught it (no names leave a project).
  if (s.approved_by || s.promoted_by) {
    return [s.approved_by ? `approved by ${s.approved_by.replace('policy:auto_apply_if_tests_pass', 'tests (policy)')}` : '',
      s.promoted_by ? `promoted by ${s.promoted_by}` : ''].filter(Boolean).join(' · ');
  }
  return '';
}

// What happens to a construct no rule covers, by the policy's strategy for it.
const STRATEGY: Record<string, string> = {
  create_ddl: 'no rule: an agent writes and tests one',
  implement_test_prompt: 'no rule: an agent translates and tests it, then you review',
  escalate: 'no rule: it comes to you',
};

// For a database assessed again (a held one, on release): the class it had, the class it has now,
// and the fleet rules other databases taught that made the difference.
function Learned({ d, project }: { d: Detail; project: string }) {
  const a = d.assessment!;
  const prev = a.previous?.[a.previous.length - 1];
  const taught = (a.signatures ?? []).filter((s) => s.known && s.scope === 'fleet' && s.learned_in && s.learned_in !== d.id);
  if (!prev && taught.length === 0) return null;
  const from = [...new Set(taught.map((s) => s.learned_in!))];
  return (
    <div className="mb-3 flex flex-col gap-1.5 rounded-md border border-ok/40 bg-ok-bg px-3 py-2 text-[13px]">
      {prev && (
        <span className="flex flex-wrap items-center gap-1.5">
          Assessed again{a.run ? ` in run ${a.run}` : ''}: was <ClassChip c={prev.class} /> {pct(prev.hit_rate)} ({prev.known}/{prev.total}){prev.run ? ` in run ${prev.run}` : ''}
          → now <ClassChip c={a.class} /> {pct(a.hit_rate)} ({a.known}/{a.total})
        </span>
      )}
      {taught.length > 0 && (
        <span>
          {plural(taught.length, 'construct')} covered by fleet rules learned in{' '}
          {from.map((f, i) => <span key={f}>{i > 0 ? ', ' : ''}<a className={cx(linkCls, 'font-mono')} href={dbHref(project, f)}>{f}</a></span>)}
          : {taught.map((s) => s.sig.replace('sqlserver:', '')).join(', ')}
        </span>
      )}
    </div>
  );
}

interface Trace { Title: string; Turns: { Input: string; Output: string; Reasoning: string; Plan: string[]; Metadata: Record<string, any>; At: string }[] }

const th = 'py-1.5 pr-3 text-left font-medium';
const td = 'py-[7px] pr-3';

/** Database is one source database and its migration: where it comes from and goes, what it needs from a person, and how far it is. */
export default function Database({ p, id }: ProjectProps & { id: string }) {
  const { data: raw, error } = useData<Detail>(`migrations/${migPath(id)}`);
  // The factory sends null for a list with nothing in it yet.
  const d = raw && { ...raw, objects: raw.objects ?? [], reviews: raw.reviews ?? [], tasks: raw.tasks ?? [], pips: raw.pips ?? [], files: raw.files ?? {} };
  const [run, act] = useAction();
  // The stage whose details show. Nobody picked one: the current stage (see currentStage). The page
  // is keyed by its database, so the pick, like the rest of its state, starts over on another one.
  const [picked, setPicked] = useState<number | null>(null);
  if (error && !d) return <Notice tone="bad">{error}. <a href={href('p', p.name, 'fleets')} className="underline">See the fleet board</a></Notice>;
  if (!d) return null;
  if (d.project && d.project !== p.name) {
    return <Notice><span className="font-mono">{d.id}</span> belongs to the project <a href={dbHref(d.project, d.id)} className="underline">{d.project}</a>.</Notice>;
  }
  const verify = parse(d.files?.['verify.json']);
  const verifyTables: any[] = verify?.tables ?? []; // null when the database has no tables
  const copy = parse(d.files?.['copy.json']);
  const a = d.assessment;
  const codeObjects = Object.values(a?.code_objects ?? {}).reduce((x, y) => x + y, 0);
  const done = (o: Detail['objects'][number]) => o.status === 'accepted' || o.status === 'approved';
  const tested = d.objects.filter(done).length;
  const tv = parse(d.files?.['translate.json']) as StageView | null;
  const sv = parse(d.files?.['test.json']) as StageView | null;
  const learned = (d.test_constructs ?? sv?.constructs ?? []).filter(taught).length;
  const openReviews = d.reviews.filter((r) => r.status === 'open');
  const over = d.finished || ['VERIFIED', 'CANCELLED'].includes(d.status);
  const sized = d.plan && !d.plan.size_not_estimated;
  const release = () => run(() => api('release', { project: p.name, fleet: d.fleet, ids: [d.id] }));
  const retry = () => run(() => api(`migrations/${migPath(d)}/retry`, {}));
  // What needs a person here, the most pressing first. It gets the page's one filled button.
  const needsReview = openReviews.length > 0;
  const needsRetry = !needsReview && d.status === 'FAILED';
  const needsRelease = !needsReview && d.status === 'HELD';
  const needs = needsReview ? openReviews.length : needsRetry || needsRelease ? 1 : 0;

  const holds = [a ? plural(a.tables, 'table') : '', a ? plural(codeObjects, 'code object') : '', sized ? `${d.plan!.source_gb.toFixed(3)} GB` : ''].filter(Boolean).join(' · ');
  const waitWord = d.waits_for === 'link' ? 'for Meko Cloud' : d.waits_for === 'cores' ? 'for Postgres cores' : '';
  const stageNote: Record<number, string> = {
    0: a ? `${a.class}, ${pct(a.hit_rate)} known` : '',
    1: d.plan && d.pips[1] === 'done' ? `${sized ? `${d.plan.source_gb.toFixed(2)} GB` : 'size not estimated'}, ${d.plan.translation_effort_hours} h effort` : '',
    2: tv ? `${plural((tv.counts.tables ?? 0) + (tv.counts.objects ?? 0), 'object')} written` : '',
    3: d.pips[3] === 'waiting' && waitWord ? waitWord : openReviews.length > 0 ? plural(openReviews.length, 'review') + ' open' : d.objects.length > 0 && sv ? `${tested} of ${d.objects.length} code objects` : '',
    6: verify ? `${verifyTables.length - verify.mismatched_tables} of ${verifyTables.length} tables match` : '',
  };
  const at = currentStage(d.pips);
  const sel = picked ?? at;
  const stage = STAGE_KEYS[sel];
  const runs = d.stage_runs.filter((r) => r.stage === stage);
  const lastRun = runs[runs.length - 1];
  const tasksOf = (st: string) => d.tasks.filter((t) => t.stage === st);

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <div className="text-[12.5px]">
            <a href={href('p', p.name, 'fleets')} className={linkCls}>Fleet board</a> <span className="text-muted">/</span>{' '}
            <a href={href('p', p.name, 'fleet', d.fleet)} className={cx(linkCls, 'font-mono')}>{d.fleet}</a> <span className="text-muted">/</span>
          </div>
          <h2 className="mt-1 flex flex-wrap items-center gap-2 text-lg font-medium">
            <span className="font-mono break-all">{d.name}</span><ClassChip c={d.class} /><StatusChip m={d} />
          </h2>
        </div>
        <div className="flex flex-wrap gap-2">
          {d.status === 'HELD' && <Button disabled={act.busy} onClick={release}><Play size={14} aria-hidden="true" /> Release</Button>}
          {d.status === 'FAILED' && <Button disabled={act.busy} onClick={retry}><RotateCcw size={14} aria-hidden="true" /> Retry</Button>}
          {!over && <Button kind="danger" disabled={act.busy} onClick={() => run(() => api(`migrations/${migPath(d)}/cancel`, {}))}><XCircle size={14} aria-hidden="true" /> Cancel migration</Button>}
        </div>
      </div>
      <ActionResult act={act} />
      {d.last_error && <Notice tone="bad">{d.last_error}</Notice>}
      {d.waits_for && sel !== at && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-warn/40 bg-warn-bg px-3 py-2 text-[13px] text-warn">
          <span><span className="font-semibold">{STEPS[at]} is waiting {waitWord || 'for the target'}.</span>{d.waits_for === 'link' ? ' Link Meko Cloud to test this translation on Postgres.' : ''}</span>
          <Button small onClick={() => setPicked(null)}>Open {STEPS[at]}</Button>
        </div>
      )}

      <div className="flex flex-wrap items-stretch gap-2">
        <section aria-labelledby="db-src" className="flex min-w-0 flex-[1_1_300px] flex-col rounded-lg bg-zone">
          <h3 id="db-src" className="px-3.5 pt-2.5 text-[11px] font-semibold tracking-wider text-muted uppercase">Source database</h3>
          <dl className="grid grid-cols-[auto_1fr] gap-x-3.5 gap-y-[5px] px-3.5 pt-2 pb-3 text-[13px]">
            <dt className="text-muted">Type</dt><dd>SQL Server</dd>
            <dt className="text-muted">Database</dt><dd className="font-mono text-[12.5px] break-all">{d.source_db || '—'}</dd>
            <dt className="text-muted">Read from</dt>
            <dd>{d.origin === 'live' ? 'live server, with a read-only login' : 'schema files (schema only: finishes at apply)'}</dd>
            {holds && <><dt className="text-muted">Holds</dt><dd>{holds}</dd></>}
          </dl>
        </section>
        <div aria-hidden="true" className="flex-none self-center text-lg text-muted">→</div>
        <TargetPanel key={d.target?.cluster ?? ''} d={d} />
      </div>

      {needs > 0 && (
        <section aria-labelledby="db-act" className="flex flex-col gap-2">
          <h3 id="db-act" className="flex items-center gap-2 text-[15px] font-semibold">
            Needs you<span className="rounded-full bg-warn px-[7px] font-mono text-xs font-medium text-surface">{needs}</span>
          </h3>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2.5 rounded-lg border-2 border-warn bg-surface px-4 py-3.5 shadow-sm">
            {needsReview && <>
              <Need title={<>Review the translation of <span className="font-mono font-medium break-all">{openReviews[0].object.replace(/^construct:/, '')}</span></>}
                text={[kindName(openReviews[0].object_kind), openReviews[0].confidence && `${openReviews[0].confidence} confidence`, testsLine(openReviews[0]),
                  openReviews.length > 1 && `and ${plural(openReviews.length - 1, 'more review')}`].filter(Boolean).join(' · ') + '. Nothing is applied to the target database until you decide.'} />
              <LinkButton kind="primary" href={href('p', p.name, 'reviews', String(openReviews[0].id))}>Review and decide</LinkButton>
            </>}
            {needsRetry && <>
              <Need title="This migration failed" text="Its error is above. Retry runs the failed stage again." />
              <Button kind="primary" disabled={act.busy} onClick={retry}>Retry</Button>
            </>}
            {needsRelease && <>
              <Need title="Held until you release it" text="Hard databases wait so the easier ones can teach the factory first. On release it is assessed again, so it may drop a class." />
              <Button kind="primary" disabled={act.busy} onClick={release}>Release</Button>
            </>}
          </div>
        </section>
      )}

      <section aria-labelledby="db-read" className="flex flex-col gap-3.5 pt-1">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-2 border-b border-line pb-2">
          <h3 id="db-read" className="text-[15px] font-semibold">Stages</h3>
          <span className="text-[12.5px] text-muted">Pick a stage to see what it did. It opens on the stage this database is at.</span>
        </div>

        <div role="tablist" aria-label="Stages" className="grid grid-cols-[repeat(auto-fit,minmax(118px,1fr))] gap-1.5 text-[12.5px]">
          {STEPS.map((label, i) => <Step key={label} n={i + 1} label={label} pip={d.pips[i] ?? 'todo'} note={stageNote[i]} on={i === sel} onClick={() => setPicked(i)} />)}
        </div>

        <div role="tabpanel" id="stage-panel" aria-label={STEPS[sel]} className="flex flex-col gap-4">
          {lastRun && (
            <div className="text-xs text-muted">
              {STEPS[sel]} ran {runs.length === 1 ? 'once' : `${runs.length} times`}; the last run {lastRun.finished_at ? `ended ${ago(lastRun.finished_at)}` : `started ${ago(lastRun.started_at)}`}
              {lastRun.status && lastRun.status !== 'running' ? ` (${lastRun.status.replace(/_/g, ' ')})` : ''}.
            </div>
          )}

          {stage === 'assess' && (a ? (
            <>
              <div>
                <StageHead title="Assessment"><ClassChip c={a.class} /> {a.known} of {plural(a.total, 'construct')} {a.total === 1 ? 'has' : 'have'} a rule ({pct(a.hit_rate)})</StageHead>
                <Learned d={d} project={p.name} />
                {a.reasons?.length > 0 && <ul className="mb-2 list-disc pl-5 text-[13px]">{a.reasons.map((r, i) => <li key={i}>{r}</li>)}</ul>}
                <div className="text-xs text-muted">
                  {plural(a.tables, 'table')} · {Object.entries(a.code_objects ?? {}).map(([k, v]) => `${v} ${k}`).join(', ') || 'no code'} ·
                  {' '}policy v{a.org_context_version}{a.fleet_context_version ? ` + fleet override v${a.fleet_context_version}` : ''}
                </div>
              </div>
              <Sections>
                {a.objects?.length
                  ? <ObjectList rows={assessRows(a)} mode="assess" tables={a.tables} />
                  : <Section title="Objects" summary="listed here when this database is assessed again" />}
                <AssessConstructs d={d} project={p.name} />
              </Sections>
            </>
          ) : <NotYet stage={stage} pip={d.pips[sel]} />)}

          {stage === 'plan' && (d.plan ? (
            <div>
              <StageHead title="Plan">{d.plan.strategy}</StageHead>
              <dl className="grid max-w-[640px] grid-cols-[max-content_1fr] gap-x-4 gap-y-1.5 border-t border-line pt-2 text-[13px]">
                {sized ? <>
                  <dt className="text-muted">Source → target size</dt><dd className="font-mono">{d.plan.source_gb.toFixed(3)} → {d.plan.target_gb.toFixed(3)} GB</dd>
                  <dt className="text-muted">Copy estimate</dt><dd className="font-mono">{d.plan.copy_hours.toFixed(4)} h{copy ? ` (actual ${(copy.seconds / 3600).toFixed(4)} h)` : ''}</dd>
                </> : <>
                  <dt className="text-muted">Size and copy time</dt><dd>not estimated: the schema files have no <span className="font-mono">stats.json</span></dd>
                </>}
                <dt className="text-muted">Translation effort</dt><dd className="font-mono">{d.plan.translation_effort_hours} h</dd>
                <dt className="text-muted">Strategy</dt><dd className="font-mono">{d.plan.strategy}</dd>
              </dl>
              <p className="mt-2 text-xs text-muted">{d.plan.strategy_reason}.{d.plan.table_order?.length ? ` Table order (parents first): ${d.plan.table_order.join(', ')}` : ''}</p>
              <p className="mt-1 text-xs text-muted">Plan is numbers only. The target database is made by Test, the first stage that needs it.</p>
            </div>
          ) : <NotYet stage={stage} pip={d.pips[sel]} />)}

          {stage === 'translate' && (tv ? <>
            <div>
              <StageHead title="Translate">
                {plural(tv.counts.tables ?? 0, 'table')} and {plural(tv.counts.objects ?? 0, 'code object')} written{sv ? '. Test shows how each one tested' : ', none tested yet'}
              </StageHead>
              <div className="flex flex-wrap gap-1.5">
                <Chip tone="ok">{plural((tv.counts.tables ?? 0) - (tv.counts.tables_draft ?? 0) - (tv.counts.tables_problem ?? 0) - (tv.counts.tables_waiting ?? 0), 'table')} from rules</Chip>
                {(tv.counts.tables_waiting ?? 0) > 0 && <Chip tone="warn">{plural(tv.counts.tables_waiting, 'table')} waiting for a review in Test</Chip>}
                {(tv.counts.tables_draft ?? 0) > 0 && <Chip tone="warn">{plural(tv.counts.tables_draft, 'table')} using a drafted rule</Chip>}
                {(tv.counts.tables_problem ?? 0) > 0 && <Chip tone="bad">{plural(tv.counts.tables_problem, 'table')} with a problem</Chip>}
                {(tv.counts.written_rule ?? 0) > 0 && <Chip tone="ok">{plural(tv.counts.written_rule, 'code object')} by an agent, following a rule</Chip>}
                {(tv.counts.written_novel ?? 0) > 0 && <Chip tone="warn">{plural(tv.counts.written_novel, 'code object')} by an agent, no rule yet</Chip>}
                {(tv.counts.written_none ?? 0) > 0 && <Chip tone="warn">{plural(tv.counts.written_none, 'code object')} for a person</Chip>}
              </div>
              <p className="mt-2 max-w-[76ch] text-xs text-muted">Translate writes and doesn't run anything: a table comes from its constructs' rules, and an agent drafts each construct no rule covers and each code object, once. Test runs every one of them on Postgres, sends failures back to the agent, and saves the rules that pass.</p>
            </div>
            <Sections>
              <ObjectList rows={viewRows(tv, 'translate', p.name)} mode="translate" tables={tv.tables.length} />
              <Constructs constructs={tv.constructs} mode="translate" />
              <TaskList project={p.name} tasks={tasksOf('translate')} />
              {d.files?.['schema.draft.pg.sql'] && <Section title="Translated schema, not tested yet" summary={<span className="font-mono">schema.draft.pg.sql</span>}><Code className="max-h-[480px]">{d.files['schema.draft.pg.sql']}</Code></Section>}
            </Sections>
          </> : (
            <>
              <NotYet stage={stage} pip={d.pips[sel]} extra={d.pips[sel] === 'waiting' ? `${plural(d.open_tasks, 'agent task')} open: Translate goes on when they are answered.` : undefined} />
              <Sections><TaskList project={p.name} tasks={tasksOf('translate')} /></Sections>
            </>
          ))}

          {stage === 'test' && <>
            {d.pips[3] === 'waiting' && d.waits_for === 'link' && (
              <div className="flex flex-wrap items-center gap-x-4 gap-y-2.5 rounded-lg border-2 border-warn bg-surface px-4 py-3.5 shadow-sm">
                <Need title="This database is translated and ready to test"
                  text="Testing runs on a Postgres cluster in Meko Cloud, which the factory makes. Link Meko Cloud once: this database, and every other one waiting, continues by itself." />
                <LinkMekoCloud />
              </div>
            )}
            {d.pips[3] === 'waiting' && d.waits_for && d.waits_for !== 'link' && <Notice tone="warn">{d.waiting_for}</Notice>}
            {!sv && (
              <div>
                <StageHead title="What Test does" />
                <ul className="max-w-[76ch] list-disc pl-5 text-[13px]">
                  <li>Makes the fleet's Postgres cluster in Meko Cloud (0.25 cores) if the fleet has none, and this database in it.</li>
                  <li>Runs every table, drafted rule and code object on a branch of it, with the object's tests, and sends a failure back to the agent as its next attempt.</li>
                  <li>Saves the rules that pass, and asks you to review only what still needs a decision, with its test results.</li>
                  <li>Compiles the whole schema before anything is applied to the target.</li>
                </ul>
              </div>
            )}
            {sv ? <>
              <div>
                <StageHead title="Test">
                  {tested} of {plural(d.objects.length, 'code object')} tested{openReviews.length > 0 ? `, ${openReviews.length} in your review inbox` : ''}
                </StageHead>
                <div className="flex flex-wrap gap-1.5">
                  {d.target && !d.target.deleted && <Chip tone="ok">cluster {d.target.cluster}</Chip>}
                  {sv.branch && <Chip>tested on branch {sv.branch}</Chip>}
                  {learned > 0 && <Chip tone="tgt">{plural(learned, 'rule')} learned</Chip>}
                  {(sv.counts.tables_waiting ?? 0) > 0 && <Chip tone="warn">{plural(sv.counts.tables_waiting, 'table')} waiting for your review of a construct</Chip>}
                  {(sv.counts.tables_problem ?? 0) > 0 && <Chip tone="bad">{plural(sv.counts.tables_problem, 'table')} with a problem</Chip>}
                  <Chip tone={sv.gate === 'passed' ? 'ok' : sv.gate ? 'bad' : 'muted'}>compile gate: {sv.gate === 'passed' ? 'passed' : sv.gate ? 'failed' : 'runs when nothing is open'}</Chip>
                </div>
                {sv.gate && sv.gate !== 'passed' && <p className="mt-2 text-[12.5px] text-bad break-words">{sv.gate}</p>}
              </div>
              <Sections>
                <ObjectList rows={viewRows(sv, 'test', p.name, d.objects)} mode="test" tables={sv.tables.length} />
                <Constructs constructs={d.test_constructs ?? sv.constructs} mode="test" />
                {d.reviews.length === 0 ? <Section title="Reviews" count={0} summary="nothing here needed a person" /> : (
                  <Section title="Reviews" count={d.reviews.length} attn={openReviews.length > 0 ? `${openReviews.length} open` : undefined}
                    summary={openReviews.length > 0 ? `#${openReviews[0].id} ${openReviews[0].object.replace(/^construct:/, '')}${testsLine(openReviews[0]) ? ` · ${testsLine(openReviews[0])}` : ''}` : 'all decided'}>
                    {d.reviews.map((r) => (
                      <a key={r.id} href={href('p', p.name, 'reviews', String(r.id))} className="flex justify-between gap-2 border-t border-line py-[7px] text-[13px] hover:text-accent">
                        <span className="min-w-0 truncate">#{r.id} {r.object}{testsLine(r) ? ` · ${testsLine(r)}` : ''}</span>
                        <span className={r.status === 'open' ? 'text-warn' : r.status === 'rejected' ? 'text-bad' : 'text-ok'}>{r.status}</span>
                      </a>
                    ))}
                  </Section>
                )}
                <TaskList project={p.name} tasks={tasksOf('test')} />
                {d.files?.['schema.pg.sql'] && <Section title="Tested schema" summary={<span className="font-mono">schema.pg.sql</span>}><Code className="max-h-[480px]">{d.files['schema.pg.sql']}</Code></Section>}
              </Sections>
            </> : <>
              {!tv && d.pips[3] === 'todo' && <NotYet stage={stage} pip="todo" />}
              <Sections>
                {tv && <ObjectList rows={viewRows(tv, 'translate', p.name)} mode="translate" tables={tv.tables.length} title="Waiting to be tested" from="from Translate" />}
                <TaskList project={p.name} tasks={tasksOf('test')} />
              </Sections>
            </>}
          </>}

          {stage === 'apply' && (d.pips[4] === 'done' ? (
            <div>
              <StageHead title="Apply">the tested schema is on the target database</StageHead>
              <dl className="grid max-w-[640px] grid-cols-[max-content_1fr] gap-x-4 gap-y-1.5 border-t border-line pt-2 text-[13px]">
                <dt className="text-muted">Database</dt><dd className="font-mono break-all">{d.target_db ?? '—'}</dd>
                {lastRun?.summary?.inventory && Object.entries(lastRun.summary.inventory as Record<string, number>).map(([k, v]) => (
                  <div key={k} className="contents"><dt className="text-muted">{k}</dt><dd className="font-mono">{v}</dd></div>
                ))}
              </dl>
            </div>
          ) : <NotYet stage={stage} pip={d.pips[sel]} extra={d.pips[sel] === 'waiting' ? d.waiting_for : undefined} />)}

          {stage === 'migrate' && (copy ? (
            <div>
              <StageHead title="Migrate data">{copy.rows} rows copied in {Number(copy.seconds).toFixed(1)} s{d.plan ? ` (estimate ${(d.plan.copy_hours * 3600).toFixed(1)} s)` : ''}</StageHead>
              <div className="overflow-x-auto">
                <table className="w-full min-w-[480px] border-collapse text-[13px]">
                  <thead><tr className="text-xs text-muted"><th className={th}>Source table</th><th className={th}>Target table</th><th className={cx(th, 'text-right')}>Rows</th><th className={cx(th, 'text-right')}>Seconds</th></tr></thead>
                  <tbody>
                    {(copy.tables ?? []).map((t: any) => (
                      <tr key={t.source} className="border-t border-line">
                        <td className={cx(td, 'font-mono text-[12.5px]')}>{t.source}</td><td className={cx(td, 'font-mono text-[12.5px]')}>{t.target}</td>
                        <td className={cx(td, 'text-right font-mono')}>{t.rows}</td><td className={cx(td, 'text-right font-mono')}>{Number(t.seconds).toFixed(2)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          ) : d.origin === 'export' ? <SchemaOnly finished={d.finished} what="copy" /> : <NotYet stage={stage} pip={d.pips[sel]} extra={d.pips[sel] === 'waiting' ? d.waiting_for : undefined} />)}

          {stage === 'verify' && (verify ? (
            <div>
              <StageHead title="Verify">{verifyTables.length - verify.mismatched_tables} of {verifyTables.length} tables match</StageHead>
              <div className="overflow-x-auto">
                <table className="w-full min-w-[560px] border-collapse text-[13px]">
                  <thead><tr className="text-xs text-muted"><th className={th}>Table</th><th className={th}>Rows (source / target)</th><th className={th}>Columns</th><th className={th}>Checksum</th><th className={th}>Result</th></tr></thead>
                  <tbody>
                    {verifyTables.map((t: any) => (
                      <tr key={t.table} className="border-t border-line">
                        <td className={cx(td, 'font-mono text-[12.5px]')}>{t.table}</td>
                        <td className={cx(td, 'font-mono')}>{t.source_rows} / {t.target_rows}</td>
                        <td className={td}>{(t.columns ?? []).filter((c: any) => c.match).length}/{(t.columns ?? []).length}</td>
                        <td className={cx(td, 'font-mono text-[11px] break-all')}>{t.checksum}</td>
                        <td className={cx(td, t.match ? 'text-ok' : 'text-bad')}>{t.match ? 'match' : 'differs'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              <p className="mt-2 text-xs text-muted">Per column, computed by SQL on both engines: numeric sums, epoch-ms min/max/sum for timestamps, character-length sums, true counts. No rows leave either database.</p>
            </div>
          ) : d.origin === 'export' ? <SchemaOnly finished={d.finished} what="verify" /> : <NotYet stage={stage} pip={d.pips[sel]} extra={d.pips[sel] === 'waiting' ? d.waiting_for : undefined} />)}
        </div>

        <div>
          <div className="pb-1.5 text-[11px] font-semibold tracking-wider text-muted uppercase">History</div>
          <Sections>
            <Trail project={p.name} id={d.id} />
            <TraceSection id={d.id} />
          </Sections>
        </div>
      </section>
    </div>
  );
}

const STEPS = ['Assess', 'Plan', 'Translate', 'Test', 'Apply', 'Migrate data', 'Verify'];
const STAGE_KEYS = ['assess', 'plan', 'translate', 'test', 'apply', 'migrate', 'verify'];

/** currentStage is the stage a database is at: the one running, waiting (for an agent, a person,
 *  Meko Cloud or its cores) or failed; with none of those, the last one that finished. */
export function currentStage(pips: Pip[]): number {
  const live = pips.findIndex((p) => p === 'running' || p === 'waiting' || p === 'failed');
  if (live >= 0) return live;
  return Math.max(pips.lastIndexOf('done'), 0);
}

// What each stage does, for one that hasn't run yet.
const WHAT: Record<string, string> = {
  assess: 'Reads the schema from the source, looks up a rule for every construct it uses, and classes the database easy, medium or hard by how many have one.',
  plan: 'Estimates the target size, the copy time and the translation effort, and orders the tables parents first.',
  translate: "Writes the whole PostgreSQL schema without running it: tables from rules, and an agent's draft for each construct no rule covers and each code object.",
  test: 'Makes the target cluster in Meko Cloud, runs every object on a branch of it with its tests, saves the rules that pass and asks you to review what still needs a decision.',
  apply: 'Applies the tested schema to the target database, in one transaction.',
  migrate: 'Copies the data from SQL Server to the target, table by table, parents first, and reports rows and seconds for each.',
  verify: 'Compares source and target table by table: row counts, per-column checks and a checksum.',
};

// A code object's status, in translate's words and in test's.
const OBJECT_STATUS: Record<string, string> = {
  accepted: 'tests pass', approved: 'approved by a person', review: 'in your review inbox', rejected: 'rejected', waiting: 'with an agent',
  drafted: 'not tested yet', needs_person: 'needs a hand-written version',
};
const WRITTEN: Record<string, string> = {
  rules: 'from rules', draft: 'from rules, some drafted', rule: 'by an agent, following a rule', novel: 'by an agent, no rule yet',
  person: 'by a person', none: 'not written: for a person',
};
const PIP: Record<Pip, { bar: string; text: string; word: string }> = {
  done: { bar: 'border-ok', text: 'text-ok', word: 'done' },
  running: { bar: 'border-accent', text: 'text-accent', word: 'running' },
  waiting: { bar: 'border-warn', text: 'text-warn', word: 'waiting' },
  failed: { bar: 'border-bad', text: 'text-bad', word: 'failed' },
  todo: { bar: 'border-line', text: 'text-muted', word: 'not started' },
  skipped: { bar: 'border-line border-dashed', text: 'text-muted', word: 'not for this database' },
};

function parse(json?: string) {
  if (!json) return null;
  try { return JSON.parse(json); } catch { return null; }
}

function testsLine(r: Review) {
  const pr = r.proposal ?? {};
  return pr.tests_total ? `${pr.tests_passed ?? 0} of ${pr.tests_total} tests pass` : '';
}

function Need({ title, text }: { title: ReactNode; text: string }) {
  return (
    <div className="flex min-w-0 flex-[1_1_320px] flex-col gap-1">
      <span className="font-semibold">{title}</span>
      <span className="text-[12.5px] text-muted">{text}</span>
    </div>
  );
}

function Step({ n, label, pip, note, on, onClick }: { n: number; label: string; pip: Pip; note?: string; on: boolean; onClick: () => void }) {
  const s = PIP[pip] ?? PIP.todo;
  return (
    <button type="button" role="tab" aria-selected={on} aria-controls="stage-panel" onClick={onClick}
      className={cx('flex flex-col gap-1 rounded-b-md border-t-[3px] px-2 pt-2 pb-1.5 text-left', s.bar, on ? 'bg-accent-bg' : 'hover:bg-zone')}>
      <span className={cx('font-semibold', s.text)}>{n} · {label}</span>
      <span className={pip === 'waiting' ? 'text-warn' : 'text-muted'}>{[s.word, note].filter(Boolean).join(' · ')}</span>
    </button>
  );
}

// Migrate or verify of a database read from schema files: they never run, because the files carry no rows.
function SchemaOnly({ finished, what }: { finished: boolean; what: 'copy' | 'verify' }) {
  return (
    <div className="max-w-[76ch]">
      <Notice>
        <span className="font-semibold text-ink">Not for this database.</span>{' '}
        It was read from schema files, so there are no rows to {what}.{' '}
        {finished ? 'Its schema is in the target database and the migration is finished.' : 'The migration finishes once its schema is applied.'}{' '}
        To copy and verify data, submit the database from a live SQL Server.
      </Notice>
    </div>
  );
}

// A stage with nothing to show yet: what it does, and where it stands.
function NotYet({ stage, pip, extra }: { stage: string; pip?: Pip; extra?: string }) {
  const word = pip === 'running' ? 'is running' : pip === 'waiting' ? 'is waiting' : pip === 'failed' ? 'failed' : "hasn't started";
  return (
    <div className="max-w-[76ch] text-[13px]">
      <p><span className="font-semibold">{STEPS[STAGE_KEYS.indexOf(stage)] ?? stage}</span> {word}. <span className="text-muted">{WHAT[stage]}</span></p>
      {extra && <p className="mt-1.5 text-warn">{extra}</p>}
    </div>
  );
}

// One table or code object, as its row in Objects says it. Assess, Translate and Test build the
// same rows in the same order, so an object keeps its place from one stage to the next: Assess
// says what it needs, Translate how it was written, Test how it tested.
interface ObjectRow {
  name: string; kind: string; written: string; writtenOk: boolean; uses: { text: string; warn: boolean }[];
  testResult?: string; testTone?: string; attempts?: string; status: ReactNode; tone: string;
  /** attn is true for a row a person may want to look at: the "needs attention" filter keeps it. */
  attn: boolean; link?: string;
}

const CODE_KINDS = ['function', 'view', 'proc', 'trigger'];
const CODE_NAMES = CODE_KINDS.map((k) => kindName(k));

/** assessRows is the assessment's objects as rows: each one's constructs with the rule that covers
 *  it or what happens without one, and how Translate will write it. */
function assessRows(a: NonNullable<Detail['assessment']>): ObjectRow[] {
  const sigs = new Map((a.signatures ?? []).map((s) => [s.sig, s]));
  return (a.objects ?? []).map((o) => {
    const mine = (o.sigs ?? []).map((k) => sigs.get(k)).filter((s): s is Sig => !!s);
    const unknown = mine.filter((s) => !s.known);
    const code = CODE_KINDS.includes(o.kind);
    const pattern = mine.find((s) => s.category === 'pattern');
    // A person writes it: the construct always escalates (CLR, another database, a linked server),
    // or policy sends its misses straight to a person.
    const person = mine.some((s) => s.category === 'escalate') || unknown.some((s) => s.strategy === 'escalate') || (code && !pattern);
    let written = 'from rules';
    if (person) written = code ? WRITTEN.none : 'comes to you';
    else if (code) written = pattern!.known ? WRITTEN.rule : pattern!.strategy === 'implement_test_prompt' ? 'by an agent, no rule yet; you review' : WRITTEN.novel;
    else if (unknown.length > 0) written = `from rules, ${unknown.length} to draft`;
    const attn = person || unknown.length > 0;
    return {
      name: o.name, kind: kindName(o.kind), written, writtenOk: !attn || (code && !person && pattern!.known),
      uses: mine.map((s) => ({ text: `${s.sig.replace(/^sqlserver:/, '')} → ${s.known ? `${s.scope} rule` : STRATEGY[s.strategy ?? ''] ?? `no rule: ${s.strategy}`}`, warn: !s.known })),
      status: unknown.length > 0 ? `${plural(unknown.length, 'construct')} without a rule` : person ? 'comes to you' : 'every construct has a rule',
      tone: attn ? 'text-warn' : 'text-ok', attn,
    };
  });
}

/** viewRows is what a translate or a test run made of every object. live is the code objects as
 *  they are now (a review decided since the last test run changes one). */
function viewRows(view: StageView, mode: 'translate' | 'test', project: string, live?: Detail['objects']): ObjectRow[] {
  const test = mode === 'test';
  const now = new Map((live ?? []).map((o) => [o.object, o]));
  const tone = (st: string) => (st === 'accepted' || st === 'approved' ? 'text-ok' : st === 'rejected' ? 'text-bad' : st === 'drafted' ? 'text-muted' : 'text-warn');
  const tables = view.tables.map((t): ObjectRow => {
    const problem = t.status === 'problem';
    // Waiting: a construct the table uses has no rule until a person decides its review, so the
    // table isn't a problem of its own and has no review of its own.
    const waits = t.status === 'waiting';
    const what = (t.waits_for ?? []).join(', ');
    return {
      name: t.name, kind: 'table', written: waits ? 'not written yet' : t.written === 'draft' ? `from rules, ${t.drafted?.length ?? 1} drafted` : WRITTEN[t.written] ?? t.written,
      writtenOk: t.written === 'rules' && !waits,
      uses: t.uses.map((u) => ({ text: u, warn: u.includes('drafted') || u.includes('no rule') })),
      testResult: problem ? t.note : waits ? t.note : 'applies on the test branch', testTone: problem ? 'text-bad' : waits ? 'text-warn' : undefined, attempts: '—',
      status: problem ? (test ? 'problem: in your review inbox' : `problem: ${t.note}`)
        : waits ? (test ? `waiting for your review of ${what}` : `waits for your review of ${what}, in Test`)
        : test ? 'tested' : 'not tested yet',
      tone: problem ? 'text-bad' : waits ? 'text-warn' : test ? 'text-ok' : 'text-muted', attn: problem || waits,
    };
  });
  const objects = view.objects.map((v): ObjectRow => {
    const l = test ? now.get(v.object) : undefined;
    const o = l ? { ...v, status: l.status, test_result: l.test_result, attempts: l.attempts, review_id: l.review_id } : v;
    const fine = o.status === 'accepted' || o.status === 'approved' || (!test && o.status === 'drafted');
    return {
      name: o.object, kind: kindName(o.kind), written: WRITTEN[o.written] ?? o.written, writtenOk: o.written === 'rule' || o.written === 'person',
      uses: (o.rules ?? []).map((r) => ({ text: r.replace(/sqlserver:/g, ''), warn: r.includes('no rule') })),
      testResult: o.test_result || 'not run yet', testTone: o.test_result ? undefined : 'text-muted', attempts: o.attempts ? String(o.attempts) : '—',
      status: <>{OBJECT_STATUS[o.status] ?? o.status}{!test && o.status === 'needs_person' && o.notes ? <div className="text-xs text-muted">{o.notes}</div> : null}</>,
      tone: tone(o.status), attn: !fine, link: test && o.review_id ? href('p', project, 'reviews', String(o.review_id)) : undefined,
    };
  });
  return [...tables, ...objects];
}

// The Objects section: every table, then every code object, a row each, with the same columns in
// every stage. The filter keeps the rows that need attention.
function ObjectList({ rows, mode, tables, title = 'Objects', from }: { rows: ObjectRow[]; mode: 'assess' | 'translate' | 'test'; tables: number; title?: string; from?: string }) {
  const [only, setOnly] = useState(false);
  const test = mode === 'test';
  const attn = rows.filter((r) => r.attn);
  const word = mode === 'assess' ? 'Without a rule' : 'Needs attention';
  const shown = only && attn.length > 0 ? attn : rows;
  const code = mode === 'assess' ? rows.filter((r) => CODE_NAMES.includes(r.kind)).length : rows.length - tables;
  const other = rows.length - tables - code;
  return (
    <Section title={title} count={rows.length} open
      attn={attn.length === 0 ? undefined : mode === 'assess' ? `${attn.length} without a rule` : `${attn.length} ${attn.length === 1 ? 'needs' : 'need'} attention`}
      summary={`${plural(tables, 'table')}, then ${plural(code, 'code object')} in the order they are created${other > 0 ? `, then ${plural(other, 'other object')}` : ''}${from ? `, ${from}` : ''}`}>
      {attn.length > 0 && (
        <div className="mb-2">
          <Toggle label="Which objects to list" options={[
            { label: `All ${rows.length}`, on: !only, onClick: () => setOnly(false) },
            { label: `${word} ${attn.length}`, on: only, onClick: () => setOnly(true) },
          ]} />
        </div>
      )}
      <div className={cx('overflow-auto', shown.length > 14 && 'max-h-[560px]')}>
        <table className={cx('w-full border-collapse text-[13px]', test ? 'min-w-[980px]' : 'min-w-[720px]')}>
          <thead>
            <tr className="text-xs text-muted">
              <th className={cx(th, 'w-[20%]')}>Object</th><th className={th}>Type</th><th className={th}>{mode === 'assess' ? 'How it will be written' : 'Written'}</th><th className={th}>Rules and constructs</th>
              {test && <th className={th}>Test result</th>}{test && <th className={cx(th, 'text-right')}>Attempts</th>}
              <th className={th}>Status</th>
            </tr>
          </thead>
          <tbody>
            {shown.map((r) => (
              <tr key={r.kind + ':' + r.name} className="border-t border-line align-top">
                <td className={cx(td, 'font-mono text-[12.5px] break-words')}>{r.link ? <a className={linkCls} href={r.link}>{r.name}</a> : r.name}</td>
                <td className={cx(td, 'text-muted')}>{r.kind}</td>
                <td className={cx(td, r.writtenOk ? 'text-ok' : 'text-warn')}>{r.written}</td>
                <td className={cx(td, 'text-xs text-muted')}>{r.uses.map((u, i) => <div key={i} className={u.warn ? 'text-warn' : undefined}>{u.text}</div>)}</td>
                {test && <td className={cx(td, r.testTone)}>{r.testResult}</td>}
                {test && <td className={cx(td, 'text-right font-mono', r.attempts === '—' && 'text-muted')}>{r.attempts}</td>}
                <td className={cx(td, r.tone)}>{r.status}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </Section>
  );
}

// Assess's constructs, in two sections: the ones no rule covers, with what the factory will do
// about each (the section Translate and Test have too), and the ones a rule covers, with where the
// rule came from.
function AssessConstructs({ d, project }: { d: Detail; project: string }) {
  const all = d.assessment?.signatures ?? [];
  const missing = all.filter((s) => !s.known);
  const known = all.filter((s) => s.known);
  const fleet = known.filter((s) => s.scope === 'fleet').length;
  return (
    <>
      {missing.length === 0 ? <Section title="Constructs without a rule" count={0} summary="every construct of this database has a rule" /> : (
        <Section title="Constructs without a rule" attn={String(missing.length)} summary="what the factory does about each">
          <div className="overflow-x-auto">
            <table className="w-full min-w-[560px] border-collapse text-[13px]">
              <thead><tr className="text-xs text-muted"><th className={th}>Construct</th><th className={cx(th, 'text-right')}>Uses</th><th className={th}>What happens</th></tr></thead>
              <tbody>
                {missing.map((s) => (
                  <tr key={s.sig} className="border-t border-line align-top">
                    <td className={cx(td, 'font-mono text-[12.5px] break-all')}>{s.sig.replace(/^sqlserver:/, '')}</td>
                    <td className={cx(td, 'text-right')}>{s.objects?.length ?? 0}</td>
                    <td className={cx(td, 'text-warn')}>{STRATEGY[s.strategy ?? ''] ?? `no rule: ${s.strategy}`}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Section>
      )}
      {known.length > 0 && (
        <Section title="Constructs with a rule" count={known.length} summary={fleet > 0 ? `${fleet} from this fleet's rules, ${known.length - fleet} from the shared ones` : 'where each rule came from'}>
          <div className="max-h-[520px] overflow-auto">
            <table className="w-full min-w-[560px] border-collapse text-[13px]">
              <thead><tr className="text-xs text-muted"><th className={th}>Construct</th><th className={cx(th, 'text-right')}>Uses</th><th className={th}>Rule</th><th className={th}>Rule from</th></tr></thead>
              <tbody>
                {known.map((s) => (
                  <tr key={s.sig} className="border-t border-line align-top">
                    <td className={cx(td, 'font-mono text-[12.5px] break-all')}>{s.sig.replace(/^sqlserver:/, '')}</td>
                    <td className={cx(td, 'text-right')}>{s.objects?.length ?? 0}</td>
                    <td className={cx(td, s.scope === 'fleet' ? 'text-tgt' : 'text-ok')}>{s.scope} rule</td>
                    <td className={cx(td, 'text-xs text-muted')}>{provenance(s, d.id, project)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Section>
      )}
    </>
  );
}

// The constructs no rule covered when the stage started. In Translate: what an agent drafted for
// them. In Test: which drafts passed and were saved as rules, the rules this database taught.
const HANDLED: Record<string, Record<string, string>> = {
  translate: { drafted: 'an agent drafted a rule: used here, tested in Test', person: 'comes to you in Test', with_code: 'drafted with each object that has it', review: 'in your review inbox', saved: 'saved as a rule' },
  test: { saved: 'tested and saved as a private rule', approved: 'approved in review and saved as a private rule', review: 'in your review inbox', person: 'in your review inbox', with_code: 'tested with each object that has it', drafted: 'drafted' },
};
/** taught is true for a construct this database taught a rule for: saved when its tests passed, or
 *  approved by a person in review. */
function taught(c: StageView['constructs'][number]) {
  return c.handled === 'saved' || c.handled === 'approved';
}

function Constructs({ constructs, mode }: { constructs: StageView['constructs']; mode: 'translate' | 'test' }) {
  if (constructs.length === 0) return null;
  const saved = constructs.filter(taught).length;
  const yours = mode === 'test' ? constructs.filter((c) => c.handled === 'review' || c.handled === 'person').length : 0;
  return (
    <Section title={mode === 'test' ? 'Rules learned and constructs without a rule' : 'Constructs without a rule'} count={constructs.length}
      attn={yours > 0 ? `${yours} in your review inbox` : undefined}
      summary={mode === 'test' ? `${plural(saved, 'rule')} learned here` : 'Test proves what was drafted for them'}>
      <div className="overflow-x-auto">
        <table className="w-full min-w-[560px] border-collapse text-[13px]">
          <thead><tr className="text-xs text-muted"><th className={th}>Construct</th><th className={cx(th, 'text-right')}>Uses</th><th className={th}>What happened</th>{mode === 'test' && <th className={th}>Evidence</th>}</tr></thead>
          <tbody>
            {constructs.map((c) => (
              <tr key={c.sig} className="border-t border-line align-top">
                <td className={cx(td, 'font-mono text-[12.5px] break-all')}>{c.sig.replace(/^sqlserver:/, '')}</td>
                <td className={cx(td, 'text-right')}>{c.uses || '—'}</td>
                <td className={cx(td, taught(c) ? 'text-tgt' : c.handled === 'drafted' || c.handled === 'with_code' ? 'text-muted' : 'text-warn')}>{HANDLED[mode][c.handled] ?? c.handled}</td>
                {mode === 'test' && <td className={cx(td, 'text-xs text-muted')}>{c.result ?? ''}</td>}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </Section>
  );
}

// The agent tasks a stage filed, newest last.
function TaskList({ project, tasks }: { project: string; tasks: Task[] }) {
  if (tasks.length === 0) return null;
  const open = tasks.filter((t) => t.status === 'open' || t.status === 'claimed').length;
  return (
    <Section title="Agent tasks" count={tasks.length} attn={open > 0 ? `${open} with an agent` : undefined} summary={open > 0 ? 'the stage goes on when they are answered' : 'none open'}>
      {tasks.map((t) => (
        <a key={t.id} href={href('p', project, 'tasks', String(t.id))} className="flex justify-between gap-2 border-t border-line py-[7px] text-[13px] hover:text-accent">
          <span className="min-w-0 truncate">#{t.id} {t.purpose}</span>
          <span className={t.status === 'open' || t.status === 'claimed' ? 'text-warn' : t.status === 'cancelled' ? 'text-muted' : 'text-ok'}>{t.status}</span>
        </a>
      ))}
    </Section>
  );
}

/** StageHead is the line a stage's details open with: its name, then what it found or did. */
function StageHead({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <h4 className="mb-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px] font-normal">
      <span className="text-[17px] font-semibold">{title}</span>{children !== undefined && <span className="flex flex-wrap items-center gap-1.5">{children}</span>}
    </h4>
  );
}

/** Sections stacks a stage's sections, a rule between each. */
function Sections({ children }: { children: ReactNode }) {
  return <div className="flex flex-col border-b border-line">{children}</div>;
}

/** Section is one block of a stage under a heading that can be read when folded: its name, how many
 *  things it holds, an amber count when some of them need a person, and a line about them. Only
 *  Objects starts open. Without children there is nothing to unfold. */
function Section({ title, count, attn, summary, open: initial = false, children }: {
  title: string; count?: number | string; attn?: string; summary?: ReactNode; open?: boolean; children?: ReactNode;
}) {
  const [open, setOpen] = useState(initial);
  const row = 'flex w-full flex-wrap items-center gap-x-2.5 gap-y-1 py-2.5 text-left';
  const head = (
    <>
      {children ? (open ? <ChevronDown size={16} className="shrink-0 text-muted" aria-hidden="true" /> : <ChevronRight size={16} className="shrink-0 text-muted" aria-hidden="true" />) : <span className="w-4 shrink-0" />}
      <span className="text-[15px] font-semibold">{title}</span>
      {count !== undefined && <span className="rounded-full bg-zone px-2 font-mono text-[11.5px] text-muted">{count}</span>}
      {attn && <span className="rounded-full bg-warn px-2 text-[11.5px] font-medium text-surface">{attn}</span>}
      {summary && <span className="min-w-0 flex-1 basis-40 truncate text-[12.5px] text-muted">{summary}</span>}
    </>
  );
  return (
    <section aria-label={title} className="border-t border-line">
      {children
        ? <button type="button" aria-expanded={open} className={cx(row, 'hover:bg-zone/50')} onClick={() => setOpen(!open)}>{head}</button>
        : <div className={row}>{head}</div>}
      {open && children && <div className="pb-3.5 pl-[26px]">{children}</div>}
    </section>
  );
}

// What the factory did to this database, newest first. Folded, its heading says the latest event.
function Trail({ project, id }: { project: string; id: string }) {
  const { data } = useData<FactoryEvent[]>(`events/recent?project=${q(project)}&migration=${q(id)}`);
  if (!data || data.length === 0) return null;
  return (
    <Section title="Trail" count={data.length} summary={`latest, ${ago(data[0].at)}: ${data[0].message}`}>
      <div className="flex max-h-80 flex-col overflow-y-auto text-[13px]">
        {data.map((e) => (
          <div key={e.id} className="flex gap-3 border-t border-line py-[7px]">
            <span className="w-[58px] shrink-0 pt-px font-mono text-[11.5px] text-muted">{ago(e.at).replace(' ago', '')}</span>
            <span className="min-w-0 break-words">{e.message}</span>
          </div>
        ))}
      </div>
    </Section>
  );
}

function TraceSection({ id }: { id: string }) {
  const { data, error } = useData<Trace>(`migrations/${migPath(id)}/trace`);
  return (
    <Section title="Conversation in Meko" count={data ? plural(data.Turns?.length ?? 0, 'turn') : undefined} summary="the audit record: every stage's turn, as Meko keeps it">
      {error && <Notice tone="bad">{error}</Notice>}
      {data && (
        <ol className="flex flex-col gap-2">
          {(data.Turns ?? []).map((t, i) => <Turn key={i} n={i + 1} t={t} />)}
        </ol>
      )}
      {!data && !error && <span className="text-[13px] text-muted">Loading…</span>}
    </Section>
  );
}

function Turn({ n, t }: { n: number; t: Trace['Turns'][number] }) {
  const [open, setOpen] = useState(false);
  const [head, ...rest] = (t.Input ?? '').split('\n');
  return (
    <li className="rounded-md border border-line">
      <button type="button" aria-expanded={open} className="flex w-full items-start gap-2 px-3 py-2 text-left" onClick={() => setOpen(!open)}>
        <span className="w-6 shrink-0 font-mono text-[11px] text-muted">{n}</span>
        <span className="min-w-0 flex-1">
          <span className="block truncate text-[12.5px] font-medium">{head.replace(/^\[[^\]]+\]\s*/, '')}</span>
          <span className="line-clamp-2 text-[12px] text-muted">{(t.Output ?? '').split('\n')[0]}</span>
        </span>
        <span className="shrink-0 text-[11px] text-muted">{t.At && !t.At.startsWith('0001') ? ago(t.At) : ''}</span>
      </button>
      {open && (
        <div className="flex flex-col gap-2 border-t border-line px-3 py-2 text-[12.5px]">
          {rest.length > 0 && <p className="whitespace-pre-wrap text-muted">{rest.join('\n')}</p>}
          <pre className="font-sans whitespace-pre-wrap">{t.Output}</pre>
          {t.Reasoning && <p className="text-[12px] text-muted"><b>Reasoning:</b> {t.Reasoning}</p>}
          {t.Plan?.length > 0 && <p className="text-[12px] text-muted"><b>Plan:</b> {t.Plan.join(' → ')}</p>}
        </div>
      )}
    </li>
  );
}

// The psql command for a target's connection string, ready to paste in a shell. sslrootcert names a
// file that doesn't exist: with a ~/.postgresql/root.crt on the computer, psql checks the endpoint's
// certificate against it even under sslmode=require, and fails, since Meko Cloud signs with its own CA.
function psqlCommand(url: string) {
  return `psql '${url}&sslrootcert=none'`;
}

// The migration's target database in Meko Cloud: where it is and how to connect (asked for on
// demand: the reply holds the password, and stays in this page). It is a database in its fleet's
// cluster, which the fleet's other databases share: deleting the cluster is in the fleet's settings.
function TargetPanel({ d }: { d: Detail }) {
  const t = d.target;
  const [conn, setConn] = useState<Connection | null>(null);
  const [copied, setCopied] = useState(false);
  const [connErr, setConnErr] = useState('');
  const show = async () => {
    try { setConnErr(''); setConn(await api<Connection>(`migrations/${migPath(d)}/connection`)); } catch (e: any) { setConnErr(String(e?.message ?? e)); }
  };
  const copy = async () => {
    try { await navigator.clipboard.writeText(psqlCommand(conn!.url)); setCopied(true); setTimeout(() => setCopied(false), 1500); } catch { /* select it by hand */ }
  };
  const live = t && !t.deleted;
  const box = 'inline-flex min-h-9 items-center gap-1.5 rounded-md border border-tgt/30 bg-surface px-3 text-[13px] hover:bg-bg disabled:cursor-not-allowed disabled:opacity-50';
  return (
    <section aria-labelledby="db-tgt" className="flex min-w-0 flex-[1_1_300px] flex-col rounded-lg bg-tgt-bg">
      <h3 id="db-tgt" className="px-3.5 pt-2.5 text-[11px] font-semibold tracking-wider text-tgt uppercase">Target database</h3>
      <dl className="grid grid-cols-[auto_1fr] gap-x-3.5 gap-y-[5px] px-3.5 pt-2 pb-2.5 text-[13px]">
        <dt className="text-muted">Type</dt><dd>Postgres in Meko Cloud</dd>
        <dt className="text-muted">Cluster</dt><dd className="font-mono text-[12.5px] break-all">{t ? t.cluster : <span className="font-sans text-[13px]">made at Test</span>}</dd>
        {live && <><dt className="text-muted">Endpoint</dt><dd className="font-mono text-[12.5px] break-all">{t.address ?? '—'}</dd></>}
        {live && <><dt className="text-muted">Database</dt><dd className="font-mono text-[12.5px] break-all">{d.target_db ?? '—'}</dd></>}
        <dt className="text-muted">State</dt>
        <dd>{!t ? (d.waits_for === 'link' ? 'not made yet: Test makes it once Meko is linked to Meko Cloud' : 'not made yet: Test makes it') : t.deleted ? "deleted with its cluster, and the data migrated into it. If this migration runs again, Test makes the fleet a new cluster." : "in the fleet's cluster in Meko Cloud, which every database of the fleet shares. Kept until you delete the cluster"}</dd>
      </dl>
      {live && (
        <div className="mt-auto flex flex-wrap gap-2 px-3.5 pb-3">
          {conn
            ? <button type="button" className={box} onClick={() => setConn(null)}>Hide psql command</button>
            : <button type="button" className={box} onClick={show}>Show psql command</button>}
          <a className={box} href={href('p', d.project, 'settings', d.fleet)}>Fleet's cluster settings</a>
        </div>
      )}
      {conn && live && (
        <div className="flex flex-col gap-1.5 px-3.5 pb-3">
          <div className="flex flex-wrap items-center gap-2">
            <code id="target-connection" className="min-w-0 flex-1 rounded border border-tgt/30 bg-surface px-2 py-1.5 font-mono text-[12px] break-all select-all">{psqlCommand(conn.url)}</code>
            <button type="button" className={box} onClick={copy}><Copy size={14} aria-hidden="true" /> {copied ? 'Copied' : 'Copy'}</button>
          </div>
          <p className="text-[12px] text-muted">User {conn.user}, over TLS. It works from this computer's address only, and it includes the password: the factory shows it here and nowhere else.</p>
        </div>
      )}
      {connErr && <div className="px-3.5 pb-3"><Notice tone="bad">{connErr}</Notice></div>}
    </section>
  );
}
