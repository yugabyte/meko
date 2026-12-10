import type { ReactNode } from 'react';
import { dbHref, href, q, useData, type FactoryEvent, type FleetView, type Review } from '../api';
import { Card, Chip, Empty, LinkButton, MekoLink, ago, cx, linkCls, pct, plural, statusLabel, statusTone, th } from '../ui';
import { classCounts } from './Fleets';
import type { Gap } from './Gaps';
import type { ProjectProps } from './Project';

const SHOWN = 5; // of each kind of thing waiting, before "and N more"

/** Overview is a project's first page: what waits for a person, its fleets, where it lives in Meko, and what happened last. */
export default function Overview({ p }: ProjectProps) {
  const waiting = p.open_reviews + p.open_gaps + p.held;
  return (
    <div className="flex flex-col gap-4">
      {waiting > 0 && <Waiting p={p} />}

      {p.fleet_list.length === 0 ? (
        <Card>
          <div className="flex flex-col items-center gap-3 py-6 text-center">
            <h2 className="text-[15px] font-semibold">No source databases yet</h2>
            <p className="max-w-[520px] text-muted">Submit one database, or a fleet of them, from SQL schema files or a live SQL Server. The factory assesses each one, runs the easy ones first, and asks you only what it can't decide.</p>
            <LinkButton kind="primary" href={href('p', p.name, 'submit')}>Submit source databases</LinkButton>
          </div>
        </Card>
      ) : (
        <section className="flex flex-col gap-2.5">
          <div className="flex items-baseline justify-between gap-2">
            <h2 className="text-[15px] font-semibold">Fleets</h2>
            <a href={href('p', p.name, 'submit')} className={cx(linkCls, 'text-[13px]')}>New fleet</a>
          </div>
          <div className="grid grid-cols-[repeat(auto-fill,minmax(min(300px,100%),1fr))] gap-3">
            {p.fleet_list.map((f) => <FleetCard key={f.name} project={p.name} f={f} />)}
          </div>
        </section>
      )}

      <div className="flex flex-wrap items-start gap-4">
        <Card className="flex-[3_1_420px]" flush title="In Meko"
          actions={p.meko_project_id && <MekoLink path={`/projects/${p.meko_project_id}`} className="text-[13px]">Open the {p.name} project in Meko</MekoLink>}>
          <div className="overflow-x-auto">
            <table className="w-full min-w-[440px] border-collapse text-[13px]">
              <thead>
                <tr className="text-xs text-muted">
                  <th className={cx(th, 'pl-4')}>Folder</th><th className={th}>Datapack</th><th className={cx(th, 'pr-4 text-right')}>Holds</th>
                </tr>
              </thead>
              <tbody>
                {p.packs.map((k, i) => (
                  <tr key={k.id || k.name} className="border-t border-zone">
                    <td className="py-2 pr-2 pl-4 font-mono text-[12.5px]">{p.packs[i - 1]?.folder === k.folder ? '' : k.folder}</td>
                    <td className="px-2 py-2 font-mono text-[12.5px] break-all">{k.id ? <MekoLink path={`/datapacks/${k.id}`}>{k.name}</MekoLink> : k.name}</td>
                    <td className="py-2 pr-4 pl-2 text-right text-muted">{k.holds}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Card>
        <Activity project={p.name} />
      </div>
    </div>
  );
}

// What waits for a person, a row each: open reviews, open context gaps, and fleets holding hard databases.
function Waiting({ p }: Pick<ProjectProps, 'p'>) {
  const { data: reviews } = useData<Review[]>(p.open_reviews > 0 ? `reviews?project=${q(p.name)}&status=open` : null);
  const { data: gaps } = useData<Gap[]>(p.open_gaps > 0 ? `gaps?project=${q(p.name)}&status=open` : null);
  const held = p.fleet_list.filter((f) => f.held > 0);
  const rows: ReactNode[] = [];
  (reviews ?? []).slice(0, SHOWN).forEach((r) => {
    const pr = r.proposal ?? {};
    const tests = pr.tests_total ? `${pr.tests_passed ?? 0} of ${pr.tests_total} tests pass` : '';
    rows.push(<Row key={`r${r.id}`} to={href('p', p.name, 'reviews', String(r.id))} kind="review" name={r.object.replace(/^construct:/, '')}
      text={[r.migration_id, tests].filter(Boolean).join(' · ')} action="Decide" />);
  });
  if (p.open_reviews > SHOWN || (!reviews && p.open_reviews > 0)) {
    rows.push(<Row key="rmore" to={href('p', p.name, 'reviews')} kind="review" name=""
      text={reviews ? `and ${p.open_reviews - SHOWN} more` : `${plural(p.open_reviews, 'translation')} to decide`} action="Open the inbox" />);
  }
  (gaps ?? []).slice(0, SHOWN).forEach((g) => {
    const objects = g.impact?.objects_affected ?? 0;
    const dbs = g.migrations?.length ?? 0;
    rows.push(<Row key={`g${g.key}`} to={href('p', p.name, 'gaps')} kind="context gap" name={g.lookup_key}
      text={objects > 0 ? `blocks ${plural(objects, 'object')} in ${plural(dbs, 'database')}` : `seen ${g.count}× in ${plural(dbs, 'database')}`} action="Open" />);
  });
  if (p.open_gaps > SHOWN || (!gaps && p.open_gaps > 0)) {
    rows.push(<Row key="gmore" to={href('p', p.name, 'gaps')} kind="context gap" name=""
      text={gaps ? `and ${p.open_gaps - SHOWN} more` : `${plural(p.open_gaps, 'thing')} the factory didn't know`} action="See all" />);
  }
  held.forEach((f) => {
    rows.push(<Row key={`h${f.name}`} to={href('p', p.name, 'fleets')} kind="held" name={f.name}
      text={`${plural(f.held, 'hard database')} ${f.held === 1 ? 'waits' : 'wait'} until you release ${f.held === 1 ? 'it' : 'them'}`} action="Release" />);
  });
  return (
    <Card tone="warn" flush title="Waiting for you">
      <div className="flex flex-col divide-y divide-zone">{rows}</div>
    </Card>
  );
}

function Row({ to, kind, name, text, action }: { to: string; kind: string; name: string; text: string; action: string }) {
  return (
    <a href={to} className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-2.5 text-[13px] hover:bg-bg">
      <Chip tone="warn">{kind}</Chip>
      {name && <span className="min-w-0 font-mono text-[12.5px] break-all">{name}</span>}
      <span className="min-w-0 text-muted">{text}</span>
      <span className="ml-auto text-accent">{action}</span>
    </a>
  );
}

// How a status draws in a fleet's progress bar, and the order the segments come in.
const SEGMENTS: { tone: string; cls: string; word: string }[] = [
  { tone: 'ok', cls: 'bg-ok', word: 'finished' },
  { tone: 'accent', cls: 'bg-accent', word: 'running' },
  { tone: 'warn', cls: 'bg-warn', word: 'waiting' },
  { tone: 'bad', cls: 'bg-bad', word: 'failed' },
  { tone: 'muted', cls: 'bg-line', word: 'stopped' },
];

// FINISHED stands for the finished databases in a fleet card: verified, or read from schema files
// and applied (FleetView.finished), which have no status of their own.
const FINISHED = 'FINISHED';
const toneOf = (s: string) => (s === FINISHED ? 'ok' : statusTone(s));

function FleetCard({ project, f }: { project: string; f: FleetView }) {
  // Finished ones apart from the rest: an applied database from schema files is finished, a live
  // one is not, and both are APPLIED.
  const counts: Record<string, number> = { ...(f.statuses ?? {}) };
  const finished = f.finished ?? counts.VERIFIED ?? 0;
  counts.APPLIED = (counts.APPLIED ?? 0) - Math.max(0, finished - (counts.VERIFIED ?? 0));
  delete counts.VERIFIED;
  counts[FINISHED] = finished;
  const statuses = Object.entries(counts).filter(([, n]) => n > 0);
  const byTone = (tone: string) => statuses.reduce((n, [s, c]) => n + (toneOf(s) === tone ? c : 0), 0);
  const segments = SEGMENTS.map((s) => ({ ...s, n: byTone(s.tone) })).filter((s) => s.n > 0);
  const order = SEGMENTS.map((s) => s.tone);
  const chips = [...statuses].sort((a, b) => order.indexOf(toneOf(a[0])) - order.indexOf(toneOf(b[0])));
  const classes = classCounts(f.classes);
  return (
    <a href={href('p', project, 'fleet', f.name)} className="flex min-w-0 flex-col gap-2.5 rounded-lg border border-line bg-surface px-4 py-3.5 hover:border-accent">
      <div className="flex items-baseline justify-between gap-2">
        <span className="min-w-0 truncate font-mono font-medium">{f.name}</span>
        <span className="shrink-0 text-xs text-muted">{plural(f.migrations, 'database')}</span>
      </div>
      <div role="img" aria-label={segments.map((s) => `${s.n} ${s.word}`).join(', ') || 'no databases'} className="flex h-2 gap-[3px]">
        {segments.length === 0 && <span className="flex-1 rounded-sm bg-line" />}
        {segments.map((s) => <span key={s.tone} className={cx('rounded-sm', s.cls)} style={{ flex: s.n }} />)}
      </div>
      <div className="flex flex-wrap gap-1.5">
        {chips.map(([s, n]) => <Chip key={s} tone={toneOf(s)}>{n} {statusLabel(s)}</Chip>)}
        {chips.length === 0 && <span className="text-xs text-muted">Nothing submitted yet</span>}
      </div>
      <div className="text-xs text-muted">
        {f.held > 0 ? `Hard ones wait until you release them${classes ? ` · ${classes}` : ''}`
          : classes ? `${classes} · rule hit rate ${pct(f.hit_rate)}` : 'Not assessed yet'}
      </div>
    </a>
  );
}

function Activity({ project }: { project: string }) {
  const { data } = useData<FactoryEvent[]>(`events/recent?project=${q(project)}`);
  const rows = (data ?? []).slice(0, 12);
  return (
    <Card className="flex-[2_1_300px]" flush title="Recent activity">
      {data && rows.length === 0 && <Empty>Nothing has happened yet.</Empty>}
      <div className="flex flex-col divide-y divide-zone text-[13px]">
        {rows.map((e) => (
          <div key={e.id} className="flex gap-3 px-4 py-2">
            <span className="w-[58px] shrink-0 pt-px font-mono text-[11.5px] text-muted">{ago(e.at).replace(' ago', '')}</span>
            <span className="min-w-0 break-words">
              {e.migration_id && <><a href={dbHref(project, e.migration_id)} className={cx(linkCls, 'font-mono text-[12.5px]')}>{e.migration_id}</a>{' '}</>}
              {e.message}
            </span>
          </div>
        ))}
      </div>
    </Card>
  );
}
