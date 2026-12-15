import { Cloud } from 'lucide-react';
import { useState } from 'react';
import { api, dbHref, href, q, useData, type FleetView, type Migration, type Status, type TargetStatus } from '../api';
import { ActionResult, Button, Card, Chip, ClassChip, Empty, LinkButton, LinkMekoCloud, MekoLink, StageBar, StatusChip, ago, cx, linkCls, pct, plural, statusLabel, th, useAction } from '../ui';
import type { ProjectProps } from './Project';

const CLASS_ORDER: Record<string, number> = { easy: 0, medium: 1, hard: 2 };

/** byDifficulty sorts databases easy, medium, hard, then the ones not assessed yet; by name within each. */
export function byDifficulty(ms: Migration[]): Migration[] {
  return [...ms].sort((a, b) => (CLASS_ORDER[a.class] ?? 3) - (CLASS_ORDER[b.class] ?? 3) || a.name.localeCompare(b.name));
}

/** classCounts is "3 easy · 2 medium" for a fleet. */
export function classCounts(classes: Record<string, number>) {
  return ['easy', 'medium', 'hard'].filter((c) => classes?.[c]).map((c) => `${classes[c]} ${c}`).join(' · ');
}

/** DbTable is a fleet's databases, a row each: the same on the fleet board and on a fleet's own page (which adds From). */
export function DbTable({ project, ms, from }: { project: string; ms: Migration[]; from?: boolean }) {
  return (
    <div className="overflow-x-auto">
      <table className="w-full min-w-[720px] border-collapse text-[13px]">
        <thead>
          <tr className="text-xs text-muted">
            <th className={cx(th, 'w-[22%] pl-4')}>Database</th>
            {from && <th className={th}>From</th>}
            <th className={th} aria-sort="ascending">Difficulty ↑</th>
            <th className={cx(th, 'w-[18%]')}>Stages</th>
            <th className={th}>Status</th>
            <th className={th}>Waiting for you</th>
            <th className={cx(th, 'pr-4 text-right')}>Updated</th>
          </tr>
        </thead>
        <tbody>
          {byDifficulty(ms).map((m) => {
            const needs = m.open_reviews > 0 || m.status === 'HELD' || m.status === 'FAILED' || m.waits_for === 'link';
            const db = dbHref(project, m.id);
            return (
              <tr key={m.id} className={cx('border-t border-zone align-top', needs && 'bg-warn-bg/40')}>
                <td className="py-2.5 pr-2 pl-4"><a href={db} className={cx(linkCls, 'font-mono break-all')}>{m.name}</a></td>
                {from && <td className="px-2 py-2.5 text-muted">{m.origin === 'export' ? 'schema files' : 'live server'}</td>}
                <td className="px-2 py-2.5"><ClassChip c={m.class} /></td>
                <td className="px-2 py-2.5"><StageBar pips={m.pips} /></td>
                <td className="px-2 py-2.5">
                  <span className="flex flex-wrap gap-1" title={m.waiting_for || m.stage_detail}>
                    <StatusChip m={m} />
                    {m.waits_for && <Chip tone="warn">{waitLabel(m)}</Chip>}
                  </span>
                  {m.last_error && <div className="mt-1 line-clamp-1 max-w-[260px] text-[11.5px] text-bad" title={m.last_error}>{m.last_error}</div>}
                </td>
                <td className="px-2 py-2.5">
                  {m.open_reviews > 0 ? <a href={href('p', project, 'reviews')} className={linkCls}>{plural(m.open_reviews, 'review')}</a>
                    : m.status === 'HELD' ? <a href={db} className={linkCls}>Release</a>
                    : m.status === 'FAILED' ? <a href={db} className={linkCls}>Retry</a>
                    : m.waits_for === 'link' ? <a href={db} className={linkCls}>Link Meko Cloud</a>
                    : <span className="text-muted">Nothing</span>}
                </td>
                <td className="py-2.5 pr-4 pl-2 text-right whitespace-nowrap text-muted">{ago(m.updated_at)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

/** waitLabel says, in a chip, which stage a database can't start and what it waits for. */
export function waitLabel(m: Migration) {
  const i = (m.pips ?? []).indexOf('waiting');
  const stage = i >= 0 ? ['Assess', 'Plan', 'Translate', 'Test', 'Apply', 'Migrate', 'Verify'][i] : 'Test';
  return `${stage}: waiting for ${m.waits_for === 'link' ? 'Meko Cloud' : m.waits_for === 'cores' ? 'Postgres cores' : 'the target'}`;
}

/** FleetBoard is every database of the project, a table per fleet, under the line that says where they go. */
export function FleetBoard({ p }: ProjectProps) {
  const { data: fleets } = useData<FleetView[]>(`fleets?project=${q(p.name)}`);
  const { data: ms } = useData<Migration[]>(`migrations?project=${q(p.name)}`);
  const { data: st } = useData<Status>(`status?project=${q(p.name)}`);
  return (
    <div className="flex flex-col gap-4">
      {st?.target && <Target t={st.target} o={st.orchestrator} />}
      {st?.target && <SyncAdvice project={p.name} t={st.target} />}
      {fleets?.length === 0 && (
        <Card>
          <div className="flex flex-col items-center gap-3 py-4 text-center">
            <p className="text-muted">No source databases yet. Submit one, or a whole fleet of them, and they show up here.</p>
            <LinkButton kind="primary" href={href('p', p.name, 'submit')}>Submit source databases</LinkButton>
          </div>
        </Card>
      )}
      {fleets && ms && fleets.map((f) => <FleetSection key={f.name} project={p.name} f={f} ms={ms.filter((m) => m.fleet === f.name)} />)}
      {fleets && fleets.length > 0 && (
        <p className="text-xs text-muted">Sorted by difficulty: easy, medium, hard, then databases not assessed yet. Stages: assess, plan, translate, test, apply, migrate, verify. Green done, blue running, amber waiting, red failed, dashed not for this database (one read from schema files finishes at apply).</p>
      )}
    </div>
  );
}

function FleetSection({ project, f, ms }: { project: string; f: FleetView; ms: Migration[] }) {
  const [run, act] = useAction();
  const finished = f.finished ?? f.statuses?.VERIFIED ?? 0;
  const assessed = Object.values(f.classes ?? {}).reduce((a, b) => a + b, 0) > 0;
  const facts = [plural(f.migrations, 'source database')];
  if (finished > 0) facts.push(`${finished} finished`);
  if (f.held > 0) facts.push(`${f.held} held until you release ${f.held === 1 ? 'it' : 'them'}`);
  else if (assessed) facts.push(`rule hit rate ${pct(f.hit_rate)}`);
  return (
    <section className="min-w-0 rounded-lg border border-line bg-surface">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-2 border-b border-zone px-4 py-2.5">
        <h2 className="text-[15px] font-semibold">Fleet <span className="font-mono font-medium">{f.name}</span></h2>
        <span className="text-[12.5px] text-muted">{facts.join(' · ')}</span>
        <span className="ml-auto flex flex-wrap items-center gap-3">
          {f.held > 0 && (
            <Button kind="accent" small disabled={act.busy} onClick={() => run(() => api('release', { project, fleet: f.name }))}
              title={f.hard_ready ? undefined : `${plural(f.easy_medium_left, 'easy or medium database')} in this fleet ${f.easy_medium_left === 1 ? "hasn't" : "haven't"} translated yet`}>
              Release {f.held} held
            </Button>
          )}
          <a href={href('p', project, 'fleet', f.name)} className={cx(linkCls, 'text-[13px]')}>Open fleet</a>
        </span>
      </div>
      {(act.msg || act.err) && <div className="border-b border-zone px-4 py-2.5"><ActionResult act={act} /></div>}
      {ms.length === 0 ? <Empty>No source databases in this fleet yet.</Empty> : <DbTable project={project} ms={ms} />}
    </section>
  );
}

// Where migrations go. Nobody chooses it: Meko Cloud's Postgres, through the Meko this factory runs
// beside. Nothing before the test stage needs it, so an unlinked Meko still takes databases and
// translates them: the line then says how many are waiting to be tested, with the one button that
// lets them all go on. Linking is Meko's own page.
function Target({ t, o }: { t: TargetStatus; o?: Status['orchestrator'] }) {
  if (t.needs_link) {
    const n = t.waiting_link;
    return (
      <div className={cx('flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-surface px-3 py-2.5 text-[13px]', n > 0 ? 'border-2 border-warn' : 'border-line')}>
        <span className="flex min-w-0 flex-[1_1_420px] items-start gap-2">
          <Cloud size={16} className={cx('mt-0.5 shrink-0', n > 0 ? 'text-warn' : 'text-muted')} aria-hidden="true" />
          {n > 0
            ? <span><span className="font-semibold">{plural(n, 'database is', 'databases are')} translated and ready to test.</span> Testing runs on Postgres in Meko Cloud. Link Meko Cloud once and every waiting database continues by itself.</span>
            : <span>Meko isn't linked to Meko Cloud yet. You can submit databases now: they are assessed, planned and translated here. Testing a translation, and migrating the data, runs on Postgres in Meko Cloud and waits for the link.</span>}
        </span>
        <LinkMekoCloud kind={n > 0 ? 'primary' : 'accent'} />
      </div>
    );
  }
  if (!t.ready) {
    return (
      <div className="flex flex-wrap items-center gap-3 rounded-lg border border-warn bg-surface px-3 py-2.5 text-[13px]">
        <Cloud size={16} className="shrink-0 text-warn" aria-hidden="true" />
        <span className="min-w-0 flex-1">{t.problem}</span>
      </div>
    );
  }
  const full = t.capped && t.cores_used >= (t.cores_max ?? 0);
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border border-line bg-surface px-3 py-2 text-[13px]">
      <span>Target: <span className="font-medium">{t.name}</span></span>
      <span className={cx('font-mono text-xs', full ? 'text-warn' : 'text-muted')}>
        {t.capped ? `${t.cores_used} of ${t.cores_max} cores in use` : `${t.cores_used} cores in use`}{t.tier ? ` (${t.tier} tier)` : ''}
      </span>
      {t.waiting > 0 && <Chip tone="warn">{t.waiting} waiting for cores</Chip>}
      {t.waiting_link > 0 && <Chip tone="warn">{t.waiting_link} waiting for Meko Cloud</Chip>}
      {o && (
        <span className="ml-auto text-xs text-muted">
          Assessment slots {o.assessing} of {o.assessment_slots ?? 0} · Worker slots {o.slots_used} of {o.worker_slots}
        </span>
      )}
    </div>
  );
}

// Once Meko is linked, the project's datapacks made before the link are still on this computer.
// Nothing waits on moving them: the target clusters have a datapack of their own in Meko Cloud.
// The board recommends the move, once, and remembers a "Not now" in this browser.
function SyncAdvice({ project, t }: { project: string; t: TargetStatus }) {
  const key = `db-migrate-sync-advice:${project}`;
  const [hidden, setHidden] = useState(() => { try { return localStorage.getItem(key) === 'off'; } catch { return false; } });
  const packs = t.local_packs ?? [];
  if (!t.linked || packs.length === 0 || hidden) return null;
  const dismiss = () => { try { localStorage.setItem(key, 'off'); } catch { /* remembered for this visit only */ } setHidden(true); };
  return (
    <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface px-3 py-2.5 text-[13px]">
      <span className="min-w-0 flex-[1_1_420px]">
        <span className="font-semibold">Recommended:</span> move the {plural(packs.length, 'datapack')} this project uses from this computer to Meko Cloud too, so your team sees the migration records and rules.
        Migrations continue either way. In Meko, open a datapack and choose Sync to Meko Cloud:{' '}
        {packs.map((p, i) => <span key={p.id}>{i > 0 ? ', ' : ''}<MekoLink path={`/datapacks/${p.id}`} className="font-mono text-[12.5px] break-all">{p.name}</MekoLink></span>)}
      </span>
      <Button small onClick={dismiss}>Not now</Button>
    </div>
  );
}

/** FleetPage is one fleet: what it holds, how far it is, what it learned, and its databases. */
export function FleetPage({ p, fleet }: ProjectProps & { fleet: string }) {
  const { data: ms } = useData<Migration[]>(`migrations?project=${q(p.name)}&fleet=${q(fleet)}`);
  const f = p.fleet_list.find((x) => x.name === fleet);
  if (!f) {
    return (
      <Card>
        <p>No fleet named <span className="font-mono">{fleet}</span> in this project. <a href={href('p', p.name, 'fleets')} className={linkCls}>See the fleet board</a></p>
      </Card>
    );
  }
  // Finished: verified, or read from schema files and applied. The rest by status.
  const finished = f.finished ?? f.statuses?.VERIFIED ?? 0;
  const left = (ms ?? []).filter((m) => !m.finished);
  const byStatus: Record<string, number> = {};
  if (ms) left.forEach((m) => { byStatus[m.status] = (byStatus[m.status] ?? 0) + 1; });
  else Object.entries(f.statuses ?? {}).filter(([s]) => s !== 'VERIFIED').forEach(([s, n]) => { byStatus[s] = n; });
  const others = Object.entries(byStatus).map(([s, n]) => `${n} ${statusLabel(s)}`).join(' · ');
  const assessed = Object.values(f.classes ?? {}).reduce((a, b) => a + b, 0) > 0;
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <div className="text-[12.5px]"><a href={href('p', p.name, 'fleets')} className={linkCls}>Fleet board</a> <span className="text-muted">/</span></div>
          <h2 className="mt-1 font-mono text-lg font-medium break-all">{f.name}</h2>
        </div>
        <div className="flex flex-wrap gap-2">
          <LinkButton href={href('p', p.name, 'settings', f.name)}>Policy for this fleet</LinkButton>
          <LinkButton kind="accent" href={href('p', p.name, 'submit', f.name)}>Add source databases</LinkButton>
        </div>
      </div>

      <div className="grid grid-cols-[repeat(auto-fit,minmax(170px,1fr))] gap-2.5">
        <Tile label="Source databases" value={String(f.migrations)} sub={classCounts(f.classes) || 'none assessed yet'} />
        <Tile label="Finished" value={`${finished} of ${f.migrations}`} sub={others || (f.migrations ? 'all done' : 'nothing submitted')} />
        <Tile label="Rule hit rate" value={assessed ? pct(f.hit_rate) : '—'} sub={assessed ? 'of constructs had a rule' : 'no database assessed yet'} />
        <Tile label="Learned here" value={plural(f.rules, 'rule')} sub={`${f.promoted} promoted to global`} />
      </div>

      {f.private > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-warn/40 bg-surface px-4 py-3 text-[13px]">
          <span className="flex-[1_1_360px]">
            This fleet's databases learned <span className="font-semibold">{plural(f.private, 'private rule')}</span>. Promote {f.private === 1 ? 'it' : 'them'} to the fleet so its other databases use {f.private === 1 ? 'it' : 'them'}.
          </span>
          <LinkButton kind="primary" href={href('p', p.name, 'rules')}>Review and promote</LinkButton>
        </div>
      )}

      <Card title="Source databases" flush>
        {!ms ? null : ms.length === 0 ? <Empty>No source databases in this fleet yet.</Empty> : <DbTable project={p.name} ms={ms} from />}
      </Card>

      <Card title="In Meko" flush>
        <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-3 text-[13px]">
          <span className="min-w-0 flex-[1_1_360px]">
            This fleet's datapack, <span className="font-mono text-[12.5px] break-all">{f.pack}</span>, in the project's <span className="font-mono text-[12.5px]">fleets</span> folder. It holds the fleet's rules and each database's trail. Its target databases are in a datapack of their own in Meko Cloud, <span className="font-mono text-[12.5px] break-all">{f.pack.replace('/fleet/', '/targets/')}</span>, made when the fleet's first database is tested.
          </span>
          {f.pack_id && <MekoLink path={`/datapacks/${f.pack_id}`}>Open it in Meko</MekoLink>}
        </div>
      </Card>
    </div>
  );
}

function Tile({ label, value, sub }: { label: string; value: string; sub: string }) {
  return (
    <div className="flex flex-col gap-1 rounded-lg border border-line bg-surface px-3 py-2.5">
      <span className="text-[11.5px] text-muted">{label}</span>
      <span className="text-xl font-semibold">{value}</span>
      <span className="text-xs text-muted">{sub}</span>
    </div>
  );
}
