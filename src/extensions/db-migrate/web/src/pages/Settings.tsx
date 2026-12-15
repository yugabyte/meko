import { useState } from 'react';
import { api, del, dialectName, go, q, refresh, useData } from '../api';
import { ActionResult, Button, Card, Chip, Code, MekoLink, Notice, inputCls, plural, useAction } from '../ui';
import type { FleetView } from '../api';
import type { ProjectProps } from './Project';

interface PolicyDoc { run_context: any; org_version: number; fleet_version?: number; override_fields?: Record<string, any>; estimators_version: number; context_sources: string[] }

// The settings people change most. Each is one path in the run context (a versioned memory in Meko).
const KNOBS: { path: string; label: string; help: string; options?: string[]; kind?: 'number' | 'bool' }[] = [
  { path: 'pipeline.stop_after', label: 'Stop after', help: 'How far migrations go; stop after plan to size a fleet without translating it, or after translate to read the translations before anything is tested.', options: ['', 'assess', 'plan', 'translate', 'test', 'apply', 'migrate'] },
  { path: 'concurrency.worker_slots', label: 'Worker slots', help: 'The slot budget; easy costs 1, medium 2, hard 4. Raise it live.', kind: 'number' },
  { path: 'concurrency.assessment_slots', label: 'Assessment slots', help: 'How many databases assess or plan at once.', kind: 'number' },
  { path: 'ordering.hard_start_when', label: 'Hard migrations start', help: 'Held until a person releases them, or start when easy ones are done.', options: ['easy_medium_done_then_release', 'easy_queue_empty_or_age'] },
  { path: 'classification.easy_min_hit_rate', label: 'Easy at rule hit rate of at least', help: 'Raising it reclassifies databases on their next assess.', kind: 'number' },
  { path: 'unknown_translation.review_if_pass_rate', label: 'Review a near pass at or above', help: 'Share of tests passing that goes straight to review.', kind: 'number' },
  { path: 'collation_policy', label: 'Case-insensitive columns', help: 'How CI collations are carried to Postgres: icu_nondeterministic keeps SQL Server\'s behaviour (there is no citext in Meko Cloud).', options: ['preserve_case', 'icu_nondeterministic', 'citext'] },
  { path: 'agent_tasks.headless.enabled', label: 'Let a background agent answer agent tasks', help: 'Off: every task waits for one of your own agent sessions.', kind: 'bool' },
  { path: 'agent_tasks.headless.claim_after_seconds', label: 'The background agent waits (seconds)', help: 'Gives one of your own agent sessions the first chance at a task.', kind: 'number' },
  { path: 'models.translate', label: 'Translate model hint', help: 'The model named in agent tasks for known patterns.' },
  { path: 'target.cluster_cores', label: 'Target cluster size (cores)', help: 'What a fleet\'s cluster takes of the account\'s Postgres cores. Read when the cluster is made: a cluster that exists keeps its size. 0.25 with a 0.25 test branch fits a free Meko Cloud account.', kind: 'number' },
  { path: 'sandbox.branch_cores', label: 'Test branch size (cores)', help: 'What a fleet\'s test branch takes while its databases are tested.', kind: 'number' },
];

function get(o: any, path: string) { return path.split('.').reduce((x, k) => (x == null ? x : x[k]), o); }

const WHOLE = ''; // the "Applies to" choice for the whole project

