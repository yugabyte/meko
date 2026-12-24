import { UsagePanel } from './UsagePanel';
import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react';
import {
  REVIEWER_LABELS,
  type DatapackRef,
  type DatapackWithCounts,
  type LocalMekoState,
  type MekoDatapack,
  type MekoStatus,
  type ProjectHome,
  type ProjectSettings,
  type ProjectWithSessions,
  type ReviewerMode,
  type SearchResult,
  type Session,
} from '../../shared/types';
import { excerpt } from '../../shared/excerpt';
import { LOGIN_PLACEHOLDER, expandBranchPrefix } from '../../shared/branches';
import { api, errorMessage } from '../api';
import { useIsMobile, useTouch } from '../hooks/useMedia';
import { navigate } from '../router';
import { cx, shortTime } from '../util';
import { Busy, ConfirmButton, DatapackName, ErrorText, Field, ReviewFields } from './common';
import { useReviewDefaults } from '../reviewdefaults';
import { AddDatapackDialog } from './AddDatapackDialog';
import { MekoLinkDialog } from './MekoLinkDialog';
import { SessionTabs } from './SessionTabs';
import { ShareDialog } from './ShareDialog';
import { TopBar } from './TopBar';

const SOURCE_LABEL: Record<SearchResult['source'], string> = {
  memory: 'memory',
  knowledge_base: 'knowledge',
  conversation: 'conversation',
};

