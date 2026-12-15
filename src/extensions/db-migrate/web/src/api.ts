// The factory API client. URLs are relative ("api/…"), so the page works at the factory's own
// address and behind Meko at /ext/db-migrate/. Everything the UI does is a person's action.
import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react';

// skipped: a stage that never runs for this database (migrate and verify of one read from schema files).
export type Pip = 'done' | 'running' | 'waiting' | 'failed' | 'todo' | 'skipped';

export interface Migration {
  id: string; project: string; fleet: string; name: string; source_db: string; origin: 'live' | 'export';
  // finished: nothing left to do. Verified, or read from schema files and applied ("schema applied").
  status: string; finished: boolean; class: string; hit_rate: number; released: boolean; target_db?: string;
  target?: { cluster: string; address?: string; deleted?: boolean; cores?: number }; waiting_for?: string;
  // What waiting_for is about: link (Meko isn't linked to Meko Cloud), cores (the account's
  // Postgres cores are in use) or target (anything else about the target).
  waits_for?: 'link' | 'cores' | 'target';
  stage_detail?: string; last_error?: string; pips: Pip[]; open_reviews: number; open_tasks: number;
  verify?: { tables: number; mismatched: number }; updated_at: string;
}

export interface Review {
  id: number; migration_id: string; object: string; signature: string; kind: string; status: string;
  proposal: Record<string, any>; created_at: string;
  object_kind?: string; // procedure, function, view, trigger; "" for a construct or a schema problem
  confidence?: string; // high, medium, low; "" when nobody said
}

export interface Task {
  id: number; kind: string; cache_key: string; migration_id: string; stage: string; object: string; signature: string;
  purpose: string; model: string; system: string; prompt: string; response_schema: string; status: string;
  lease_owner?: string; answer?: string; answered_by?: string; answered_identity?: string; created_at: string; answered_at?: string;
  error?: string; attempts?: number; // a failed task: why, and after how many tries
}

// The factory's status. With ?project= it also has that project's answerers, policy versions and
// the orchestrator's budgets. No projects (projects === 0) is the first run.
export interface Status {
  projects: number; error?: string; run_label: string; statuses: Record<string, number>; open_tasks: number; open_reviews: number;
  open_gaps: number; answerers?: string[]; policy_version?: number; fleet_version?: number; actor: string;
  orchestrator: { worker_slots: number; slots_used: number; assessing: number; assessment_slots?: number; active: Record<string, string>;
    amp_core_cap: number; amp_cores_used: number; policy_version: number; stop_after?: string; hard_start_when: string;
    per_class_slots: Record<string, number>; reserve_for_hard: number };
  target?: TargetStatus;
}

export interface ProjectSummary {
  name: string; dialect: string; meko_project_id?: string; folders?: Record<string, string>; created_at: string; created_by: string;
  fleets: number; databases: number; statuses: Record<string, number>; finished: number; open_reviews: number; open_gaps: number; open_tasks: number;
  held: number; last_active?: string;
}

export interface FleetView {
  name: string; project: string; migrations: number; classes: Record<string, number>; statuses: Record<string, number>;
  finished: number; held: number; hard_ready: boolean; easy_medium_left: number; hit_rate: number; rules: number; private: number; promoted: number;
  pack: string; pack_id: string; override_v: number; open_reviews: number;
  // The target clusters the fleet's databases are in: one for the fleet, plus the cluster of each
  // database tested before clusters were per fleet.
  clusters?: FleetCluster[];
}
export interface FleetCluster { name: string; cores?: number; databases: string[] }

/** Sample is a sample database that ships with the factory, as GET api/samples gives it. */
export interface Sample {
  name: string; dir: string; default: boolean; objects: string;
  holds: { source_database: string; total_rows: number; total_mb: number; has_stats: boolean };
}

/** dialectName is a project's source engine as people call it. */
export function dialectName(d: string) {
  return d === 'sqlserver' || !d ? 'SQL Server' : d;
}

export interface Pack { folder: string; name: string; id: string; fleet?: string; holds: string }

// A source connection saved in a project; url has its password masked.
export interface SavedConnection { name: string; kind: string; url: string }

export interface ProjectDetail extends ProjectSummary {
  policy_version: number; fleet_list: FleetView[]; packs: Pack[]; connections: SavedConnection[]; global_rules: number;
}

// Where migrations go (Meko Cloud's Postgres) and what stands between them and it. Unlinked,
// databases are still assessed, planned and translated: waiting_link counts the ones waiting at
// test. local_packs are the project's datapacks still on this computer once Meko is linked.
export interface TargetStatus {
  name: string; linked: boolean; waiting_link: number; ready: boolean; problem?: string; needs_link?: boolean; tier?: string;
  cores_used: number; cores_max?: number; capped: boolean; waiting: number;
  local_packs?: { name: string; id: string }[];
}

export interface Connection { host: string; port: string; database: string; user: string; password: string; url: string }

export interface FactoryEvent { id: number; at: string; kind: string; migration_id?: string; message: string }

export class ApiError extends Error {}

async function send<T>(path: string, init: RequestInit): Promise<T> {
  const res = await fetch('api/' + path, init);
  const text = await res.text();
  let data: any = null;
  let json = true;
  try { data = text ? JSON.parse(text) : null; } catch { json = false; /* not JSON: an error page */ }
  if (!res.ok) {
    // The factory answers { error: "…" }; Meko, in front of it, its own refusals as { error: { code, message } }.
    const e = data?.error;
    const msg = typeof e === 'string' ? e : typeof e?.message === 'string' ? e.message : '';
    throw new ApiError(msg || res.statusText || `The factory answered ${res.status}`);
  }
  // A page in place of JSON: the request reached something other than the factory's API.
  if (!json) throw new ApiError(`The factory didn't answer api/${path}`);
  return data as T;
}

