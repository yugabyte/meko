import { dialectName, href, type ProjectSummary } from '../api';
import { Chip, LinkButton, ago, plural, statusTone } from '../ui';

/** Projects is the factory's front page: the first run with no projects, otherwise a card for each. */
export default function Projects({ projects }: { projects: ProjectSummary[] }) {
  if (projects.length === 0) return <FirstRun />;
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-lg font-semibold">Projects</h1>
          <p className="mt-1 text-[12.5px] text-muted">A project is one migration effort: its databases, its policy and what the factory learns from them.</p>
        </div>
        <LinkButton kind="primary" href="#/new">New project</LinkButton>
      </div>
      <div className="grid grid-cols-[repeat(auto-fill,minmax(min(300px,100%),1fr))] gap-3">
        {projects.map((p) => <ProjectCard key={p.name} p={p} />)}
      </div>
    </div>
  );
}

function ProjectCard({ p }: { p: ProjectSummary }) {
  // Finished: verified, or read from schema files and applied.
  const finished = p.finished ?? p.statuses?.VERIFIED ?? 0;
  const running = Object.entries(p.statuses ?? {}).reduce((n, [s, c]) => n + (statusTone(s) === 'accent' ? c : 0), 0);
  const waiting = p.open_reviews + p.open_gaps + p.held;
  return (
    <a href={href('p', p.name)} className="flex min-w-0 flex-col gap-3 rounded-lg border border-line bg-surface p-4 hover:border-accent">
      <div className="flex items-baseline justify-between gap-2">
        <span className="min-w-0 truncate text-[15px] font-semibold">{p.name}</span>
        {p.last_active && <span className="shrink-0 text-xs text-muted">active {ago(p.last_active)}</span>}
      </div>
      <div className="text-[12.5px] text-muted">{dialectName(p.dialect)} → Postgres in Meko Cloud</div>
      <div className="flex flex-wrap gap-1.5">
        <Chip mono><span className="text-ink">{plural(p.fleets, 'fleet')}</span></Chip>
        <Chip mono><span className="text-ink">{plural(p.databases, 'database')}</span></Chip>
        {finished > 0 && <Chip mono tone="ok">{finished} finished</Chip>}
        {running > 0 && <Chip mono tone="accent">{running} running</Chip>}
      </div>
      <div className="flex flex-wrap gap-1.5 border-t border-zone pt-3 text-[12.5px]">
        {waiting === 0 && <span className="text-muted">Nothing waiting for you</span>}
        {p.open_reviews > 0 && <Chip tone="warn">{plural(p.open_reviews, 'review')} waiting for you</Chip>}
        {p.open_gaps > 0 && <Chip tone="warn">{plural(p.open_gaps, 'context gap')}</Chip>}
        {p.held > 0 && <Chip tone="warn">{p.held} held until you release {p.held === 1 ? 'it' : 'them'}</Chip>}
      </div>
    </a>
  );
}

const STEPS = [
  ['Name the project', "That's all it needs. No target to set up: each database gets its own Postgres in Meko Cloud."],
  ['Submit one database, or a fleet of them', 'From SQL schema files, or from a live SQL Server with a read-only login. Easy ones run first, and what they teach the factory makes the hard ones easier.'],
  ['Answer what it asks', 'Reviews and context gaps wait for you in the project. Agents propose, people decide.'],
];

function FirstRun() {
  return (
    <div className="flex flex-col items-center py-7">
      <div className="flex w-full max-w-[640px] flex-col gap-6">
        <div>
          <h1 className="text-2xl font-semibold">Start your first migration project</h1>
          <p className="mt-2 leading-normal text-muted">A project is one migration effort: the databases you're moving, the policy they run under, and what the factory learns from them. Everything it learns is kept in Meko, in a project of the same name.</p>
        </div>
        <a href="#/new" className="inline-flex min-h-11 items-center self-start rounded-md bg-accent px-5 text-[15px] font-medium text-surface hover:opacity-90">New project</a>
        <ol className="flex flex-col rounded-lg border border-line bg-surface">
          {STEPS.map(([title, text], i) => (
            <li key={title} className="flex gap-3 border-b border-zone px-4 py-3.5 last:border-0">
              <span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-accent-bg font-mono text-xs text-accent">{i + 1}</span>
              <div><div className="font-medium">{title}</div><div className="mt-0.5 text-[12.5px] text-muted">{text}</div></div>
            </li>
          ))}
        </ol>
        <p className="text-[12.5px] text-muted">Or from a terminal: <span className="font-mono text-ink">meko db-migrate project create NAME</span>, or ask your agent to create one.</p>
      </div>
    </div>
  );
}
