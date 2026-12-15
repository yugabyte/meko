import { useState } from 'react';
import { api, q, useData } from '../api';
import { ActionResult, Button, Card, Chip, Code, Empty, Toggle, cx, linkCls, plural, th, useAction } from '../ui';
import type { ProjectProps } from './Project';

interface Learned { MemoryID: string; Pack: string; Sig: string; V: number; Scope: string; Art: string; MigrationID: string; Fleet: string; Summary: string; Source: string; Superseded: string }

const sourceLabel: Record<string, string> = { seed: 'built in', auto: 'agent, tests pass', review: 'a person, in review', promotion: 'promoted' };

const scopeTone = (s: string) => (s === 'global' ? 'ok' : s === 'fleet' ? 'tgt' : 'muted') as 'ok' | 'tgt' | 'muted';

/** Rules is what the factory knows how to translate: the project's private and fleet rules, and the global ones. */
export default function Rules({ p, reload: reloadProject }: ProjectProps) {
  const [all, setAll] = useState(false);
  const { data: rules, reload } = useData<Learned[]>(`rules?project=${q(p.name)}${all ? '&seeds=1' : ''}`);
  const fleets = p.fleet_list;
  const [picked, setFleet] = useState('');
  const fleet = fleets.some((f) => f.name === picked) ? picked : fleets[0]?.name ?? '';
  const [run, act] = useAction();
  const [show, setShow] = useState<string | null>(null);
  const promote = (to: string, into: string, ids: string[], everything: boolean) => run(async () => {
    const r = await api('rules/promote', { to, fleet: into, ids, all: everything });
    reload();
    reloadProject();
    return r;
  });
  const live = (rules ?? []).filter((r) => !r.Superseded);
  const mine = live.filter((r) => r.Scope !== 'global');
  const priv = mine.filter((r) => r.Scope === 'private');
  const flt = mine.filter((r) => r.Scope === 'fleet');
  const privateN = priv.filter((r) => r.Fleet === fleet).length;
  const fleetN = flt.filter((r) => r.Fleet === fleet).length;
  const promoted = fleets.reduce((n, f) => n + f.promoted, 0);
  const perFleet = (rs: Learned[]) => fleets.map((f) => ({ f: f.name, n: rs.filter((r) => r.Fleet === f.name).length })).filter((x) => x.n > 0).map((x) => `${x.n} in ${x.f}`).join(', ');
  const table = all ? live.filter((r) => r.Scope === 'global') : live;
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <p className="max-w-[760px] text-[12.5px] leading-normal text-muted">What the factory knows how to translate. A rule starts private to one database. You promote it to its fleet, then to global, where every project uses it.</p>
        {fleets.length > 1 && (
          <label className="flex items-center gap-2 text-[13px] text-muted">Promote in fleet
            <select value={fleet} onChange={(e) => setFleet(e.target.value)} className="min-h-9 rounded-md border border-line bg-surface px-2 font-mono text-[12.5px] text-ink">
              {fleets.map((f) => <option key={f.name}>{f.name}</option>)}
            </select>
          </label>
        )}
      </div>

      <div className="grid grid-cols-[repeat(auto-fit,minmax(min(230px,100%),1fr))] gap-2.5">
        <ScopeCard name="Private" n={priv.length}
          text={`Used by one database only.${perFleet(priv) ? ` ${perFleet(priv)}.` : ''}`}>
          {fleet
            ? <Button kind={privateN > 0 ? 'primary' : 'default'} disabled={act.busy || privateN === 0} onClick={() => promote('fleet', fleet, [], true)}>Promote {privateN} to fleet {fleet}</Button>
            : <span className="flex min-h-9 items-center text-[12.5px] text-muted">No fleets yet</span>}
        </ScopeCard>
        <ScopeCard name="Fleet" n={flt.length} text={`Used by every database in the fleet.${perFleet(flt) ? ` ${perFleet(flt)}.` : ''}`}>
          {fleet
            ? <Button disabled={act.busy || fleetN === 0} onClick={() => promote('global', fleet, [], true)}>Promote {fleetN} to global{fleets.length > 1 ? ` from ${fleet}` : ''}</Button>
            : <span className="flex min-h-9 items-center text-[12.5px] text-muted">No fleets yet</span>}
        </ScopeCard>
        <ScopeCard name="Global" n={p.global_rules} tone="tgt" text={`Shared by all your projects, with schema names removed. ${promoted} came from this project.`}>
          <span className="flex min-h-9 items-center text-[12.5px] text-tgt">Nothing to promote: global is the top</span>
        </ScopeCard>
      </div>
      <ActionResult act={act} />

      <Card flush
        title={<span className="flex flex-wrap items-baseline gap-x-3">{all ? 'All global rules' : 'Learned in this project'}<span className="text-[12.5px] font-normal text-muted">{rules ? plural(table.length, 'rule') : ''}</span></span>}
        actions={<Toggle label="Which rules" options={[
          { label: 'This project', on: !all, onClick: () => setAll(false) },
          { label: 'All global rules', on: all, onClick: () => setAll(true) },
        ]} />}>
        {rules && table.length === 0 ? <Empty>{all ? 'No global rules.' : 'No learned rules yet. They appear as databases translate.'}</Empty> : (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[720px] border-collapse text-[13px]">
              <thead>
                <tr className="text-xs text-muted">
                  <th className={cx(th, 'pl-4')}>Construct</th><th className={th}>Scope</th><th className={th}>Written by</th><th className={th}>From</th>
                  <th className={cx(th, 'pr-4')}><span className="sr-only">Promote</span></th>
                </tr>
              </thead>
              <tbody>
                {table.map((r) => (
                  <tr key={r.MemoryID} className="border-t border-zone align-top">
                    <td className="py-2.5 pr-2 pl-4">
                      <button type="button" aria-expanded={show === r.MemoryID} className={cx(linkCls, 'text-left font-mono text-[12.5px] break-all')}
                        onClick={() => setShow(show === r.MemoryID ? null : r.MemoryID)}>{r.Sig}</button>
                      <div className="mt-0.5 text-xs text-muted">{r.Summary}</div>
                      {show === r.MemoryID && <RuleBody id={r.MemoryID} />}
                    </td>
                    <td className="px-2 py-2.5"><Chip tone={scopeTone(r.Scope)}>{r.Scope}</Chip></td>
                    <td className="px-2 py-2.5 text-muted">{sourceLabel[r.Source] ?? r.Source}</td>
                    <td className="px-2 py-2.5 font-mono text-xs break-all text-muted">{r.MigrationID || r.Fleet || (r.Source === 'seed' ? 'built in' : '—')}</td>
                    <td className="py-2.5 pr-4 pl-2 text-right">
                      {r.Scope === 'private' && <Button small disabled={act.busy} onClick={() => promote('fleet', r.Fleet, [r.MemoryID], false)}>To fleet</Button>}
                      {r.Scope === 'fleet' && <Button small disabled={act.busy} onClick={() => promote('global', r.Fleet, [r.MemoryID], false)}>To global</Button>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>

      <p className="text-xs text-muted">Only people promote. Promoting to global removes schema, table and column names first, so nothing about this project's data model leaves it.</p>
    </div>
  );
}

function ScopeCard({ name, n, text, tone, children }: { name: string; n: number; text: string; tone?: 'tgt'; children: React.ReactNode }) {
  return (
    <div className={cx('flex flex-col gap-2 rounded-lg border bg-surface px-3.5 py-3', tone === 'tgt' ? 'border-tgt/30' : 'border-line')}>
      <div className="flex items-baseline justify-between"><span className="font-semibold">{name}</span><span className="text-xl font-semibold">{n}</span></div>
      <span className="text-xs text-muted">{text}</span>
      <div className="mt-auto flex">{children}</div>
    </div>
  );
}

function RuleBody({ id }: { id: string }) {
  const { data } = useData<{ payload: any }>(`rules/${q(id)}`);
  if (!data) return null;
  return <Code className="mt-2 max-h-80 whitespace-pre-wrap">{JSON.stringify(data.payload, null, 2)}</Code>;
}