/** Settings is the project's own page: its policy, a fleet's target cluster, its saved source connections, where it lives in Meko, and deleting it. */
export default function Settings({ p, reload, fleet: preset }: ProjectProps & { fleet?: string }) {
  // "Applies to": the whole project, or one fleet. A fleet's own settings show its target cluster too.
  const [picked, setPicked] = useState(preset ?? WHOLE);
  const fleet = p.fleet_list.some((f) => f.name === picked) ? picked : WHOLE;
  const view = p.fleet_list.find((f) => f.name === fleet);
  return (
    <div className="flex max-w-[820px] flex-col gap-4">
      <Card title="Project">
        <div className="flex flex-wrap gap-4">
          <div className="flex flex-[1_1_240px] flex-col gap-1.5">
            <label htmlFor="st-name" className="text-[12.5px] text-muted">Name</label>
            <input id="st-name" type="text" value={p.name} readOnly className={`${inputCls} bg-zone`} />
          </div>
          <div className="flex flex-[1_1_240px] flex-col gap-1.5">
            <span className="text-[12.5px] text-muted">Migrating from</span>
            <span className="flex min-h-10 items-center">{dialectName(p.dialect)}</span>
          </div>
        </div>
      </Card>

      <Policy p={p} reload={reload} fleet={fleet} pick={setPicked} />
      {view && <TargetCluster key={view.name} f={view} reload={reload} />}
      <Connections p={p} reload={reload} />

      <Card title="In Meko" flush>
        <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-3 text-[13px]">
          <span>The Meko project <span className="font-semibold">DB Migrate {p.name}</span>: {plural(Object.keys(p.folders ?? {}).length, 'folder')}, {plural(p.packs.length, 'datapack')}.</span>
          {p.meko_project_id && <MekoLink path={`/projects/${p.meko_project_id}`}>Open it in Meko</MekoLink>}
        </div>
      </Card>

      <DeleteProject p={p} />
    </div>
  );
}

// How the project's migrations run. One setting is saved at a time; each save is a new version.
function Policy({ p, reload: reloadProject, fleet, pick }: ProjectProps & { fleet: string; pick: (fleet: string) => void }) {
  const fleets = p.fleet_list;
  const scope = fleet ? 'fleet' : 'project';
  const { data: doc, reload } = useData<PolicyDoc>(`policy?project=${q(p.name)}&fleet=${q(fleet)}`);
  const [run, act] = useAction();
  const [draft, setDraft] = useState<Record<string, string>>({});
  const set = (path: string, value: string) => run(async () => {
    const r = await api('policy', { scope, project: p.name, fleet, path, value: value === '' ? '""' : value });
    setDraft((d) => { const n = { ...d }; delete n[path]; return n; });
    reload();
    reloadProject();
    return r;
  });
  const control = 'min-h-10 w-full rounded-md border border-line bg-surface px-2.5 font-mono text-[12.5px] text-ink';
  return (
    <Card flush
      title={<span className="flex flex-wrap items-center gap-2">Policy
        {doc && <Chip tone="accent" mono>v{doc.org_version}</Chip>}
        {doc?.fleet_version ? <Chip tone="tgt" mono>{fleet} override v{doc.fleet_version}</Chip> : null}
      </span>}
      actions={<label className="flex items-center gap-2 text-[13px] font-normal text-muted">Applies to
        <select id="st-scope" value={fleet} onChange={(e) => { pick(e.target.value); setDraft({}); }} className="min-h-9 rounded-md border border-line bg-surface px-2 text-ink">
          <option value={WHOLE}>The whole project</option>
          {fleets.map((f) => <option key={f.name} value={f.name}>Only {f.name}</option>)}
        </select>
      </label>}>
      <p className="px-4 pt-3 text-[12.5px] text-muted">
        How this project's migrations run. Each change is a new version, kept in the project's policy datapack, and the factory reads it again on its next cycle.
        {fleet ? <> What you set here is written as an override for <span className="font-mono">{fleet}</span> only.</> : ''}
      </p>
      <div className="flex flex-col gap-3 px-4 pt-3">
        {doc?.override_fields && fleet && <Notice>{fleet} overrides: <span className="font-mono break-all">{JSON.stringify(doc.override_fields)}</span></Notice>}
        <ActionResult act={act} />
      </div>
      {doc && (
        <div className="flex flex-col divide-y divide-zone px-4 pt-1">
          {KNOBS.map((k) => {
            const cur = get(doc.run_context, k.path);
            const val = draft[k.path] ?? (cur === undefined || cur === null ? '' : String(cur));
            const changed = draft[k.path] !== undefined && draft[k.path] !== String(cur ?? '');
            const id = `st-${k.path}`;
            const change = (v: string) => setDraft({ ...draft, [k.path]: v });
            return (
              <div key={k.path} className="grid gap-x-4 gap-y-2 py-3 md:grid-cols-[240px_minmax(0,1fr)_auto] md:items-start">
                <div><label htmlFor={id} className="text-[13px] font-medium">{k.label}</label><div className="font-mono text-[11px] break-all text-muted">{k.path}</div></div>
                <div className="flex flex-col gap-1">
                  {k.options ? (
                    <select id={id} value={val} onChange={(e) => change(e.target.value)} className={control}>
                      {k.options.map((o) => <option key={o} value={o}>{o || 'Run all seven stages'}</option>)}
                    </select>
                  ) : k.kind === 'bool' ? (
                    <select id={id} value={val} onChange={(e) => change(e.target.value)} className={control}>
                      <option value="true">true</option><option value="false">false</option>
                    </select>
                  ) : (
                    <input id={id} value={val} inputMode={k.kind === 'number' ? 'decimal' : undefined} onChange={(e) => change(e.target.value)} className={control} />
                  )}
                  <span className="text-xs text-muted">{k.help}</span>
                </div>
                <Button kind={changed ? 'primary' : 'default'} disabled={!changed || act.busy} onClick={() => set(k.path, val)}>Set</Button>
              </div>
            );
          })}
        </div>
      )}
      {doc && (
        <details className="border-t border-zone px-4 py-3">
          <summary className="cursor-pointer text-[13px] text-accent">The whole policy in effect{fleet ? ` for ${fleet}` : ''}</summary>
          <Code className="mt-3 max-h-[560px]">{JSON.stringify(doc.run_context, null, 2)}</Code>
          <p className="mt-2 text-xs break-words text-muted">Estimators v{doc.estimators_version}. Where it came from: {doc.context_sources?.join('; ')}</p>
        </details>
      )}
    </Card>
  );
}