/** api GETs path, or POSTs body to it when there is one. */
export function api<T = any>(path: string, body?: unknown): Promise<T> {
  return send<T>(path, body === undefined ? {} : {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  });
}

/** del sends a DELETE. */
export function del<T = any>(path: string): Promise<T> {
  return send<T>(path, { method: 'DELETE' });
}

/** q encodes a value for a query string. */
export const q = encodeURIComponent;

// ---- live updates: one EventSource for the page; a version number that bumps on every event ----

let version = 0;
const listeners = new Set<() => void>();
const recent: FactoryEvent[] = [];
let source: EventSource | null = null;
let connected = false;

let retryIn = 1000; // the wait before reopening a closed stream: 1 s, doubling to 30 s

function ensureSource() {
  if (source) return;
  const es = new EventSource('api/events');
  source = es;
  es.onopen = () => { connected = true; retryIn = 1000; bump(); };
  es.onerror = () => {
    connected = false;
    // The browser retries by itself unless the stream is CLOSED (a 502 while the factory restarts,
    // say): then open a new one, after a wait that grows.
    if (es.readyState === EventSource.CLOSED && source === es) {
      source = null;
      setTimeout(ensureSource, retryIn);
      retryIn = Math.min(retryIn * 2, 30000);
    }
    bump();
  };
  es.onmessage = (m) => {
    try {
      const ev = JSON.parse(m.data) as FactoryEvent;
      recent.unshift(ev);
      recent.splice(50);
    } catch { /* a ping */ }
    bump();
  };
}
function bump() { version++; listeners.forEach((l) => l()); }
/** refresh makes every useData fetch again: for after an action whose result other parts of the page show. */
export function refresh() { bump(); }
function subscribe(l: () => void) { ensureSource(); listeners.add(l); return () => { listeners.delete(l); }; }

/** useLive returns a number that changes whenever the factory reports an event. */
export function useLive(): number {
  return useSyncExternalStore(subscribe, () => version);
}
export function liveEvents(): FactoryEvent[] { return recent; }
export function isConnected(): boolean { return connected; }

/** useData fetches path, again on every factory event (throttled), and on demand (reload). What it
 *  returns is always the answer for this path: after the path changes, nothing until the new one arrives. */
export function useData<T>(path: string | null): { data: T | undefined; error?: string; reload: () => void } {
  const live = useLive();
  const [state, setState] = useState<{ path: string | null; data?: T; error?: string }>({ path });
  const [n, setN] = useState(0);
  const reload = useCallback(() => setN((x) => x + 1), []);
  // tick follows live at most every 250 ms, so a burst of events fetches at its start and its end,
  // not once per event. It starts at live: mounting fetches once.
  const [tick, setTick] = useState(live);
  const last = useRef(0);
  useEffect(() => {
    if (live === tick) return;
    const wait = last.current + 250 - Date.now();
    if (wait <= 0) { last.current = Date.now(); setTick(live); return; }
    const t = setTimeout(() => { last.current = Date.now(); setTick(live); }, wait);
    return () => clearTimeout(t);
  }, [live, tick]);
  useEffect(() => {
    if (!path) return;
    let stop = false;
    api<T>(path).then(
      (data) => { if (!stop) setState({ path, data }); },
      (e) => { if (!stop) setState((s) => ({ path, data: s.path === path ? s.data : undefined, error: String(e.message ?? e) })); },
    );
    return () => { stop = true; };
  }, [path, tick, n]);
  if (state.path !== path) return { data: undefined, reload };
  return { data: state.data, error: state.error, reload };
}

// ---- routing: hash routes (#/p/acme-erp/reviews/12) so the page works under any prefix ----

export function useRoute(): string[] {
  const get = () => window.location.hash.replace(/^#\/?/, '');
  const [h, setH] = useState(get());
  useEffect(() => {
    const on = () => setH(get());
    window.addEventListener('hashchange', on);
    return () => window.removeEventListener('hashchange', on);
  }, []);
  return h.split('/').filter(Boolean).map((part) => {
    try { return decodeURIComponent(part); } catch { return part; }
  });
}

/** href is the link to a route: href('p', 'acme-erp', 'fleets') is "#/p/acme-erp/fleets". */
export function href(...parts: string[]): string {
  return '#/' + parts.map(encodeURIComponent).join('/');
}

export function go(...parts: string[]) {
  window.location.hash = href(...parts);
}

// splitId splits a migration id ("fleet/name") at its first slash: a name may have one.
function splitId(migrationId: string): [string, string] {
  const i = migrationId.indexOf('/');
  return [migrationId.slice(0, i), migrationId.slice(i + 1)];
}

/** dbHref links to one database's page from its migration id ("fleet/name"). */
export function dbHref(project: string, migrationId: string): string {
  return href('p', project, 'm', ...splitId(migrationId));
}

/** migPath is a migration's part of an API path ("fleet/name"), each half escaped: a name may hold
 *  #, ? or a space. It takes the migration, or its id. */
export function migPath(m: string | { fleet: string; name: string }): string {
  const [fleet, name] = typeof m === 'string' ? splitId(m) : [m.fleet, m.name];
  return `${encodeURIComponent(fleet)}/${encodeURIComponent(name)}`;
}