export function ProjectHomeView({
  project,
  order,
  onMove,
  meko,
  mekoConfigured,
  mekoLocal,
  ghLogin,
  onMenu,
  onBack,
  onLearn,
  onError,
  tabs,
}: {
  project: ProjectWithSessions;
  /** Where the project sits in the projects list. */
  order: { index: number; count: number };
  /** Moves the project to this index in the list (the tap equivalent of dragging it in the rail). */
  onMove: (index: number) => void;
  /** The Meko Kode uses, for links to its datapacks' pages. */
  meko: Pick<MekoStatus, 'configured'>;
  /** There's a Meko to use (the one on this computer). */
  mekoConfigured: boolean;
  /** The Meko on this computer (`MekoStatus.local`), for what to do while there's no Meko. */
  mekoLocal: LocalMekoState;
  /** The login gh is signed in as, for `{login}` in the branch prefix. */
  ghLogin: string | null;
  /** Opens the projects drawer (phone layout). */
  onMenu: () => void;
  onBack: () => void;
  /** Opens the New session dialog on Learn the project, offered while the dedicated datapack is empty and no learn session is open on it. */
  onLearn: () => void;
  onError: (m: string) => void;
  /**
   * The session tabs above the home, with its home tab selected: on a desktop while the session
   * screen shows them (the rail doesn't list the sessions, or is hidden); null otherwise.
   */
  tabs: {
    sessions: Session[];
    harnessLogos: boolean;
    onOpenReview: (s: Session) => void;
    onRename: (sessionId: string) => void;
    onNewSession: () => void;
  } | null;
}) {
  const mobile = useIsMobile();
  const [home, setHome] = useState<ProjectHome | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  /**
   * The open dialog: sharing, setting up Meko, adding
   * a dedicated datapack (with why it's asked for), or switching it (from the one shown when Switch
   * was tapped, so a switch made meanwhile in another tab is refused rather than undone).
   */
  const [dialog, setDialog] = useState<{ kind: 'share' | 'key' | 'datapack' | 'switch'; reason?: string; replacing?: DatapackRef; sharing?: DatapackRef } | null>(null);
  const datapacks = home?.datapacks ?? project.datapacks.map((d): DatapackWithCounts => ({ ...d, memoryCount: null, knowledgeCount: null, grant: null, ownerName: null, ownerEmail: null }));
  // Which datapack is dedicated comes from the live project (another tab may have just added one);
  // its counts, grant and owner from the home page's read.
  const dedicatedRef = project.datapacks.find((d) => d.role === 'dedicated') ?? null;
  const dedicated = dedicatedRef
    ? (datapacks.find((d) => d.id === dedicatedRef.id) ?? { ...dedicatedRef, memoryCount: null, knowledgeCount: null, grant: null, ownerName: null, ownerEmail: null })
    : null;
  /**
   * Who can share a datapack, when a contributor or viewer asks (null: the notice isn't shown): its
   * owner, then its maintainers once Meko lists them.
   */
  const [sharers, setSharers] = useState<{ datapack: DatapackWithCounts; people: string[] } | null>(null);
  // Each datapack's row has Share: the dedicated one's shares the project, a shared one's that datapack.
  // A contributor or viewer can't share it: Share says who can instead.
  const share = (d: DatapackWithCounts) => {
    if (!mekoConfigured) {
      setDialog({ kind: 'key', reason: 'A datapack is shared through Meko, so sharing needs Meko.' });
      return;
    }
    if (d.grant && d.grant !== 'owner' && d.grant !== 'maintainer') {
      const person = (name: string | null, email: string | null) => (name && email ? `${name} (${email})` : (name ?? email ?? ''));
      const owner = d.ownerName ?? d.ownerEmail;
      setSharers({ datapack: d, people: owner ? [`its owner, ${person(d.ownerName, d.ownerEmail)}`] : [] });
      // Meko lists the maintainers.
      api
        .datapackPeople(d.id)
        .then((p) => {
          const maintainers = p.members.filter((m) => m.grant === 'maintainer').map((m) => person(m.name || null, m.email || null));
          if (maintainers.length) {
            setSharers((cur) => (cur?.datapack.id === d.id ? { ...cur, people: [...cur.people, `a maintainer: ${maintainers.join(', ')}`] } : cur));
          }
        })
        .catch(() => undefined);
      return;
    }
    setSharers(null);
    setDialog({ kind: 'share', sharing: { id: d.id, name: d.name, role: d.role } });
  };

  const load = useCallback(() => {
    api
      .home(project.id)
      .then((h) => {
        setHome(h);
        setLoadError(null);
      })
      .catch((e) => setLoadError(errorMessage(e)));
  }, [project.id]);

  // Reload when the project changes shape (datapacks, sessions, activity).
  const sessionsKey = project.sessions.map((s) => `${s.id}:${s.status}:${s.stage}`).join(',');
  const dpKey = project.datapacks.map((d) => `${d.id}:${d.role}`).join(',');
  useEffect(load, [load, sessionsKey, dpKey]);

  return (
    <div className="home-view">
      {tabs && (
        <SessionTabs
          sessions={tabs.sessions}
          selectedId={null}
          findingsOpen={false}
          mobile={mobile}
          harnessLogos={tabs.harnessLogos}
          home={{ selected: true, onOpen: () => undefined }}
          onSelect={(s) => navigate({ view: 'project', projectId: project.id, sessionId: s.id })}
          onOpenReview={tabs.onOpenReview}
          onRename={tabs.onRename}
          onNewSession={tabs.onNewSession}
        />
      )}
      {mobile && (
        <TopBar onMenu={onMenu} sub={project.name} title="Project home">
          <button className="btn small" onClick={onBack}>
            Sessions
          </button>
        </TopBar>
      )}
      <header className="home-hd">
        {/* The tabs, when shown, are the way back to a session. */}
        {!mobile && !tabs && (
          <button className="link-btn" onClick={onBack}>
            ← Sessions
          </button>
        )}
        <h1>{project.name}</h1>
        <span className="mono muted small home-repo">
          {project.repoPath} · {project.defaultBranch}
        </span>
      </header>
      {sharers && (
        <div className="banner info home-share-banner" role="status">
          <span className="banner-text">
            You’re a {sharers.datapack.grant} on <span className="mono">{sharers.datapack.name}</span>, so only its owner or a
            maintainer can share {sharers.datapack.role === 'dedicated' ? 'the project' : 'it'}.{' '}
            {sharers.people.length ? `Ask ${sharers.people.join(', or ')}.` : 'Ask its owner or a maintainer to share it.'}
          </span>
          <button className="btn small" onClick={() => setSharers(null)}>
            OK
          </button>
        </div>
      )}
      <div className="home-scroll">
        {mekoConfigured && project.datapacks.length > 0 && <SearchBox projectId={project.id} />}
        {loadError && <p className="error-text">{loadError}</p>}
        <div className="home-grid">
          <section className="box">
            <span className="label">Datapacks</span>
            {datapacks.map(
              (d) => (
                <div className="dp" key={d.id}>
                  <DatapackName className="mono dp-name" id={d.id} name={d.name} meko={meko} />
                  <span className={cx('tag', d.role === 'shared' && 'shared')}>{d.role}</span>
                  <span className="num">
                    {d.memoryCount != null ? `${fmt(d.memoryCount)} mem` : ''}
                    {d.knowledgeCount != null ? ` · ${fmt(d.knowledgeCount)} knowledge` : ''}
                  </span>
                  <button className="link-btn" onClick={() => share(d)} title={d.role === 'dedicated' ? `Share ${project.name}` : `Share ${d.name}`}>
                    Share
                  </button>
                  {d.role === 'shared' ? (
                    <ConfirmButton
                      className="link-btn"
                      label="Detach"
                      confirmLabel="Detach"
                      danger
                      onConfirm={async () => {
                        try {
                          await api.detachDatapack(project.id, d.id);
                          load();
                        } catch (e) {
                          onError(errorMessage(e));
                        }
                      }}
                    />
                  ) : mekoConfigured ? (
                    <button className="link-btn" onClick={() => setDialog({ kind: 'switch', replacing: { id: d.id, name: d.name, role: d.role } })}>
                      Switch
                    </button>
                  ) : (
                    <span />
                  )}
                </div>
              ),
            )}
            {!dedicated && (
              <div className="dp-none">
                <span className="muted">No dedicated datapack.</span>
                {mekoConfigured ? (
                  <button className="btn small" onClick={() => setDialog({ kind: 'datapack' })}>
                    Add a dedicated datapack
                  </button>
                ) : (
                  <button className="btn small" onClick={() => setDialog({ kind: 'key' })}>
                    Set up Meko
                  </button>
                )}
              </div>
            )}
            {mekoConfigured && dedicated && home?.learnOffered && (
              <div className="dp-none">
                <span className="muted">{dedicated.memoryCount === 0 && dedicated.knowledgeCount === 0 ? 'This datapack is empty.' : "Meko hasn't learned this project yet."}</span>
                <button className="btn small" id="home-learn" onClick={onLearn}>
                  Learn the project
                </button>
              </div>
            )}
            {mekoConfigured && <AttachDatapack
              attached={new Set(project.datapacks.map((d) => d.id))}
              onAttach={async (d) => {
                try {
                  await api.attachDatapack(project.id, { id: d.id, name: d.name });
                  load();
                } catch (e) {
                  onError(errorMessage(e));
                }
              }}
            />}
          </section>
          <section className="box">
            <span className="label">Recent activity</span>
            {!home && !loadError && <p className="muted"><Busy label="Loading" /></p>}
            {home && home.activity.length === 0 && <p className="muted">Nothing yet. Start a session to get going.</p>}
            {home && home.activity.length > 0 && (
              <div className="act-list" tabIndex={0} aria-label="Recent activity">
                {home.activity.map((a, i) => (
                  <div className="act" key={i}>
                    <time>{shortTime(a.at)}</time>
                    <span>
                      {a.sessionId && a.sessionName ? (
                        <button
                          className="link-btn inline"
                          onClick={() => navigate({ view: 'project', projectId: project.id, sessionId: a.sessionId })}
                        >
                          {a.sessionName}
                        </button>
                      ) : null}
                      {a.sessionName ? ': ' : ''}
                      {a.text}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </section>
        </div>
        {home && <UsagePanel projectId={project.id} usage={home.usage} mekoOn={mekoConfigured && project.datapacks.length > 0} gaps={home.mekoGaps} />}
        <ProjectSettingsForm project={project} order={order} onMove={onMove} ghLogin={ghLogin} onError={onError} />
      </div>
      {dialog?.kind === 'share' && dialog.sharing && (
        <ShareDialog
          projectId={project.id}
          projectName={dialog.sharing.role === 'dedicated' ? project.name : dialog.sharing.name}
          datapack={dialog.sharing}
          onClose={() => setDialog(null)}
        />
      )}
      {dialog?.kind === 'key' && <MekoLinkDialog reason={dialog.reason} local={mekoLocal} onClose={() => setDialog(null)} />}
      {dialog?.kind === 'datapack' && (
        <AddDatapackDialog project={project} reason={dialog.reason} onClose={() => setDialog(null)} onAdded={() => load()} />
      )}
      {dialog?.kind === 'switch' && dialog.replacing && (
        <AddDatapackDialog
          project={project}
          replacing={dialog.replacing}
          sessions={project.sessions}
          onClose={() => setDialog(null)}
          onAdded={() => load()}
        />
      )}
    </div>
  );
}

function fmt(n: number): string {
  return n >= 1000 ? `${(n / 1000).toFixed(1).replace(/\.0$/, '')}k` : String(n);
}

/** How much of a result shows until it's opened, in characters: a knowledge-base one can be a file's text. */
const RESULT_CHARS = 500;

function Result({ result, query }: { result: SearchResult; query: string }) {
  const [open, setOpen] = useState(false);
  const long = result.text.length > RESULT_CHARS;
  return (
    <div className="result">
      <div className="result-meta">
        <span className="tag shared">{SOURCE_LABEL[result.source]}</span>
        {result.datapackName && <span className="mono muted small">{result.datapackName}</span>}
      </div>
      <p>{long && !open ? excerpt(result.text, query, RESULT_CHARS) : result.text}</p>
      {long && (
        <button className="link-btn" aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? 'Show less' : 'Show more'}
        </button>
      )}
    </div>
  );
}

function SearchBox({ projectId }: { projectId: string }) {
  const [q, setQ] = useState('');
  const [found, setFound] = useState<{ query: string; results: SearchResult[] } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const run = async (e: FormEvent) => {
    e.preventDefault();
    if (!q.trim()) return;
    setBusy(true);
    setError(null);
    try {
      const query = q.trim();
      setFound({ query, results: await api.search(projectId, query) });
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="search-block">
      <form className="filter-row" onSubmit={run}>
        <input
          id="home-search"
          className="input"
          placeholder="Search this project’s memory and knowledge…"
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
        <button className="btn" disabled={busy || !q.trim()}>
          {busy ? <Busy label="Searching" /> : 'Search'}
        </button>
      </form>
      <ErrorText error={error} />
      {found && (
        <div className="results">
          {found.results.length === 0 && <p className="muted">No matches in this project’s datapacks.</p>}
          {found.results.map((r, i) => <Result key={`${found.query}:${i}`} result={r} query={found.query} />)}
        </div>
      )}
    </div>
  );
}

function AttachDatapack({
  attached,
  onAttach,
}: {
  attached: Set<string>;
  onAttach: (d: MekoDatapack) => Promise<void>;
}) {
  // On touch, the keyboard comes up only when a field is tapped.
  const touch = useTouch();
  const [open, setOpen] = useState(false);
  const [all, setAll] = useState<MekoDatapack[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [filter, setFilter] = useState('');

  useEffect(() => {
    if (!open || all) return;
    api
      .datapacks()
      .then(setAll)
      .catch((e) => setError(errorMessage(e)));
  }, [open, all]);

  const shown = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return (all ?? []).filter((d) => !attached.has(d.id) && (!q || d.name.toLowerCase().includes(q))).slice(0, 100);
  }, [all, attached, filter]);

  if (!open) {
    return (
      <button className="link-btn" onClick={() => setOpen(true)}>
        + Attach datapack
      </button>
    );
  }
  return (
    <div className="dp-picker">
      <div className="filter-row">
        <input
          id="attach-filter"
          className="input"
          placeholder="Search your datapacks…"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          autoFocus={!touch}
        />
        <button className="btn ghost" onClick={() => setOpen(false)}>
          Done
        </button>
      </div>
      <div className="dp-list">
        {error && <p className="error-text pad">{error}</p>}
        {!all && !error && <p className="muted pad">
                <Busy label="Loading datapacks" />
              </p>}
        {all && shown.length === 0 && <p className="muted pad">No other datapacks match.</p>}
        {shown.map((d) => (
          <button key={d.id} className="dp-row" onClick={() => onAttach(d)}>
            <span className="mono">{d.name}</span>
            <span className="link-btn">Attach</span>
          </button>
        ))}
      </div>
    </div>
  );
}

/** Under the branch prefix, while it holds {login}: what new branches start with. */
function branchPrefixHint(prefix: string, login: string | null): string | null {
  return prefix.includes(LOGIN_PLACEHOLDER) ? `New branches start with ${expandBranchPrefix(prefix, login)}` : null;
}

function ProjectSettingsForm({
  project,
  order,
  onMove,
  ghLogin,
  onError,
}: {
  project: ProjectWithSessions;
  order: { index: number; count: number };
  onMove: (index: number) => void;
  ghLogin: string | null;
  onError: (m: string) => void;
}) {
  const [name, setName] = useState(project.name);
  const [s, setS] = useState<ProjectSettings>(project.settings);
  // What the review settings' "Default" stands for: the global ones.
  const reviewDefaults = useReviewDefaults();
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  // Every state push brings a new settings object; reset the form only when the saved values change.
  const savedKey = JSON.stringify([project.name, project.settings]);
  useEffect(() => {
    const [n, ps] = JSON.parse(savedKey) as [string, ProjectSettings];
    setName(n);
    setS(ps);
  }, [project.id, savedKey]);

  const dirty = name !== project.name || JSON.stringify(s) !== JSON.stringify(project.settings);
  const set = <K extends keyof ProjectSettings>(k: K, v: ProjectSettings[K]) => setS((x) => ({ ...x, [k]: v }));

  const save = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      await api.updateProject(project.id, { name: name.trim(), settings: s });
      setSaved(true);
      setTimeout(() => setSaved(false), 2500);
    } catch (err) {
      onError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="box settings-box">
      <span className="label">Project settings</span>
      <form className="settings-grid" onSubmit={save}>
        <Field label="Name">
          <input id="ps-name" className="input" value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        <Field
          label="Branch prefix"
          hint={branchPrefixHint(s.branchPrefix, ghLogin)}
          info={{ for: 'ps-prefix', text: `${LOGIN_PLACEHOLDER} is your GitHub login${ghLogin ? '' : ', once gh is signed in'}.` }}
        >
          <input
            id="ps-prefix"
            className="input mono"
            value={s.branchPrefix}
            onChange={(e) => set('branchPrefix', e.target.value)}
          />
        </Field>
        <Field
          label="Reviewer"
          info={{
            for: 'ps-reviewer',
            text:
              'Whose reviews go straight to Kode. Other reviews wait for you to send or dismiss them; your own always go.',
          }}
        >
          <select
            id="ps-reviewer"
            className="input"
            value={s.reviewer}
            onChange={(e) => set('reviewer', e.target.value as ReviewerMode)}
          >
            {(Object.keys(REVIEWER_LABELS) as ReviewerMode[]).map((m) => (
              <option key={m} value={m}>{REVIEWER_LABELS[m]}</option>
            ))}
          </select>
        </Field>
        <Field label="Merge method">
          <select
            id="ps-merge"
            className="input"
            value={s.mergeMethod}
            onChange={(e) => set('mergeMethod', e.target.value as ProjectSettings['mergeMethod'])}
          >
            <option value="repo-default">Repo default</option>
            <option value="squash">Squash</option>
            <option value="merge">Merge commit</option>
            <option value="rebase">Rebase</option>
          </select>
        </Field>
        <ReviewFields
          id="ps-review"
          scoped
          inherited={reviewDefaults}
          value={s.codeReview ?? {}}
          onChange={(v) => set('codeReview', v)}
        />
        <div className="checks">
          <label className="check">
            <input
              id="ps-auto"
              type="checkbox"
              checked={s.autoContinue}
              onChange={(e) => set('autoContinue', e.target.checked)}
            />
            <span>Continue interrupted turns after a restart</span>
          </label>
          <label className="check">
            <input id="ps-notify" type="checkbox" checked={s.notify} onChange={(e) => set('notify', e.target.checked)} />
            <span>Browser notifications</span>
          </label>
        </div>
        {order.count > 1 && (
          <div className="settings-actions">
            <span className="muted small">Place in the projects list</span>
            <button type="button" className="btn small" disabled={order.index <= 0} onClick={() => onMove(order.index - 1)}>
              Move up
            </button>
            <button
              type="button"
              className="btn small"
              disabled={order.index < 0 || order.index >= order.count - 1}
              onClick={() => onMove(order.index + 1)}
            >
              Move down
            </button>
          </div>
        )}
        <div className="settings-actions">
          <button className="btn primary" disabled={!dirty || busy || !name.trim()}>
            {busy ? <Busy label="Saving" /> : 'Save'}
          </button>
          {saved && <span className="muted small">Saved</span>}
          <span className="sp" />
          <ConfirmButton
            label="Close project"
            confirmLabel="Close project"
            prompt={`Stops its sessions and removes their worktrees, except ones with uncommitted changes. ${
              project.datapacks.some((d) => d.role === 'dedicated')
                ? 'Your repo, branches and datapacks stay, and opening its datapack again brings the project back.'
                : 'Your repo and branches stay.'
            }`}
            danger
            onConfirm={async () => {
              try {
                await api.closeProject(project.id);
                navigate({ view: 'root' });
              } catch (err) {
                onError(errorMessage(err));
              }
            }}
          />
        </div>
      </form>
    </section>
  );
}