// A fleet's target cluster in Meko Cloud: every database of the fleet is a database in it. Deleting
// it is the one way to free its cores, and it takes every database of the fleet with it.
function TargetCluster({ f, reload }: { f: FleetView; reload: () => void }) {
  const [confirming, setConfirming] = useState(false);
  const [typed, setTyped] = useState('');
  const [run, act] = useAction();
  const clusters = f.clusters ?? [];
  const dbs = clusters.reduce((n, c) => n + c.databases.length, 0);
  const what = clusters.length === 1 ? 'cluster' : `${clusters.length} clusters`;
  return (
    <Card title={`Target cluster of ${f.name}`} flush>
      {clusters.length === 0 && (
        <p className="px-4 py-3 text-[13px] text-muted">None yet. The Test stage of the fleet's first database makes it in Meko Cloud; every database of the fleet then gets a database of its own in it.</p>
      )}
      <ul className="flex flex-col divide-y divide-zone">
        {clusters.map((c) => (
          <li key={c.name} className="flex flex-col gap-1 px-4 py-3 text-[13px]">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-mono text-[12.5px] font-medium break-all">{c.name}</span>
              {c.cores ? <Chip mono>{c.cores} cores</Chip> : null}
              <span className="text-muted">{plural(c.databases.length, 'database')}</span>
            </div>
            <div className="font-mono text-[12px] break-all text-muted">{c.databases.join(', ')}</div>
          </li>
        ))}
      </ul>
      {clusters.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-zone px-4 py-3 text-[13px]">
          <span className="flex-[1_1_320px] text-muted">Kept until you delete it. Deleting frees its cores for the fleets waiting behind it, and removes every database migrated into it.</span>
          {!confirming && <Button kind="danger" onClick={() => { setConfirming(true); setTyped(''); }}>Delete {what} and {plural(dbs, 'database')}</Button>}
        </div>
      )}
      {confirming && clusters.length > 0 && (
        <div className="mx-4 mb-4 flex flex-col gap-2 rounded border border-bad p-3 text-[13px]">
          <label htmlFor="st-cluster-delete">This deletes the {what} and the data of {plural(dbs, 'database')}. It can't be undone. Type <span className="font-mono font-medium">{f.name}</span> to go ahead.</label>
          <div className="flex flex-wrap gap-2">
            <input id="st-cluster-delete" value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false}
              className="min-h-9 min-w-0 flex-1 rounded border border-line bg-surface px-2 font-mono text-[12.5px]" />
            <Button kind="danger" disabled={act.busy || typed !== f.name}
              onClick={() => run(async () => { const r = await api(`fleets/${q(f.name)}/cluster/delete`, {}); setConfirming(false); reload(); return r; })}>{act.busy ? 'Deleting…' : 'Delete'}</Button>
            <Button onClick={() => setConfirming(false)}>Keep it</Button>
          </div>
        </div>
      )}
      {(act.msg || act.err) && <div className="px-4 pb-3"><ActionResult act={act} /></div>}
    </Card>
  );
}

