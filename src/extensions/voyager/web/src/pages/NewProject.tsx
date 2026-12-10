import { useState } from 'react';
import { api, go, refresh, type ProjectSummary } from '../api';
import { Button, Dialog, LinkButton, MekoBox, Notice, RadioCard, inputCls } from '../ui';

// The server's rule for a project's name, checked here first so the answer is immediate.
const NAME = /^[A-Za-z0-9][A-Za-z0-9._-]{1,29}$/;

/** NewProject is the dialog that creates a project: its name, where it migrates from, and its policy. */
export default function NewProject({ projects }: { projects: ProjectSummary[] }) {
  const [name, setName] = useState('');
  const [policy, setPolicy] = useState<'defaults' | 'copy'>('defaults');
  const [picked, setPicked] = useState('');
  const copyFrom = picked || projects[0]?.name || '';
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const trimmed = name.trim();
  const bad = trimmed !== '' && !NAME.test(trimmed);
  const create = async () => {
    if (!NAME.test(trimmed) || busy) return;
    setBusy(true);
    setErr('');
    try {
      const r = await api<{ project: { name: string } }>('projects', { name: trimmed, dialect: 'sqlserver', copy_from: policy === 'copy' ? copyFrom : '' });
      refresh();
      go('p', r.project?.name ?? trimmed);
    } catch (e: any) {
      setErr(String(e?.message ?? e));
      setBusy(false);
    }
  };
  return (
    <Dialog title="New project" sub="One migration effort: its databases, its policy and what the factory learns from them."
      onClose={() => go()} onSubmit={create}
      footer={<>
        <LinkButton href="#/">Cancel</LinkButton>
        <Button type="submit" kind="primary" disabled={busy || !NAME.test(trimmed)}>{busy ? 'Creating…' : 'Create project'}</Button>
      </>}>
      <div className="flex flex-col gap-1.5">
        <label htmlFor="np-name" className="font-semibold">Project name</label>
        <input id="np-name" type="text" value={name} onChange={(e) => setName(e.target.value)} autoFocus autoComplete="off" spellCheck={false}
          aria-invalid={bad} aria-describedby="np-name-help" maxLength={30} className={inputCls} />
        <span id="np-name-help" className={bad ? 'text-xs text-bad' : 'text-xs text-muted'}>
          2 to 30 characters: letters, digits, dots, dashes and underscores, starting with a letter or digit. It names the project in Meko too.
        </span>
      </div>

      <div className="flex flex-col gap-2.5">
        <label htmlFor="np-dialect" className="font-semibold">Migrating from</label>
        <select id="np-dialect" className={`${inputCls} max-w-[260px]`} defaultValue="sqlserver"><option value="sqlserver">SQL Server</option></select>
        <span className="text-xs text-muted">Decides which built-in translation rules the project starts with. Where the databases come from is asked when you submit them.</span>
      </div>

      <div className="flex flex-col gap-2.5">
        <div className="font-semibold" id="np-policy">Policy</div>
        <div role="radiogroup" aria-labelledby="np-policy" className="flex flex-col gap-2">
          <RadioCard name="np-policy" checked={policy === 'defaults'} onChange={() => setPolicy('defaults')}
            title="Start from the defaults" sub="Easy first, hard migrations held until you release them." />
          {projects.length > 0 && (
            <RadioCard name="np-policy" checked={policy === 'copy'} onChange={() => setPolicy('copy')}
              title="Copy from another project" sub="Starts with that project's policy as it is now.">
              <div className="flex flex-col gap-1.5 pl-[26px]">
                <label htmlFor="np-copy" className="text-[12.5px] text-muted">Project to copy from</label>
                <select id="np-copy" value={copyFrom} onChange={(e) => setPicked(e.target.value)} className={`${inputCls} max-w-[260px]`}>
                  {projects.map((p) => <option key={p.name}>{p.name}</option>)}
                </select>
              </div>
            </RadioCard>
          )}
        </div>
      </div>

      <div className="flex flex-col gap-2.5">
        <div className="font-semibold">In Meko</div>
        <MekoBox title={<>A new Meko project{trimmed ? <>, <span className="font-semibold">{trimmed}</span></> : ''}</>} rows={[
          { folder: 'policy', text: <>The run context and its versions. <span className="text-ink">Made now.</span></> },
          { folder: 'fleets', text: <>One datapack per fleet: its rules and each migration's trail. <span className="text-ink">Made with each fleet's first database.</span></> },
          { folder: 'context-gaps', text: <>What the factory didn't know, and the operations log. <span className="text-ink">Made now.</span></> },
        ]} />
        <span className="text-xs text-muted">This makes 2 datapacks now and 1 more per fleet, out of your Meko plan's datapacks.</span>
      </div>

      {err && <Notice tone="bad">{err}</Notice>}
    </Dialog>
  );
}
