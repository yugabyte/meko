import { Copy, Database } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { api, go, href, refresh, useData, type FleetView, type Sample } from '../api';
import { Button, Dialog, LinkButton, MekoBox, Notice, RadioCard, cx, inputCls, plural } from '../ui';
import type { ProjectProps } from './Project';

const NEW = ''; // the saved-connection select's "a new connection" choice

function split(text: string, by: RegExp) {
  return [...new Set(text.split(by).map((s) => s.trim()).filter(Boolean))];
}

/** CopyPath shows a folder on the factory's computer with a button that copies it. */
function CopyPath({ path, small }: { path: string; small?: boolean }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(path);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch { /* no clipboard (an insecure page): the path is on screen to select */ }
  };
  return (
    <span className="flex min-w-0 flex-wrap items-center gap-2">
      <span className={cx('min-w-0 font-mono break-all', small ? 'text-[12px]' : 'flex-[1_1_280px] rounded-md border border-line bg-surface px-2.5 py-1.5 text-[12.5px]')}>{path}</span>
      <Button small onClick={copy}><Copy size={13} aria-hidden="true" /> {copied ? 'Copied' : 'Copy path'}</Button>
    </span>
  );
}

/** Submit is the dialog that hands source databases to a project: a fleet, and the sample database,
 *  schema files or a live server. While the project has no databases the sample is chosen, so a
 *  first trial needs nothing typed. */