function Connections({ p, reload }: ProjectProps) {
  const [run, act] = useAction();
  return (
    <Card title="Source connections" flush>
      {p.connections.length === 0 && <p className="px-4 pt-3 text-[13px] text-muted">None saved.</p>}
      <ul className="flex flex-col divide-y divide-zone">
        {p.connections.map((c) => (
          <li key={c.name} className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3 text-[13px]">
            <span className="font-medium">{c.name}</span>
            <span className="min-w-0 font-mono text-[12.5px] break-all text-muted">{c.url}</span>
            <span className="ml-auto">
              <Button disabled={act.busy} onClick={() => run(async () => { const r = await del(`projects/${q(p.name)}/connections/${q(c.name)}`); reload(); return r; })}>Remove</Button>
            </span>
          </li>
        ))}
      </ul>
      {(act.msg || act.err) && <div className="px-4 pb-1"><ActionResult act={act} /></div>}
      <p className="px-4 py-3 text-xs text-muted">Saved when you submit from a live server. Kept on this computer, never sent to Meko.</p>
    </Card>
  );
}

function DeleteProject({ p }: { p: ProjectProps['p'] }) {
  const [confirming, setConfirming] = useState(false);
  const [typed, setTyped] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const remove = async () => {
    setBusy(true);
    setErr('');
    try {
      await del(`projects/${q(p.name)}`);
      refresh();
      go();
    } catch (e: any) {
      setErr(String(e?.message ?? e));
      setBusy(false);
    }
  };
  return (
    <Card title="Delete project" tone="bad" flush>
      <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-[13px]">
        <span className="flex-[1_1_320px] text-muted">Deletes the project, its datapacks and its databases in Meko Cloud. Rules already promoted to global stay.</span>
        {!confirming && <Button kind="danger" onClick={() => { setConfirming(true); setTyped(''); }}>Delete project</Button>}
      </div>
      {confirming && (
        <div className="mx-4 mb-4 flex flex-col gap-2 rounded border border-bad p-3 text-[13px]">
          <label htmlFor="st-delete">This can't be undone. Type <span className="font-mono font-medium">{p.name}</span> to go ahead.</label>
          <div className="flex flex-wrap gap-2">
            <input id="st-delete" value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false}
              className="min-h-9 min-w-0 flex-1 rounded border border-line bg-surface px-2 font-mono text-[12.5px]" />
            <Button kind="danger" disabled={busy || typed !== p.name} onClick={remove}>{busy ? 'Deleting…' : 'Delete project'}</Button>
            <Button onClick={() => setConfirming(false)}>Keep it</Button>
          </div>
          {err && <Notice tone="bad">{err}</Notice>}
        </div>
      )}
    </Card>
  );
}
