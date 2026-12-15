import { useEffect, useState } from 'react';
import { dbHref, go, href, q, useData, type Status, type Task } from '../api';
import { Card, Chip, Code, Empty, Notice, Toggle, ago, cx, linkCls } from '../ui';
import type { ProjectProps } from './Project';

const tone = (s: string) => (s === 'open' ? 'warn' : s === 'claimed' ? 'accent' : s === 'cancelled' ? 'muted' : s === 'failed' ? 'bad' : 'ok') as 'warn' | 'accent' | 'muted' | 'bad' | 'ok';
const word: Record<string, string> = { open: 'waiting for an agent', claimed: 'being answered', answered: 'answered, being tested', consumed: 'answered and used', failed: 'failed' };

// Who answers agent tasks, as the project's policy names them.
const ANSWERER: Record<string, string> = {
  session: 'your own agent sessions', headless: 'a background agent on this computer', provider: 'a model called with an API key',
};

/** Tasks is what the factory asked an agent to work out, for reading: nothing here is a person's to decide. */
export default function Tasks({ p, id }: ProjectProps & { id?: string }) {
  const [filter, setFilter] = useState<'active' | 'answered'>('active');
  const { data: active } = useData<Task[]>(`tasks?project=${q(p.name)}&status=active`);
  // Answered is every task that isn't in progress: one the worker has used reads "consumed", and
  // it belongs here too.
  const { data: all } = useData<Task[]>(`tasks?project=${q(p.name)}&status=`);
  const answered = all?.filter((t) => t.status !== 'open' && t.status !== 'claimed');
  const { data: st } = useData<Status>(`status?project=${q(p.name)}`);
  const list = filter === 'active' ? active : answered;
  const selected = id ? Number(id) : list?.[0]?.id;
  // A task opened by its link shows in the list it belongs to.
  const inAnswered = id ? answered?.some((t) => t.id === Number(id)) : false;
  useEffect(() => { if (inAnswered) setFilter('answered'); }, [inAnswered]);
  // Another list: its first task shows, not the one picked in the other list.
  const pick = (f: 'active' | 'answered') => { setFilter(f); if (id) go('p', p.name, 'tasks'); };
  const who = (st?.answerers ?? []).map((a) => ANSWERER[a] ?? a);
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <p className="max-w-[720px] text-[12.5px] leading-normal text-muted">What the factory has asked an agent to work out. Agents answer these on their own, and every answer is tested before it's used. You only need this page to see why something is slow or stuck.</p>
        <Toggle label="Which agent tasks" options={[
          { label: `In progress ${active?.length ?? ''}`, on: filter === 'active', onClick: () => pick('active') },
          { label: `Answered ${answered?.length ?? ''}`, on: filter === 'answered', onClick: () => pick('answered') },
        ]} />
      </div>

      {st?.answerers && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border border-line bg-surface px-3 py-2 text-[13px]">
          <span>Answering now: <span className="font-medium">{who.length ? who.join(' and ') : 'nobody'}</span></span>
          {who.length === 0 && <span className="text-warn">Tasks wait until an answerer is turned on.</span>}
          <a href={href('p', p.name, 'settings')} className={cx(linkCls, 'ml-auto')}>Change in Settings</a>
        </div>
      )}

      <div className="flex flex-wrap items-start gap-4">
        <div className="flex min-w-0 flex-[1_1_260px] flex-col overflow-hidden rounded-lg border border-line bg-surface">
          {list?.length === 0 && <Empty>{filter === 'active' ? 'No agent tasks in progress.' : 'No answered tasks yet.'}</Empty>}
          {list?.map((t) => (
            <a key={t.id} href={href('p', p.name, 'tasks', String(t.id))} aria-current={t.id === selected ? 'true' : undefined}
              className={cx('flex flex-col gap-1.5 border-b border-l-[3px] border-b-zone px-3.5 py-3 last:border-b-0',
                t.id === selected ? 'border-l-accent bg-accent-bg/40' : 'border-l-transparent hover:bg-bg')}>
              <span className="text-[13px] font-medium break-words">{t.purpose}</span>
              <span className="flex flex-wrap items-center gap-1.5 text-[11.5px] text-muted">
                <span>{t.migration_id.replace('/', ' / ')}</span><Chip tone={tone(t.status)}>{word[t.status] ?? t.status}</Chip>
              </span>
              <span className="text-xs text-muted">
                {t.answered_at ? `Answered ${ago(t.answered_at)}${t.answered_identity ? ` by ${t.answered_identity}` : ''}` : `Filed ${ago(t.created_at)}`}
              </span>
            </a>
          ))}
        </div>
        <div className="min-w-0 flex-[3_1_520px]">{selected ? <TaskDetail project={p.name} id={selected} /> : null}</div>
      </div>
    </div>
  );
}

