import { dialectName, href, q, useData, type ProjectDetail } from '../api';
import { Badge, LinkButton, Notice, cx } from '../ui';
import Overview from './Overview';
import Submit from './Submit';
import { FleetBoard, FleetPage } from './Fleets';
import Database from './Database';
import Reviews from './Reviews';
import Rules from './Rules';
import Gaps from './Gaps';
import Tasks from './Tasks';
import Settings from './Settings';

/** What every page of a project gets: the project, and a way to fetch it again after an action. */
export interface ProjectProps { p: ProjectDetail; reload: () => void }

// The project's pages, in the tab bar's order. Settings sits at the right end.
const TABS: { id: string; label: string; count?: (p: ProjectDetail) => number }[] = [
  { id: 'overview', label: 'Overview' },
  { id: 'fleets', label: 'Fleet board' },
  { id: 'reviews', label: 'Review inbox', count: (p) => p.open_reviews },
  { id: 'rules', label: 'Rules' },
  { id: 'gaps', label: 'Context gaps', count: (p) => p.open_gaps },
  { id: 'tasks', label: 'Agent tasks' },
  { id: 'settings', label: 'Settings' },
];

/** ProjectPage is one project: its header, its tab bar, and the page the route names under them. */
export default function ProjectPage({ name, route }: { name: string; route: string[] }) {
  const { data: raw, error, reload } = useData<ProjectDetail>(`projects/${q(name)}`);
  // The factory may send null for a list with nothing in it.
  const p = raw && { ...raw, fleet_list: raw.fleet_list ?? [], packs: raw.packs ?? [], connections: raw.connections ?? [] };
  if (!p) {
    if (!error) return null;
    if (!/^no project/i.test(error)) return <Notice tone="bad">{error}</Notice>;
    return (
      <div className="flex flex-col items-start gap-2 rounded-lg border border-line bg-surface p-6">
        <h1 className="text-lg font-semibold">No project named <span className="font-mono font-medium">{name}</span></h1>
        <a href="#/" className="text-accent hover:underline">See all projects</a>
      </div>
    );
  }
  const page = route[0] ?? 'overview';
  // A fleet and a database are under the fleet board; Submit opens over the Overview.
  const tab = page === 'fleet' || page === 'm' ? 'fleets' : TABS.some((t) => t.id === page) ? page : 'overview';
  const props = { p, reload };
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-xl font-semibold break-words">{p.name}</h1>
          <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[12.5px] text-muted">
            <span>{dialectName(p.dialect)} → Postgres in Meko Cloud</span>
            <a href={href('p', p.name, 'settings')} className="rounded bg-zone px-2 py-0.5 font-mono text-[11.5px] text-ink hover:bg-accent-bg">policy v{p.policy_version}</a>
          </div>
        </div>
        <LinkButton kind="primary" href={href('p', p.name, 'submit')}>Submit source databases</LinkButton>
      </div>

      <nav aria-label={`${p.name} pages`} className="flex flex-wrap gap-1 border-b border-line text-[13.5px]">
        {TABS.map((t) => {
          const on = t.id === tab;
          return (
            <a key={t.id} href={t.id === 'overview' ? href('p', p.name) : href('p', p.name, t.id)} aria-current={on ? 'page' : undefined}
              className={cx('-mb-px flex min-h-10 items-center gap-1.5 border-b-2 px-3', t.id === 'settings' && 'ml-auto',
                on ? 'border-accent font-semibold text-ink' : 'border-transparent text-muted hover:text-ink')}>
              {t.label}{t.count && <Badge n={t.count(p)} />}
            </a>
          );
        })}
      </nav>

      {tab === 'overview' && <Overview {...props} />}
      {page === 'fleets' && <FleetBoard {...props} />}
      {page === 'fleet' && <FleetPage {...props} fleet={route[1] ?? ''} />}
      {page === 'm' && <Database key={`${route[1]}/${route[2]}`} {...props} id={`${route[1]}/${route[2]}`} />}
      {page === 'reviews' && <Reviews {...props} id={route[1]} />}
      {page === 'rules' && <Rules {...props} />}
      {page === 'gaps' && <Gaps {...props} />}
      {page === 'tasks' && <Tasks {...props} id={route[1]} />}
      {page === 'settings' && <Settings key={route[1] ?? ''} {...props} fleet={route[1]} />}
      {page === 'submit' && <Submit key={route[1] ?? ''} {...props} fleet={route[1]} />}
    </div>
  );
}