export default function Submit({ p, fleet: preset }: ProjectProps & { fleet?: string }) {
  const first = !p.databases;
  const { data: samples } = useData<Sample[]>('samples');
  const sample = samples?.find((s) => s.default) ?? samples?.[0];
  // Fleet names are unique in the whole factory, not only in a project: every project's fleets,
  // to tell a name another project has from one that is free.
  const { data: allFleets } = useData<FleetView[]>('fleets');
  const owner = (n: string) => allFleets?.find((f) => f.name === n)?.project;
  // The sample's fleet: "sample", or the first of sample-2, sample-3, … that no other project has.
  const sampleFleet = () => ['sample', ...Array.from({ length: 50 }, (_, i) => `sample-${i + 2}`)]
    .find((n) => !owner(n) || owner(n) === p.name) ?? '';
  const [fleet, setFleetRaw] = useState(preset ?? (first ? 'sample' : ''));
  // Whether the fleet is still the one the dialog chose for the sample (not typed by the person).
  const [auto, setAuto] = useState(!preset && first);
  const setFleet = (v: string) => { setAuto(false); setFleetRaw(v); };
  useEffect(() => {
    if (auto && allFleets) setFleetRaw(sampleFleet());
  }, [allFleets, auto]);
  const [mode, setMode] = useState<'sample' | 'files' | 'live'>(first ? 'sample' : 'files');
  const [dirs, setDirs] = useState('');
  const [saved, setSaved] = useState(p.connections[0]?.name ?? NEW);
  const [conn, setConn] = useState('');
  const [dbs, setDbs] = useState('');
  const [found, setFound] = useState<string[] | null>(null);
  const [testing, setTesting] = useState(false);
  const [testErr, setTestErr] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  const name = fleet.trim();
  const existing = p.fleet_list.find((f) => f.name === name);
  const elsewhere = name && !existing ? owner(name) : undefined; // another project's fleet
  const connection = saved !== NEW ? `saved:${saved}` : conn.trim();
  const folders = split(dirs, /\n/);
  const databases = split(dbs, /[,\n]/);
  const count = mode === 'sample' ? (sample ? 1 : 0) : mode === 'files' ? folders.length : databases.length;
  const ready = name !== '' && !elsewhere && count > 0 && (mode !== 'live' || connection !== '');
  const back = href('p', p.name);

  // Each test, and each change to the connection, gets a new number: a reply to an older one is dropped.
  const testRun = useRef(0);
  const test = async () => {
    const n = ++testRun.current;
    setTesting(true);
    setTestErr('');
    setFound(null);
    try {
      const r = await api<{ databases: string[] }>('connections/test', { project: p.name, kind: 'sqlserver', connection });
      if (n === testRun.current) setFound(r.databases ?? []);
    } catch (e: any) {
      if (n === testRun.current) setTestErr(String(e?.message ?? e));
    }
    if (n === testRun.current) setTesting(false);
  };
  const toggle = (db: string) => {
    setDbs((databases.includes(db) ? databases.filter((d) => d !== db) : [...databases, db]).join(', '));
  };
  const submit = async () => {
    if (!ready || busy) return;
    setBusy(true);
    setErr('');
    const items = mode === 'sample' ? [{ fleet: name, sample: sample!.name }]
      : mode === 'files' ? folders.map((dir) => ({ fleet: name, dir }))
      : databases.map((database) => ({ fleet: name, connection, database }));
    try {
      await api('migrations', { project: p.name, items });
      refresh();
      go('p', p.name, 'fleets');
    } catch (e: any) {
      setErr(String(e?.message ?? e));
      setBusy(false);
    }
  };
  // A different server may hold different databases: what the last test listed no longer applies.
  const forget = () => { testRun.current++; setTesting(false); setFound(null); setTestErr(''); };

  return (
    <Dialog title={<>Submit source databases to {p.name}</>} sub="The SQL Server databases you're migrating from: one or many."
      onClose={() => go('p', p.name)} onSubmit={submit}
      footer={<>
        <LinkButton href={back}>Cancel</LinkButton>
        <Button type="submit" kind="primary" disabled={!ready || busy}>
          {busy ? 'Submitting…' : mode === 'sample' ? 'Submit the sample database' : count > 0 ? `Submit ${plural(count, 'source database')}` : 'Submit source databases'}
        </Button>
      </>}>
      <div className="flex flex-col gap-1.5">
        <label htmlFor="sb-fleet" className="font-semibold">Fleet</label>
        <input id="sb-fleet" type="text" list="sb-fleets" value={fleet} onChange={(e) => setFleet(e.target.value)} autoComplete="off" spellCheck={false}
          autoFocus={!preset} className={cx(inputCls, 'max-w-[260px] font-mono text-[13px]')} />
        <datalist id="sb-fleets">{p.fleet_list.map((f) => <option key={f.name} value={f.name} />)}</datalist>
        <span className="text-xs text-muted">A fleet is a group of source databases that learn from each other, nothing more. Pick one of the project's fleets or type a new name. A single database goes in a fleet of its own.</span>
        {elsewhere && <Notice tone="bad">The fleet {name} belongs to the project {elsewhere}. Fleet names are unique in the factory: pick another.</Notice>}
      </div>

      <div className="flex flex-col gap-2.5">
        <div className="font-semibold" id="sb-source">Source databases</div>
        <div role="radiogroup" aria-labelledby="sb-source" className="flex flex-col gap-2">
          {sample && (
            <RadioCard name="sb-source" checked={mode === 'sample'} onChange={() => { setMode('sample'); if (!fleet.trim()) { setFleetRaw(sampleFleet()); setAuto(true); } }}
              title="The sample database" sub={<><span className="font-mono">{sample.name}</span>, a small SQL Server database that ships with the factory. Nothing to provide.</>}>
              <div className="flex flex-col gap-2 pl-[26px] text-[13px]">
                <span>{sample.objects}{sample.holds.has_stats ? ` · ${sample.holds.total_rows.toLocaleString()} rows, ${sample.holds.total_mb.toFixed(1)} MB (from stats.json)` : ''}</span>
                <CopyPath path={sample.dir} />
                <span className="text-xs text-muted">Open this folder to see the files and their formats. Its README says how to export the same files from your own database.</span>
              </div>
            </RadioCard>
          )}

          <RadioCard name="sb-source" checked={mode === 'files'} onChange={() => setMode('files')}
            title="SQL schema files" sub="Scripts you exported from the source. Nothing connects to your server. Schema only.">
            <div className="flex flex-col gap-3 pl-[26px]">
              <div className="flex flex-col gap-1.5">
                <span className="text-[12.5px] text-muted">What goes in a folder, one folder per database</span>
                <dl className="grid grid-cols-[auto_1fr] gap-x-3.5 gap-y-1.5 text-[13px]">
                  <dt className="font-mono whitespace-nowrap">schema.sql</dt>
                  <dd><span className="font-semibold">Required.</span> The whole database scripted to one file: in SSMS, Tasks › Generate Scripts, all objects, "Save as script file", single file.</dd>
                  <dt className="font-mono whitespace-nowrap">stats.json</dt>
                  <dd>Optional. Rows and size per table, for the plan's size and copy-time estimates. Run the sample's <span className="font-mono">export_stats.sql</span> on your database and save what it prints.</dd>
                </dl>
                {sample && (
                  <div className="flex flex-col gap-1 text-xs text-muted">
                    <span>A worked example with both files:</span>
                    <CopyPath path={sample.dir} small />
                  </div>
                )}
              </div>
              <div className="flex flex-col gap-1.5">
                <label htmlFor="sb-dir" className="text-[12.5px] text-muted">Folders on this computer, one per line</label>
                <textarea id="sb-dir" rows={3} value={dirs} onChange={(e) => setDirs(e.target.value)} spellCheck={false}
                  placeholder={'~/exports/billing\n~/exports/hr_lite'} className={cx(inputCls, 'resize-y py-2 font-mono text-[13px] leading-normal')} />
              </div>
              <span className="text-xs text-muted">Type mappings the factory hasn't seen are tested on made-up values, since there is no server to read real ones from. Each comes to you for review.</span>
            </div>
          </RadioCard>

          <RadioCard name="sb-source" checked={mode === 'live'} onChange={() => setMode('live')}
            title="A live SQL Server" sub="The factory reads the schema itself, and moves the data.">
            <div className="flex flex-col gap-3 pl-[26px]">
              {p.connections.length > 0 && (
                <div className="flex flex-col gap-1.5">
                  <label htmlFor="sb-saved" className="text-[12.5px] text-muted">Connection</label>
                  <select id="sb-saved" value={saved} onChange={(e) => { setSaved(e.target.value); forget(); }} className={cx(inputCls, 'text-[13px]')}>
                    {p.connections.map((c) => <option key={c.name} value={c.name}>{c.name} ({c.url})</option>)}
                    <option value={NEW}>A new connection</option>
                  </select>
                </div>
              )}
              {saved === NEW && (
                <div className="flex flex-col gap-1.5">
                  <label htmlFor="sb-conn" className="text-[12.5px] text-muted">Connection string (a read-only login)</label>
                  <input id="sb-conn" type="text" value={conn} onChange={(e) => { setConn(e.target.value); forget(); }} autoComplete="off" spellCheck={false}
                    placeholder="sqlserver://readonly_user:password@sql.example.com:1433" className={cx(inputCls, 'font-mono text-[13px]')} />
                </div>
              )}
              <div className="flex flex-wrap items-end gap-3">
                <div className="flex flex-[1_1_240px] flex-col gap-1.5">
                  <label htmlFor="sb-dbs" className="text-[12.5px] text-muted">Databases</label>
                  <input id="sb-dbs" type="text" value={dbs} onChange={(e) => setDbs(e.target.value)} autoComplete="off" spellCheck={false}
                    placeholder="orders_core, hr_lite" className={cx(inputCls, 'font-mono text-[13px]')} />
                </div>
                <Button disabled={testing || connection === ''} onClick={test}>{testing ? 'Testing…' : 'Test and list databases'}</Button>
              </div>
              {testErr && <Notice tone="bad">{testErr}</Notice>}
              {found && found.length === 0 && <Notice>It connects, but that login sees no databases.</Notice>}
              {found && found.length > 0 && (
                <fieldset className="flex flex-col gap-1.5">
                  <legend className="mb-1.5 text-[12.5px] text-muted">It connects. Tick the databases to submit:</legend>
                  <div className="flex flex-wrap gap-1.5">
                    {found.map((db) => (
                      <label key={db} className={cx('flex cursor-pointer items-center gap-1.5 rounded border px-2 py-1 font-mono text-[12.5px]',
                        databases.includes(db) ? 'border-accent bg-accent-bg' : 'border-line bg-surface')}>
                        <input type="checkbox" checked={databases.includes(db)} onChange={() => toggle(db)} />{db}
                      </label>
                    ))}
                  </div>
                </fieldset>
              )}
            </div>
            <span className="pl-[26px] text-xs text-muted">The password is kept on this computer for this project and shown as dots afterwards. It is never sent to Meko.</span>
          </RadioCard>
        </div>
      </div>

      {mode !== 'live' && (
        <Notice><span className="font-semibold text-ink">Schema only.</span>{' '}
          {mode === 'sample' ? 'The sample is read from files' : 'Schema files carry no rows'}, so the factory assesses, plans, translates, tests and applies {mode === 'sample' ? 'its' : 'their'} schema, and finishes there. Copying and verifying data needs a live SQL Server.</Notice>
      )}

      <div className="flex flex-col gap-2.5">
        <div className="font-semibold">Target databases</div>
        <div className="flex items-start gap-2 rounded-lg border border-tgt/30 bg-tgt-bg px-3.5 py-2.5 text-[13px]">
          <Database size={16} className="mt-0.5 shrink-0 text-tgt" aria-hidden="true" />
          <span>Postgres in Meko Cloud. The factory makes one target database for each source database, so there is nothing to set up or choose here.</span>
        </div>
      </div>

      <div className="flex flex-col gap-2.5">
        <div className="font-semibold">In Meko</div>
        <MekoBox title={<>The Meko project <span className="font-semibold">DB Migrate {p.name}</span></>} rows={[{
          folder: 'fleets',
          text: !name ? 'The fleet gets a datapack of its own: its rules and each migration\'s trail.'
            : elsewhere ? <>No datapack: the fleet <span className="font-mono text-[12.5px] text-ink">{name}</span> belongs to the project {elsewhere}.</>
            : existing ? <>The fleet already has its datapack, <span className="font-mono text-[12.5px] text-ink">{existing.pack || `db-migrate/${p.name}/fleet/${name}`}</span>. <span className="text-ink">Nothing new is made.</span></>
            : <>A new datapack, <span className="font-mono text-[12.5px] text-ink">db-migrate/{p.name}/fleet/{name}</span>: the fleet's rules and each migration's trail. <span className="text-ink">Made now.</span></>,
        }]} />
        <span className="text-xs text-muted">
          {existing ? 'This makes no datapack: the fleet has been used before.' : 'This makes 1 datapack, out of your Meko plan\'s datapacks. A fleet you\'ve used before makes none.'}
        </span>
      </div>

      {err && <Notice tone="bad">{err}</Notice>}
    </Dialog>
  );
}