function TaskDetail({ project, id }: { project: string; id: number }) {
  const { data: t, error } = useData<Task>(`tasks/${id}`);
  if (error && !t) return <Notice tone="bad">{error}</Notice>;
  if (!t) return null;
  let answer = t.answer ?? '';
  try { answer = JSON.stringify(JSON.parse(answer), null, 2); } catch { /* not JSON */ }
  const fact = 'text-muted';
  return (
    <Card flush title={<span className="font-medium break-words">#{t.id} · {t.purpose}</span>} actions={<Chip tone={tone(t.status)}>{word[t.status] ?? t.status}</Chip>}>
      <div className="flex flex-col gap-3.5 p-4 text-[13px]">
        <div className="grid grid-cols-[repeat(auto-fit,minmax(180px,1fr))] gap-x-4 gap-y-2 text-[12.5px]">
          <span><span className={fact}>Database</span><br /><a href={dbHref(project, t.migration_id)} className={cx(linkCls, 'font-mono break-all')}>{t.migration_id}</a></span>
          <span><span className={fact}>Filed</span><br />{ago(t.created_at)}</span>
          {t.lease_owner && <span><span className={fact}>Taken by</span><br /><span className="font-mono break-all">{t.lease_owner}</span></span>}
          {t.answered_identity && <span><span className={fact}>Answered by</span><br /><span className="font-mono break-all">{t.answered_identity}</span> ({t.answered_by}) {ago(t.answered_at)}</span>}
          <span><span className={fact}>Kind</span><br /><span className="font-mono">{t.kind}</span></span>
          {t.model && <span><span className={fact}>Model hint</span><br /><span className="font-mono">{t.model}</span></span>}
          <span><span className={fact}>Cache key</span><br /><span className="font-mono">{t.cache_key.slice(0, 12)}</span></span>
        </div>
        {t.status === 'open' && (
          <Notice tone="warn">Waiting for an agent. If it stays here, check in Settings that a background agent may answer tasks, and that it works on the factory's computer: a failed attempt's error is in the factory's log.</Notice>
        )}
        {t.status === 'failed' && (
          <Notice tone="bad">No agent could answer it after {t.attempts} attempts: {t.error}. Retry the database once that's fixed.</Notice>
        )}
        <div><div className="mb-1 text-[11.5px] font-semibold text-muted">What the agent was asked</div><Code className="max-h-[420px] whitespace-pre-wrap">{t.prompt}</Code></div>
        {t.system && (
          <details><summary className="cursor-pointer text-[13px] text-accent">Its standing instructions</summary><Code className="mt-2 max-h-60 whitespace-pre-wrap">{t.system}</Code></details>
        )}
        {t.response_schema && (
          <details><summary className="cursor-pointer text-[13px] text-accent">The answer's shape</summary><Code className="mt-2 whitespace-pre-wrap">{t.response_schema}</Code></details>
        )}
        {answer && <div><div className="mb-1 text-[11.5px] font-semibold text-muted">Answer</div><Code className="max-h-[420px]">{answer}</Code></div>}
        <p className="border-t border-zone pt-3.5 text-xs leading-normal text-muted">Nothing to decide here. The factory tests every answer itself, and what still fails after its last attempt becomes a review for you with the best attempt attached.</p>
      </div>
    </Card>
  );
}
