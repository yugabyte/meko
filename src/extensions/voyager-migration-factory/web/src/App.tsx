import { Gauge } from 'lucide-react';
import { href, isConnected, useData, useLive, useRoute, type ProjectSummary, type Status } from './api';
import { Badge, Notice, cx } from './ui';
import Projects from './pages/Projects';
import NewProject from './pages/NewProject';
import ProjectPage from './pages/Project';

// The shell: the header, the rail of projects, and the page the route names.
//   #/                      the projects (or the first run, with none)
//   #/new                   the New project dialog, over the projects
//   #/p/<project>[/<page>]  one project and its pages (pages/Project.tsx)
export default function App() {
  const route = useRoute();
  const { data: status } = useData<Status>('status');
  const { data: projects, error } = useData<ProjectSummary[]>('projects');
  useLive(); // the live dot follows the event stream
  const open = route[0] === 'p' ? route[1] : undefined;
  const live = isConnected();
  return (
    <div className="flex min-h-screen flex-col">
      <header className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-line bg-surface px-5 py-3">
        <a href="#/" className="flex items-center gap-2 font-semibold">
          <Gauge size={18} className="text-accent" aria-hidden="true" /> Voyager Migration Factory
        </a>
        <span className="text-xs text-muted">learning through Meko</span>
        <span className={cx('ml-auto flex items-center gap-1.5 font-mono text-xs', live ? 'text-ok' : 'text-muted')}>
          <i className={cx('block size-2 rounded-full', live ? 'bg-ok' : 'bg-muted')} />{live ? 'live' : 'connecting'}
        </span>
      </header>
      <div className="flex flex-1 flex-col md:flex-row">
        <nav aria-label="Projects" className="flex shrink-0 flex-col gap-1 border-b border-line p-3 md:w-56 md:border-r md:border-b-0">
          <div className="px-2.5 py-1 text-[11px] font-semibold tracking-wider text-muted uppercase">Projects</div>
          {projects?.length === 0 && <div className="px-2.5 py-1 text-[12.5px] text-muted">None yet</div>}
          {projects?.map((p) => (
            <a key={p.name} href={href('p', p.name)} aria-current={p.name === open ? 'page' : undefined}
              className={cx('flex min-h-9 items-center gap-2 rounded-md px-2.5 text-[13px]', p.name === open ? 'bg-accent-bg font-semibold' : 'hover:bg-zone')}>
              <span className="min-w-0 flex-1 truncate">{p.name}</span>
              <Badge n={p.open_reviews + p.open_gaps + p.held} />
            </a>
          ))}
          <a href="#/new" className="flex min-h-9 items-center gap-2 rounded-md px-2.5 text-[13px] font-medium text-accent hover:bg-zone">+ New project</a>
          <div className="mt-auto hidden px-2.5 pt-4 pb-1 text-[11px] leading-snug text-muted md:block">
            Agents propose, people decide. Your actions here are recorded as <span className="font-mono">{status?.actor ?? 'person'}</span>.
          </div>
        </nav>
        <main className="min-w-0 flex-1 p-4 md:p-5">
          {open
            ? <ProjectPage name={open} route={route.slice(2)} />
            : error && !projects ? <Notice tone="bad">{error}</Notice>
            : projects && <Projects projects={projects} />}
        </main>
      </div>
      {route[0] === 'new' && <NewProject projects={projects ?? []} />}
    </div>
  );
}
