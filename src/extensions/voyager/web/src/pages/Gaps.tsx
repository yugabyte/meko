import { useState } from 'react';
import { dbHref, q, useData } from '../api';
import { Card, Chip, Code, Empty, Toggle, cx, linkCls, plural, th } from '../ui';
import type { ProjectProps } from './Project';

export interface Gap { key: string; purpose: string; lookup_key: string; status: string; count: number; migrations: string[];
  suggestion: string; suggested_pack: string; impact: Record<string, number>; first_run?: string; resolved_run?: string; resolved_by?: string }

const FILTERS = ['open', 'resolved', 'all'];

/** Gaps is what the factory looked for and didn't find while working on this project's databases. */
export default function Gaps({ p }: ProjectProps) {
  const [status, setStatus] = useState('open');
  const { data: gaps } = useData<Gap[]>(`gaps?project=${q(p.name)}&status=${status}`);
  const { data: report } = useData<{ markdown: string }>(`gaps/report?project=${q(p.name)}`);
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <p className="max-w-[760px] text-[12.5px] leading-normal text-muted">What the factory looked for and didn't find. Each gap is kept in the project's <span className="font-mono">context-gaps</span> datapack, ranked by how much it blocks, and closes on its own when a rule arrives: built in, learned by tests, or learned in a review.</p>
        <Toggle label="Which context gaps" options={FILTERS.map((s) => ({ label: s[0].toUpperCase() + s.slice(1), on: status === s, onClick: () => setStatus(s) }))} />
      </div>
      <Card flush title={gaps ? plural(gaps.length, 'context gap') : 'Context gaps'}>
        {gaps?.length === 0 ? <Empty>{status === 'open' ? 'Nothing is missing right now.' : status === 'resolved' ? 'None resolved yet.' : 'None yet.'}</Empty> : (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[640px] border-collapse text-[13px]">
              <thead>
                <tr className="text-xs text-muted">
                  <th className={cx(th, 'pl-4')}>Missing</th><th className={th}>Status</th><th className={th}>Seen</th><th className={cx(th, 'pr-4')}>In</th>
                </tr>
              </thead>
              <tbody>
                {gaps?.map((g) => (
                  <tr key={g.key} className="border-t border-zone align-top">
                    <td className="py-2.5 pr-2 pl-4"><div className="font-mono text-[12.5px] break-all">{g.lookup_key}</div><div className="mt-0.5 text-xs text-muted">{g.suggestion}</div></td>
                    <td className="px-2 py-2.5">
                      <Chip tone={g.status === 'open' ? 'warn' : g.status === 'resolved' ? 'ok' : 'muted'}>{g.status}</Chip>
                      {g.resolved_run && <div className="mt-0.5 text-[11px] text-muted">at {g.resolved_run}</div>}
                    </td>
                    <td className="px-2 py-2.5 font-mono whitespace-nowrap">{g.count}×</td>
                    <td className="py-2.5 pr-4 pl-2 text-xs">
                      {(g.migrations ?? []).map((m, i) => <span key={m}>{i > 0 ? ', ' : ''}<a href={dbHref(p.name, m)} className={cx(linkCls, 'font-mono')}>{m}</a></span>)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
      {report && (
        <details className="rounded-lg border border-line bg-surface p-4">
          <summary className="cursor-pointer text-[13px] font-semibold">The gaps report (as the CLI prints it)</summary>
          <Code className="mt-3 max-h-[500px] whitespace-pre-wrap">{report.markdown}</Code>
        </details>
      )}
    </div>
  );
}
