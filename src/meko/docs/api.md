# Meko backend: MCP and REST

Agents (Claude Code, Kode, and the CLI's tool commands) reach Meko over MCP at `/mcp`, and the web
UI ([web-ui.md](web-ui.md)) over `/api/v1`, on Meko's one port (`[server] port`, 7777;
[web.md](web.md)), with Meko Cloud's tool names, arguments, paths and reply shapes, written here
from scratch. Both call the service layer in `internal/memory`
([context-engine.md](context-engine.md)); the knowledge-file tools and routes are designed in
[knowledge.md](knowledge.md) and listed here beside the others.

## Auth

Every request comes to the one port, and its credential depends on what it carries, never on how
it came in (`authorize` in `internal/server/server.go`):

- **A token** (`Authorization: Bearer`): the admin token or the client token. A wrong one is a 401
  (with `auth = "none"`, it's let in as nothing, below), and never a browser's way in. Tokens are
  taken only from this computer (a loopback peer), over plain HTTP or, with remote access, TLS;
  from anywhere else, a 401.
- **A browser** (no token, [web.md](web.md)): `local`, a request from this computer over plain
  HTTP (`LocalAccess`), with no login, or `remote`, over TLS with remote access, any request
  another site's page didn't send (`SameSite`); with `[web] signin = "cloud"` it also needs a valid
  `__Host-meko_session` cookie, from signing in through Meko Cloud, and without one gets 401
  `SIGNIN_REQUIRED`. While the web UI is off (`meko ui stop`) no browser gets in.
- **Nothing**, with `[server] auth = "none"`, from this computer, and never a browser's request
  (one with `Sec-Fetch-Site` or a proxy's headers): a browser gets in only by the browsers' rules,
  and not at all while the web UI is off.

| Route | Admin token | Client token | A browser (`local`, `remote`) | Nothing |
|---|---|---|---|---|
| `/healthz` | yes | yes | yes | yes |
| `/api/v1/status`, `/api/v1/version`, `POST /api/v1/web/reload` (`meko ui start` and `stop`: Meko reads `[web] enabled` again, and lets browsers in or keeps them out) | yes | 403 | 401 | 401 |
| `/api/v1/server` (the web UI's status page: `/api/v1/status`'s reply) | yes | yes | yes | 401, or yes with `auth = "none"` |
| `GET /api/v1/agents` ([Agents](#agents)) | yes | yes | yes | 401, or yes with `auth = "none"` |
| `POST /api/v1/agents/<name>/connect`, `/disconnect` | yes | 403 | yes | 401, or 403 with `auth = "none"` |
| The owner's routes: `/api/v1/extensions…`, `/api/v1/update…` ([web.md](web.md)), `/api/v1/settings/meko-cloud…` ([cloud.md](cloud.md)) | yes | 403 | yes | 401, or 403 with `auth = "none"` |
| `/ext/<name>/*` (an extension's web UI) | a browser's rules, whatever token it carries | | yes | 401; 404 while the web UI is off |
| `GET /api/v1/auth/status`, the web UI's files (`/` and every GET no other route takes), and with Meko Cloud sign-in `POST /api/v1/auth/signin/start` and `/finish` (over TLS, at Meko's own address) | yes | yes | yes | yes; the files are a 404 while the web UI is off |
| `POST /api/v1/auth/signout` (with Meko Cloud sign-in) | yes | 403 | yes | 401, or 403 with `auth = "none"` |
| Every other route (`/mcp`, the data routes) | yes | yes | yes | 401, or yes with `auth = "none"` |
| The knowledge-file links, `/api/v1/knowledge-uploads/<ticket>` and `/api/v1/knowledge-downloads/<ticket>` | yes | yes | yes | yes: the ticket is the credential |

The browsers' own routes:

| Route | Credential | What |
|---|---|---|
| `GET /api/v1/auth/status` | none | `{access, signin, local_access, signed_in, setup_required, reset, username, totp_enabled}`: `signin` is `cloud` when remote access has browsers on other computers sign in through Meko Cloud, else `none`; `signed_in` is whether this request is let in as a browser; the last four are always `false` or `null`, kept for pages that read them (Kode's) |
| `POST /api/v1/auth/signin/start` | none (only with `[web] signin = "cloud"` and remote access; else 404) | `{next}` → `{url}`: Meko Cloud's sign-in page to send the browser to, which sends it back to the web UI's `/signin/callback` ([cloud.md](cloud.md#signing-in-to-remote-access-through-meko-cloud)). `next` is a path on this server, else `/`. Sets `__Host-meko_signin` (HttpOnly, Secure, SameSite=Lax, 10 minutes): a nonce `finish` needs from the same browser. 400 `SIGNIN_NOT_NEEDED` over plain HTTP (this computer), 400 `WRONG_ADDRESS` when the request's Host isn't Meko's address (`[web] name` or the FQDN, and the port), 409 `CLOUD_NOT_LINKED`, 409 `CLOUD_NO_WEB_URL`. It doesn't ask Meko Cloud: one from before sign-in has no page to send the browser to, and the browser stops at its not-found page |
| `POST /api/v1/auth/signin/finish` | none (as start) | `{code, state}`, with the `__Host-meko_signin` cookie `start` set in this browser, → `{next}`, with `Set-Cookie: __Host-meko_session` (HttpOnly, Secure, SameSite=Lax, 7 days) when the person who signed in owns the linked Meko Cloud account. 403 `NOT_THE_OWNER` when they don't; 400 `SIGNIN_EXPIRED` for a state that's unknown, used or older than 10 minutes, a nonce cookie missing or another browser's, a Meko Cloud link changed since `start`, or a code Meko Cloud refused; 400 `SIGNIN_NOT_NEEDED` and `WRONG_ADDRESS` as `start`, before anything is used up; 409 `CLOUD_SIGNIN_UNSUPPORTED` when the exchange route is missing; Meko Cloud's other failures as on its other routes (502 `CLOUD_UNREACHABLE`, `CLOUD_KEY_REFUSED`, `CLOUD_CALL_FAILED`). The sign-in is used up whatever the answer |
| `POST /api/v1/auth/signout` | a browser | Ends this browser's session and clears its cookie: `{signed_out: true}` |
| `GET /api/v1/extensions` | the owner | `[{name, title, description, installed, web_ui, path, available, job?}]`: every extension Meko knows, sorted by name. `installed` is registered in `extensions.json`; `path` is `/ext/<name>/` while it's served, else `""`; `available` is whether it accepts a connection on its socket (it's running; a socket file left by one that died doesn't count); `job` is the last action the Extensions page ran on it since the server started, `{action, state, started_at, finished_at?, error?, output}`, `state` `running`, `done` or `failed`, `output` its last 16 KiB with the client token blanked; a failed `install` or `start` of one that is now installed and running is left out, since something else (such as `meko extension install` in a terminal) has done it since |
| `POST /api/v1/extensions/<name>/<action>` | the owner | `install`, `start` or `stop`, run in the background as the extension's job: 202 with its row. An install or a start of one with a web UI is done once it answers on its socket (30 s at most). 404 `NOT_FOUND` (not a known extension or action), 409 `CONFLICT` (start or stop on one that isn't installed, or a job running for it) |
| `/ext/<name>/*` | a browser | The extension's web UI ([web.md](web.md)) |
| The web UI's files: `/` and every GET no other route takes | none | Static |

The owner is a browser or the admin token; a client token, or nothing with `auth = "none"`, gets
403 there.

- **The admin token** is the CLI's ([design.md](design.md#auth)): new at each start, in `run/admin.token`.
- **The client token** is what MCP and REST clients send as `Authorization: Bearer <token>`:
  32 random bytes, hex, in `client.token` (0600) at the data folder's root. `serve` (or
  `meko token`, if it runs first) makes it once, and it's kept across restarts, because Claude
  Code's MCP config and Kode store it once. It lives outside `run/`, which `serve` clears at
  each start. Making it is atomic (a hard link of a complete temp file), so two processes making it
  at once agree on one token. A token file other users have any access to, that another user
  owns, that isn't a regular file, or that holds no token is refused. Delete the file and restart
  to replace it; every client then needs the new one. While the server runs, `meko token` only
  reads the file, and says to restart when it's gone: the server keeps the token it loaded.
- `meko token` prints it, whether or not the server runs.
- **`[server] auth = "none"`** (or `MEKO_AUTH=none`) lets `/mcp` and the data routes take requests
  with no credential; any `Authorization` header is then ignored unless it's the client or admin
  token. The default is `"token"`. An unknown value is refused at start, so a typo never turns auth
  off. Everything else stays: status and version still need the admin token, only requests from
  this computer get in that way, and the Host and Origin checks still apply. Browsers are let in
  by their own rules either way. Each start logs a warning,
  and `meko status` warns of it (`--verbose` shows `Auth: none` with what it means).
- The credential a request got in with (`admin`, `client`, `none`, `remote` or `local`) is recorded
  with each call, never the token. `knowledgebase_upload_file`, which reads a path as Meko's user,
  takes only `admin` or `client`. A 401 that asks for a token says `WWW-Authenticate: Bearer`; a
  browser's refusal doesn't.
- Per-client API keys aren't built yet: every client shares the client token.
- **The knowledge-file links** take no token, as S3's presigned URLs need none: a
  browser form post, a new download tab and an agent posting to an upload link can't send one.
  Their ticket is 256 random bits, kept in memory for 5 minutes and good once; an upload's is
  bound to its datapack, key, exact size and SHA-256. The Host and Origin checks still apply. The access log
  records them like any request; the call log holds MCP calls only.

## The call log

`call_log` (`0004_call_log.sql`) gets one row per MCP tool call, which metrics, usage and the
web UI's decision trace are computed from. Each row records:

- the time, tool, datapack, agent, conversation id and credential;
- whether it worked (with its error code) and how long it took;
- the result counts per source (memory, knowledge base, conversation);
- the results by match quality, as Meko Cloud bands them: 0.75 and up, 0.5 and up, below, by cosine
  similarity (a memory's `raw_similarity_score`, else its `score`; 1 − `distance` for the others),
  counted when the call is recorded;
- `context_search`'s token estimate (sent, saved, and the baseline it was measured against, `tokens_if_raw`,
  from `0009_call_log_baseline.sql`; 0 on older rows), and input and output token counts, which no
  tool writes (0 on new rows);
- its steps as JSON (`[{step, ms, n, ids}]`), enough for the web UI to show timings. A memory search's step also lists the ids of the memories it returned (`ids`), so a turn's trace can show what the agent saw; calls recorded before that have none;
- where it ran (`location`, `0010_call_log_location.sql`): `''` for this Meko, `cloud` for a call
  `/mcp` sent on to the linked Meko Cloud ([cloud.md](cloud.md#mcp-while-linked)), which has no
  counts or steps. Metrics, usage, a conversation's trace and the usage stats read only this Meko's
  rows (`store.Calls`); `store.CloudCalls` reads the others.

It never holds arguments, text or tokens. It has no foreign key to datapacks, so a deleted
datapack's history stays until it's pruned. `serve` prunes rows older than 90 days at start and
then daily (`memory.RunCallPruner`). The rows don't count toward the storage limit
([design.md](design.md#the-storage-limit)).

Each row also says which client sent the call (`client`, `0013_call_contents.sql`): `kode` for a
call that came with `X-Meko-Client: kode` (Kode's own, [below](#kodes-calls); `agentk`, which releases
from before Meko called it Kode send, counts as `kode`, and `0015_kode_client.sql` renamed the rows
kept before), else `''`. It's
a name only, so the Calls page can tell Kode's calls from the agent's in the same session, which
share an agent id.

### Call contents

While Settings' **Keep call contents** is on (the `call_contents.keep` setting, off by default),
each call's arguments, as sent, and its reply's text, an error's too, are kept beside its row in
`call_contents` (`0013_call_contents.sql`), for this Meko's calls and the ones sent on to Meko Cloud
alike, so the Calls page can show what an agent asked and what it was told. They're kept apart from
`call_log` so the call log itself still holds no text, and because they hold memory, query and turn
text:

- they're kept for 7 days (`memory.CallContentsRetention`; the call stays for its 90), pruned with
  the call log, and go with their call;
- each side is cut at 1 MB (`cut` says so), and an argument named `*_base64` (a file's or an
  artifact's bytes) is kept as its size, `<N bytes>`;
- only the owner turns them on or off or clears them; turning them off keeps what's kept until it
  expires or is cleared;
- they're never exported (a datapack's `call_log.jsonl` has the rows only) or sent in usage stats.

### Context efficiency and quality

Measured as Meko Cloud measures them, over the `context_search` calls that sent something (90 days):

- **Sent:** 1,000 tokens per 1,000 characters of a knowledge-base result (or part of them), 200 a
  memory, and 1,000 when past conversations matched.
- **Baseline:** the datapack's whole knowledge base, 1,000 tokens a chunk (promoted memories'
  chunks included), or 10,000 when it has no knowledge-base chunks: what an agent would be sent
  without search. A call recorded without a baseline counts 10,000, its saving measured against it.
- **Saved:** baseline − sent, never below 0. Efficiency is total saved ÷ total baseline, with the
  per-search averages beside it.
- **Quality:** the share of those searches' results that are high or mid (0.5 and up).

For example, with 14 knowledge-base chunks the baseline is 14,000 tokens. A search returning one short
file and 3 memories sends 1,000 + 3 × 200 = 1,600 and saves 12,400; one returning 2 memories sends 400 and
saves 13,600. Together: 26,000 saved of 28,000, **93% saved**, ~1.0K sent vs ~14.0K baseline a search.
Context size, the first tile, counts what the datapack holds with the same weights: 1,000 tokens a
knowledge-base chunk (promoted memories' included) and 200 a memory, so it reads against efficiency,
and a conversation turn by its length, about 4 bytes a token, since turns run from "yes" to a pasted
log. `datapack_metrics` gives the same three numbers to an agent.

## Context Gaps

The searches Meko answered poorly, grouped by question, so someone can see what Meko is missing and
teach it: the web UI's **Context Gaps** tab ([web-ui.md](web-ui.md)), and Kode's project home and
learn step. No model judges a reply; the rules flag only what the scores can show
(`internal/memory/questions.go`).

**What's recorded.** After `context_search`, `memory_search` or `knowledgebase_search` succeeds on
this Meko's `/mcp` (or through `mcp.Call`, as REST's search route runs it), Meko judges its reply
(`memory.Answer.Quality`):

- `empty`, *found nothing*: no item in any bucket.
- `weak`, *nothing relevant*: no knowledge-base result, no conversation hit, and only memories, each
  with a `score` below 0.75 (`memory.WeakMemoryScore`). Chunks and conversation hits pass their own
  distance cutoffs, so one that comes back is a real hit. The memory bucket has none, and a score
  far below the bar is noise, while a high one doesn't prove the memory was what was needed: on one
  datapack ten off-topic near-duplicates scored 0.74 to 0.76 while the relevant memory scored 0.77.
  A memory with no score counts as relevant. `knowledgebase_search` returns its best files however
  far, so it's only ever empty.
- Otherwise it found something relevant.

A poor search is an ask of its question (`question_asks`): the query, cut to 1,000 characters, with
its key (the query lower-cased with its whitespace collapsed, which groups asks of one question),
quality, tool, agent, conversation, result count, and best memory `score` and
`raw_similarity_score`. A relevant one sets its question's `answered_at`, when the datapack has that
question; nothing else is kept of it. Not recorded: failed calls; filtered searches (one end
user's miss isn't the datapack's: [filters](#search-filters)); the web UI's own searches (agent
`meko_web_ui`); and Kode's own calls, which carry `X-Meko-Client: kode` (its search at a
session's start, whose query is the task, and its learn step's lookups). That's an HTTP header
rather than a tool argument because Meko Cloud refuses arguments it doesn't know. A failure to
record is logged and never fails the search.

**Storage** (`0011_questions.sql`): `questions`, one row per question with the latest time of each
thing done about it, and `question_asks`. Unlike the call log they hold the query's text: they're
the datapack's own content, deleted with it (`DeleteDatapack`; there's no foreign key, so a Meko
Cloud datapack's questions can be kept too once its searches pass through this Meko). Asks older
than 90 days are pruned with the call log, and a question left with none goes with them. They aren't
in the export.

**The list.** A question shows its query as last asked, how its latest ask went and with which tool,
how many times it was asked, by which agents and conversations (the latest 20 of each), and when.
One whose latest ask was followed by a relevant answer is left off: Meko knows it now. Its state is
the latest of dismissed, taught and restored at or after its last ask, else open, so a question
asked again after a mark is open again (and a taught one still shows what was taught: Meko had the
answer and the search still missed it). Pages are 100 questions, latest asked first, ties by key;
the next starts after the last one's `last_at` and key, since searches in one response can share a
time.

**What's done with one.** A person dismisses it, restores it (a dismissal is cleared; what was
taught, and the memory, stay), or teaches it: the text (1 to 2,000 characters) is saved as a memory
in the datapack as `memory_add` saves one, agent `meko_web_ui`, metadata `{source: "meko", kind:
"taught", question}` (the question cut to 300 characters), and the question is marked taught.
Nothing checks it against what Meko has: the person wrote it on purpose. An agent marks a question
dismissed (with the memory that already said the answer, whose text the list shows while the
datapack has it) or taught with its `conversation_id` (Kode's learn step, which saves its memory itself
first); the list then says an agent did it, in that conversation. A person's own latest dismissal and
teach, and an agent's, are kept apart (`person_*_at`, `agent_*_at`) for the usage stats, which count
them and the poor searches by quality a day, never a query: the other's later mark doesn't overwrite
them, and a restore clears a dismissal only when it restores that one. Agents' marks count on a
linked Meko Cloud's datapacks too, since the agent runs on this computer; the rest count only this
Meko's own. An agent that searches before saving into a datapack
it's filling (Kode's learn session) forgets its conversation's asks afterwards, since finding
nothing there is expected.

**Meko Cloud's datapacks.** While Meko Cloud is linked, `/mcp` passes each call that names none
of this Meko's datapacks on to it ([cloud.md](cloud.md#mcp-while-linked)), so this Meko still sees
each search: it judges Meko Cloud's reply text by the
same rules (`memory.AnswerOf`, reading Meko Cloud's reply shapes loosely; a reply it can't read
isn't judged) and keeps the question here, under the Meko Cloud datapack's id. A search that names
no datapack (Meko Cloud's default, whose id this Meko doesn't know) isn't recorded. The routes take
that id like this Meko's own: an id this Meko doesn't have is Meko Cloud's while it's linked (a 404
otherwise; `?location=` picks the side, the one route that still takes it), and the list says which
(`location`: `local` or `cloud`). Any credential reads and marks a Meko Cloud datapack's questions:
they're what this Meko recorded of the searches it passed on, and reading them never calls Meko
Cloud or uses its key. Teaching one saves the memory in Meko Cloud with the link's key, for any
credential too, as `POST /datapacks/:id/memories` does. Its searches counted are the ones this Meko passed on. The web UI shows them at
`/gaps/<id>` ([web-ui.md](web-ui.md)), since Meko Cloud's datapacks' other pages are its web app's.

## MCP at /mcp

`internal/mcp` serves Meko Cloud's tools on the official `modelcontextprotocol/go-sdk` (v1.8.0),
mounted at `/mcp` behind the server's Host, Origin and credential checks, with an 8 MB body limit.
What follows is this Meko's own tools. While Meko Cloud is linked, `/mcp` offers Meko Cloud's tools
instead and sends each call there, unless it names a datapack this Meko has
([cloud.md](cloud.md#mcp-while-linked)).

- **Transport**: `mcp.NewStreamableHTTPHandler` with `Stateless` and `JSONResponse`: no session
  ids, every POST answered with `application/json`. The SDK handles `initialize` and version
  negotiation, `ping`, notifications (202), `tools/list`, 405 for `GET` and `DELETE`, and the
  2026-07-28 protocol's sessionless requests and `server/discover`. An old-protocol client's
  `server/discover` (Claude Code probes with it) gets `-32601` with HTTP 200. POSTs must accept
  both `application/json` and `text/event-stream`, as the spec says; Claude Code and the
  TypeScript SDK do. `serverInfo` is `{name: "Meko", version}`, with our own `instructions`.
- **Tools** are added with the SDK's low-level `AddTool`, which hands the handler the raw
  arguments and validates nothing. They read them as loosely as Cloud does (`"10"` is 10, `"true"`
  is true, `metadata` and `messages` as JSON strings or values). An argument no tool knows is
  ignored and logged at debug level; Cloud rejects it. A value that can't be read as its type fails
  the call (`isError: true`), and so does an unknown tool (a JSON-RPC error).
- **Replies** are Cloud's: the reply's JSON as the text content, and `structuredContent` of
  `{"result": <that text>}`. Errors a caller can act
  on are replies too, `{"error": "<code>", "detail": "<text>"}` with `isError: false`, and a few
  of Cloud's legacy paths reply in plain text (`Error: metadata must be a valid JSON string.`). An
  unexpected failure is logged and replies with the tool's failure code (`search_failed`,
  `memory_add_failed`, ...) and a generic detail.
- **Shared rules**, as Cloud's:
  - An empty `conversation_id` gets `conversation_id_required`, with Cloud's exceptions.
    `conversation_create` and `conversation_list` don't need one. `memory_search` advertises it
    as required but takes a blank one. The tools that act on a conversation
    (`conversation_add_message`, `_get`, `_update`, `_delete`) look a blank id up like any other
    and reply `not_found`. Hyphens are stripped.
  - A blank `agent_id` is `meko_agent`.
  - A blank `datapack_id` is the default datapack. If the user has deleted it, a call naming
    none gets `datapack_id_required`, as Cloud answers a caller with no default. A datapack that
    doesn't exist gets `datapack_access_denied`, except on `datapack_update` and `datapack_delete`,
    which pass on Cloud's API code, `NOT_FOUND`.
  - Memory ids must be UUIDs (`invalid_memory_id`). One that's missing, someone else's, or
    (for update and delete) another agent's gets `not_found`.
  - With the context engine down: `context_engine_unavailable`, saying why.
  - Past the storage limit ([design.md](design.md#the-storage-limit)), the tools that add content
    (`memory_add`, a longer `memory_update`, `conversation_add_message`, `artifact_put` with new
    bytes, `knowledgebase_upload_document` and `knowledgebase_upload_file`) get
    `storage_limit_exceeded`, whose detail names the limit and says to delete what isn't needed or
    link Meko Cloud for larger datasets (while linked: keep new work in a Meko Cloud datapack). A
    turn sent again with the seed of one stored, and an artifact's bytes the datapack already keeps,
    are answered as before. REST routes answer 402 `STORAGE_LIMIT_EXCEEDED` with the
    same message, as Meko Cloud answers a plan's limit. Reads, deletes and promotions still work.
- Every call is recorded in the call log, with its counts and steps and the credential it came in
  with. A call that replied with an error, in-band or in plain text, is recorded as failed, with
  its code.
- Cloud's internal arguments (`conversation_add_message`'s `skip_search_embed`) are read but left
  out of `tools/list`.
- One SDK server per credential (admin, client, none) is made up front, so a tool knows the
  credential it records without reading the request.

| Tool | Reply | Notes |
|---|---|---|
| `context_search` | `{results: {knowledge_base, memory, conversation: {hits, thread}}, token_savings}` | See below. |
| `memory_add` | `{"results": [{id, memory, event: "ADD", actor_id, role}]}` | Verbatim. `messages_missing`. |
| `memory_search` | `{"results": [{id, memory, hash, score, raw_similarity_score, created_at, updated_at, user_id, agent_id, run_id, role, metadata}]}` | Every agent's memories. Cosine below 0.2 dropped. `run_id` narrows to a conversation, `filters` to the memories whose metadata matches ([filters](#search-filters)). |
| `memory_get_all` | `{criteria, memories: [{id, data, agent_id, conversation_id, user_id, created_at, is_mine}], top_k, total, page, page_size, total_pages}` | The 20 newest; `total` counts them all. There's no `page` argument, as in Cloud. `promoted: true` lists promoted memories instead: `{criteria, promoted_memories: [{id, conversation_id, agent_id, data, created_at, promoted_to_kb_at}], total, page, page_size, total_pages}`. |
| `memory_get_by_id` | The memory, without a score. | |
| `memory_update`, `memory_delete_by_id` | `{"message": "Memory updated successfully!"}` / `"... deleted ..."` | The writer's agent only. A promoted id gets `memory_is_promoted` (with `memory_id`, `promoted_row_id`, `operation`). |
| `memory_promote` | `{inserted_ids, updated_ids, not_found_ids}` | `memory_ids_required`, `invalid_memory_id`. A kept memory, or one that isn't the local user's, is not found. |
| `memory_delete_all` | `{"message": "Memories deleted successfully!"}` | One agent's memories; `run_id` must be a 32-hex conversation id (`invalid_run_id`). Only an absent, null or empty `run_id` deletes them all; one that's blank after normalizing (`-`, spaces) is refused, as in Cloud. |
| `conversation_create` | `{id, agent_id, user_id, app_id: null, run_id, title, metadata, created_at, updated_at}` | The same `session_id` is the same conversation. `invalid_title`, `invalid_metadata`. |
| `conversation_add_message` | `{status: "accepted", message_id, conversation_id[, conversation_search_skipped]}` | `not_found`, `agent_id_mismatch`. |
| `conversation_get` | The create shape plus `message_count`, and `messages` with `include_messages`. | The owner agent only. |
| `conversation_list` | `{datapack_id, datapack_name, langfuse_project_id: null, limit, offset, has_more, conversations}` | Most recent first, 200 at most. |
| `conversation_update` / `_delete` | The create shape / `{status: "deleted", conversation_id}` | `no_fields`. |
| `datapack_list` | A bare array of `{datapack_id, datapack_name, description, grant: "owner", user_id, created_at, updated_at}` | Newest first; `query`, `limit`. |
| `datapack_search` | `{datapacks, has_more, next_cursor, total}` | `next_cursor` is an offset. |
| `datapack_create` | `{datapack_id, agent_id, name}` | 3 to 60 characters, no HTML: `VALIDATION_ERROR`; a taken name: `CONFLICT`. `folder_id` files it in a [project](#projects)'s folder, checked first (`NOT_FOUND` makes nothing). |
| `datapack_describe` | The row plus `memory_count, learnings_count, collective_memory_count, knowledge_count, knowledge_chunk_count, knowledge_base_file_count, shared_knowledge_count, conversation_count, conversation_search_opt_out`, and `project`, `folder` and `path` (`project/folder`), each null when it's Unfiled | As Cloud counts: `knowledge_chunk_count` (and its old name `knowledge_count`) is every knowledge-base chunk, promoted memories' too; `knowledge_base_file_count` is 1 when the datapack has a knowledge base, else 0 (Cloud counts sources, not files); `shared_knowledge_count` is promoted memories plus that. |
| `datapack_metrics` | `{datapack_id, datapack_name, used_default, days, searches, context_size: {tokens, knowledge, memories, conversations: {count, tokens}}, context_efficiency: {tokens_sent, tokens_saved, saved_pct}, context_relevance: {relevant_pct, high, mid, low}}` | Meko local's own, not Cloud's: the Overview's three tiles ([context efficiency and quality](#context-efficiency-and-quality)). `days` (0, the default, is the call log's 90) narrows the searches; size is what the datapack holds now. A percentage is null until there's something to measure. Without `datapack_id` it measures the default datapack and says so (`used_default`). `invalid_days`. |
| `datapack_update` / `_delete` | `{"message": "datapack updated"}` / `"... deleted"` | Update also sets the conversation-search opt-out; nothing to change replies `{"result": "nothing_to_update"}`. |
| `project_list`, `project_describe`, `project_stats` | `{owned, shared: []}`, a project's `{project, folders, datapacks, members}`, its totals | Meko Cloud's [project](#projects) tools, as `GET /projects`, `/projects/:id` and `/stats`. |
| `project_create`, `project_update` | The project / `{project_id}` | `project_name`, `description`, `folders` (one at least: there's no layout, as Cloud's tool sends none); an update sends what changes (`description: ""` clears it), else `nothing_to_update`. |
| `project_folder_create`, `_update`, `_delete` | The folder / `{folder_id}` | Deleting a folder unfiles its datapacks. |
| `project_add_datapack`, `project_remove_datapack`, `project_delete` | `{datapack_id}` / `{project_id}` | Filing a filed datapack moves it; deleting a project unfiles its datapacks, never deletes them. While Meko Cloud is linked every project tool is Meko Cloud's, whatever datapack it names, when Cloud offers them ([cloud.md](cloud.md#mcp-while-linked)): an agent's `folder_id` is then one of Cloud's folders, so this Meko's projects are reached through the web UI and REST. Missing ids: `project_id_required`, `folder_id_required`, `datapack_id_required`; `NOT_FOUND`, `CONFLICT`, `VALIDATION_ERROR` as on REST. |
| `artifact_put` | `{artifact_id, content_hash, filename, content_type, size_bytes, stored_in: "db", created_at}` | 5 MiB at most (`artifact_too_large`); `invalid_base64`. The same bytes are kept once. |
| `artifact_get` | The same, plus `content_base64` | Always inline, never `local_path`. `ARTIFACT_NOT_FOUND`. |

The knowledge-file tools ([knowledge.md](knowledge.md)):

| Tool | Reply | Notes |
|---|---|---|
| `knowledgebase_search` | `{results: [{id, chunk_text, document_id, metadata_filters, distance, match_type, rerank_score, rank?}], count}` | `query`, `conversation_id`, `datapack_id` (blank is the default), `limit` (the most files, 8 at most; in Cloud it widens the candidates), `skip_conversation` (ignored). A promoted memory's `metadata_filters` is `{source: "memory", agent_id, memory_id}` and its `document_id` its conversation. No filename, as in Cloud. A result is a file or a promoted memory, not a chunk as in Cloud: `chunk_text` is its text, up to 8,000 characters with `...` where some is left out, 40,000 in all ([search](knowledge.md#search)). Memories come first, then files, best first; scores may not descend. `rerank_score` is absent when the reranker can't run, or found no chunk of the file to score. |
| `knowledgebase_upload_document` | `{datapack_id, url, fields, key, already_uploaded}`, or `{datapack_id, url: "", key, already_uploaded: true, existing_filename}` | `filename`, `size`, `content_hash` (SHA-256 hex), `content_head_base64` (the first 3072 bytes). POST the file to `url` as multipart, `fields` first, the file as `file`. `VALIDATION_ERROR` (type, size, hash, a head that doesn't fit the type), `content_head_base64_required`. |
| `knowledgebase_upload_file` | `{datapack_id, already_uploaded, ...}` with `knowledgebase_document_status`'s reply | Not in Cloud: `path`, a file on this machine, which Meko reads itself, so an agent uploads in one call without encoding it. An absolute path to a regular file of a type Meko takes; anything else is `VALIDATION_ERROR`. It reads as the server's user, so it needs the admin or client token even with `auth = "none"` (`token_required`): a caller with none could be another local user. |
| `knowledgebase_document_status` | `document-status`'s reply (below) | `document_key`. `NOT_FOUND`. |
| `knowledgebase_delete_document` | `{document_id, chunks_deleted, s3_deleted: true}` | `document_id` (UUID: `invalid_document_id`). `{error: "NOT_FOUND", detail, status: 404}`, and `DOCUMENT_PROCESSING` (409) while the file is queued or indexing. |

### context_search

- Its sources run at the same time (`memory.ContextSearch`), so it takes as long as the slowest:
  memory search (the context engine's hybrid search, Meko Cloud's 0-1 `score` and the cosine as
  `raw_similarity_score`), knowledge-base search ([knowledge.md](knowledge.md#search), keeping results within
  cosine distance 0.6, and past it keyword or hybrid matches with a rerank score of at least 0.001), and conversation search
  ([context-engine.md](context-engine.md#conversations-internalmemory), which leaves out the caller's
  own conversation).
- A source is `null` when it wasn't asked for (`force_source`) or the context engine couldn't take the
  query; empty when it found nothing. A source that fails otherwise is logged and empty, as in
  Cloud.
- No score floor on `auto`; with `force_source: "memory"`, memory_search's 0.2 cosine floor.
- `filters` narrows memories and conversations ([filters](#search-filters)); the knowledge base,
  shared by the whole datapack, isn't filtered.
- `token_savings` is Cloud's estimate: 1000 tokens per 1,000 characters of a knowledge-base result (or part of them), 200 per memory and
  1000 for any conversation hit, against a baseline of the knowledge-base results' tokens when there
  are any, else the whole knowledge base's (1000 a chunk), else 10000. Each source is there only
  when it returned something.

### Search filters

`memory_search` and `context_search` take `filters`, Meko's own (Meko Cloud's tools don't
advertise it): a JSON object, as a string like `metadata`, or the object itself, in mem0's grammar
([context-engine.md](context-engine.md#what-the-store-api-does-with-mem0s-calls)). It's for an app
that keeps many end users in one datapack: tag each memory (`memory_add`'s `metadata`) and
conversation (`conversation_create`'s) with the end user, and search with
`{"end_user_id": "u1"}`, rather than asking for more results and dropping the others' rows.

**A filter narrows results; it isn't access control.** The agent that calls the tool writes it,
so it can leave it out or ask for any end user. An app whose end users mustn't see each other's
memories keeps them in datapacks of their own, or calls Meko itself and sets the filter there,
never trusting one an LLM wrote.

- Keys are the metadata's. A memory's columns (`agent_id`, `role`, `actor_id`, `created_at`, ...)
  and a conversation's (`agent_id`, `session_id`, `run_id`, `title`, `created_at`, `updated_at`)
  are keys too. `user_id` is Meko's local user, never an end user, so tag end users with a key of
  their own.
- A filter only narrows: it runs beside Meko's own scope (the local user, `run_id`), so a
  condition on `user_id` can't reach another user's memories.
- A conversation is kept or dropped whole, by its own metadata; its turns carry none.
- A filter that isn't mem0's grammar (an unknown operator, an operator object with two, a list of
  objects, `eq` with anything but a string, number, boolean or null) is refused with
  `invalid_filters`, as is a string that isn't a JSON object.
- `created_at` and `updated_at` (`createdAt`, `updatedAt`) compare times, not text: a value is an
  RFC 3339 time, in any offset, or a date (`2026-12-12`, a UTC day), and names the span its
  precision covers. So a time a reply gave back finds its row whatever its fraction of a second,
  `{"created_at": "2026-12-12"}` is that day, and `lte` takes in the whole span (`gte` and `lt`
  compare with its start, `gt` and `lte` with its end). Anything else is `invalid_filters`.
- A filtered search records no [Context Gaps](#context-gaps): what one end user's search misses
  isn't a gap in the datapack.
- On a datapack of the linked Meko Cloud, a call with `filters` is refused here with
  `filters_not_supported` rather than sent without them, which would answer for every end user.
  While Meko Cloud is linked, `tools/list` shows Meko Cloud's tools, so `filters` isn't listed
  there, though this Meko's datapacks still take it.
- It runs before the vector ranking: only the memories and conversation turns that match it are
  ranked, so a match comes back however many nearer rows of other end users the datapack holds.
  `make bench-endusers` measures it: with 100 end users each holding a memory and a conversation
  turn on the same 8 topics, `context_search` found the asker's memory and turn for 1 query in 10
  unfiltered or filtered afterwards by the caller (1 in 2 for the memory when fetching 50), and
  for every query with `filters`, at 9.5 ms p50 against 13.0 ms (Apple M4 Pro).

## Responsiveness

A slow search must never make other requests wait.

- `context_search` runs its sources concurrently.
- The store's read pool has 8 connections. Vector, keyword and conversation-chunk scans each take
  one of 4 search slots first (`store.searchSlot`), so at least 4 connections stay free for lists,
  gets and counts. A search whose context ends while it waits for a slot gives up.
- No write transaction is open while Go waits on the context engine: the context engine calls back into the store
  API and needs the single writer.

## CLI

The usage commands are `meko-cli`'s, the same binary run by that name ([design.md](design.md#process-model-and-cli)).
`meko-cli search "<question>"`, `meko-cli add_memory "<text>"`, `meko-cli datapacks`, `meko-cli create_datapack
<name>` and `meko-cli delete_datapack <name|id>` are MCP clients of the running server: they call
`context_search`, `memory_add`, `datapack_list`, `datapack_create` and `datapack_delete` on `/mcp`
with the admin token, so each shows exactly what an agent would get: while Meko Cloud is linked,
Meko Cloud's datapacks and this Meko's, each call on the side that has its datapack
([cloud.md](cloud.md#meko-cli)). `meko-cli datapacks` sorts them by name.
Each row is just the name and the description: on a terminal the descriptions word-wrap in their
column, and a name too wide for the name column gets a line of its own; off a terminal each datapack
is one line. Ids are `--json`'s, the tool's reply as it is. `search` and `add_memory`
call as agent `meko_cli`; the datapack tools take no agent. Their calls carry a fixed conversation
id derived from `meko-cli` (Cloud's tools require one). `--datapack` takes a name or an id,
`--json` prints the raw reply, and they exit 3 when no server runs. `delete_datapack` deletes the
datapack and everything in it, so it asks `Delete it? [y/N]` first (as `meko destroy` does: it
reads stdin, end of input means no, and a no exits 1), unless `--force`. It says so when that's the default
datapack: Meko makes the default only on first start, and once it's gone `search` and
`add_memory` need `--datapack`, which they say instead of the tool's `datapack_id_required`. `meko-cli upload <file>...` calls `knowledgebase_upload_document`, posts each
file to its link and follows `knowledgebase_document_status` until it's indexed, a file already uploaded too
(`--no-wait` returns once it's uploaded; a file that fails makes the command exit 1), and `meko-cli upload_status
<key>`. A name two datapacks have asks for the id. `meko-cli export` works only on this computer's
datapacks, linked or not ([cloud.md](cloud.md#meko-cli)). `meko ui` opens the web UI's URL ([web.md](web.md)) and prints it, or only prints it with
no browser here (over SSH, or on Linux without a display); the link carries no credential. While
the web UI is off it says so, and `meko ui start` turns it on; `meko ui stop` turns it off.
`meko agent list`, `connect` and `disconnect` are in [Agents](#agents). `meko token --json` prints the MCP URL, the web
UI's (`web_url`, where Kode finds its own address), the token,
whether a server runs and whether Meko Cloud is linked, never its key (`cloud`, [cloud.md](cloud.md)), for
extensions (Kode reads it). `meko cloud-link` links Meko Cloud ([cloud.md](cloud.md)). `meko logs` and the commands that
install and run Meko are in [install.md](install.md).

## Agents

Meko knows five agents and connects them to itself: `claude` (Claude Code), `codex` (Codex), `kiro`
(Kiro CLI), `opencode` (OpenCode) and `cursor` (Cursor), by adding an MCP server always named `meko` to the agent's
own config, for all the user's projects. Kode recognizes Meko's tools by that name
(`mcp__meko__*`). `internal/agents` does it for the CLI (`meko agent`), the routes below, the web
UI's Agents page and a Meko Cloud link's change. Meko keeps no record of its own: it reads each
agent's config every time, since the user and the agent edit it too.

- **Installed** means the agent's command (`claude`, `codex`, `kiro-cli`, `opencode`, and `cursor` or
  `cursor-agent`) is on PATH, in its usual folders (`~/.local/bin`, `/usr/local/bin`,
  `/opt/homebrew/bin`, and `~/.claude/local` for Claude Code, `~/.opencode/bin` for OpenCode, the
  macOS app's `/Applications/Cursor.app/Contents/Resources/app/bin` for Cursor's editor), or, when Meko runs as a service, on the PATH of
  the user's login shell (`$SHELL`, which systemd and launchd set for the service, else `/bin/sh`),
  where version managers such as nvm put an npm install. Meko started from the user's shell has that
  PATH already. bash, zsh and fish run interactive too (`-i -l -c`), since nvm sets PATH up in
  `~/.zshrc` and `~/.bashrc` (which a login bash reads only when its profile sources it, as a
  terminal's does); another shell gives way to `/bin/sh -l -c`. The shell runs only when an agent
  isn't found otherwise, in a session of its own with no terminal. Lists wait for its first read
  until 3 s after it started, all their agents together, and no longer (Kode gives the list 5 s).
  The shell goes on in the background for up to 20 s, since a heavy profile can take seconds under a
  service, and the lists after it ends get its PATH; Meko kills one still running when it stops.
  Its PATH is kept, and read again in the background once it's 5 minutes old, so no list waits for
  the shell after the first read. A read that fails or runs out of time keeps the PATH the last one
  gave, and is logged. Only installed agents are listed. Meko runs the command it found by its absolute path, with its folder first on
  PATH (an npm install's Node is there), then, for one found on the login shell's PATH, that PATH,
  so the service's thin PATH still works. The config
  folders come from the environment Meko runs in (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `KIRO_HOME`,
  `XDG_CONFIG_HOME`), so a service needs them set when the user's shell sets them.
- **The target** is where agents connect: this Meko's MCP URL (`http://127.0.0.1:<port>/mcp`) with
  the client token, linked to Meko Cloud or not: `/mcp` sends their calls there while it's linked
  ([cloud.md](cloud.md#agents-stay-on-this-meko)). `GET /api/v1/agents`'s `target.kind` is `local`.
- **An agent's state**: `connected`, a `meko` server at the target sending its token;
  `stale`, one on this computer's loopback that isn't exactly the target (no token or an old one,
  after `meko destroy`); `elsewhere`, one at any other URL, Meko Cloud's included; `none`, which a `meko`
  server turned off is too (Kiro's `disabled: true`, Codex's `enabled = false`, OpenCode's
  `enabled: false`): connect turns it on. Claude Code's header may name variables (`${VAR}`,
  `${VAR:-default}`), expanded as Claude Code does, from its `settings.json` `env` over the
  environment; one set in neither can't be checked, so a server at the target with it counts as
  connected.
- **URLs Meko reports** (an agent's `url`, `left`, notes) are only scheme, host and path: no
  credentials, query or fragment, where another server's key may be.

How it adds and removes the server, each agent's own way, Streamable HTTP with
`Authorization: Bearer <token>`:

| Agent | Connect | Disconnect | Why |
|---|---|---|---|
| `claude` (Claude Code) | `claude mcp remove --scope user meko`, then `claude mcp add --scope user --transport http meko <url> --header "Authorization: Bearer <token>"`; if the add fails, the old entry goes back (`claude mcp add-json`). Then, in each folder whose own (local scope) `meko` points at this computer, `claude mcp remove --scope local meko` | `claude mcp remove --scope user meko`, and the folders' own on this computer as connect does | User scope (`~/.claude.json`, or `CLAUDE_CONFIG_DIR`'s) is every project's; Claude Code's default, `local`, is only the folder it runs in, and wins there over the user scope, so a folder's old `meko` for this Meko would keep its dead token after a destroy. `add` refuses a name the scope has, so an old `meko` goes first. Meko only reads Claude's file: its running sessions rewrite it. A folder's `meko` pointing elsewhere stays, and the list and connect note that Claude Code uses that one there |
| `opencode` (OpenCode) | `opencode mcp add meko --url <url> --header "Authorization=Bearer <token>" --global` | Takes `mcp.servers.meko` (OpenCode 2) and `mcp.meko` (earlier versions) out of its global config files (`opencode.json`, `opencode.jsonc`, `config.json` in `$XDG_CONFIG_HOME/opencode` or `~/.config/opencode`), as text, keeping the rest of each file, comments too | `mcp add` replaces a server of the same name and writes the config in the shape its own version reads. `opencode mcp` has no remove. The list reads the same files, JSONC included, a later file's `meko` over an earlier one's |
| `kiro` (Kiro CLI) | Sets `mcpServers.meko` (`url`, `headers`) in `settings/mcp.json` in Kiro's home (`KIRO_HOME`, else `~/.kiro`, as Kode reads it), as text: an old entry keeps its other fields (`autoApprove`, `timeout`) and loses `disabled`, and the file's other servers and keys stay as they were | Takes `mcpServers.meko` out of the file as text, keeping the rest as it was | `kiro-cli mcp add` takes no headers, and needs a login |
| `codex` (Codex) | Writes an `[mcp_servers.meko]` table (`url`, `http_headers`) into `config.toml` in `$CODEX_HOME` or `~/.codex`, as text: an old `[mcp_servers.meko]` table and its subtables go (but not the comment and blank lines right before the next table's header, which are that table's), the rest stays as it was, and the result is parsed before it's written | Takes the table and its subtables out the same way | `codex mcp add` takes no headers, only the name of an environment variable holding a bearer token, which the user's shell would then have to set. A `meko` set some other way (a dotted key) isn't replaced or removed: it says to run `codex mcp remove meko` |
| `cursor` (Cursor) | As Kiro's, in `~/.cursor/mcp.json` | As Kiro's | The editor and its CLI (`cursor-agent`) share that global file; neither has an `mcp add` that takes headers |

Claude Code's and OpenCode's CLIs take the header only as an argument, so the token (or Meko
Cloud's key) is on their command line while `mcp add` runs, about a second: the one exception,
beside an installer's `--meko-key`, to a token never reaching a command line. Writing their config
files instead would race Claude Code's running sessions, which rewrite `~/.claude.json`, and would
have to follow OpenCode's config shape, which changes between its versions. A file Meko writes is
made 0600 (it holds the token), and an existing one is written in place, keeping its mode and a
symlink to it. Disconnect removes only a `meko` server that's Meko's own, turned off or not: a
user can turn one off from the agent's own settings without removing it, and disconnect still
takes it out. One pointing elsewhere, even turned off, is the user's and stays. Connect, disconnect and a link change's move hold one lock across
processes (`run/agents.lock`), so the CLI and the server never edit an agent's config at once;
each reads the target and the agents' state under it, so a connect waiting on a link change's move
writes the new target. No
reply, error or log holds a token or key: an agent's CLI that echoes one has it blanked.

| Route | Credential | What |
|---|---|---|
| `GET /api/v1/agents` | Any: the admin or client token, or a browser (remote or local) | `{target: {kind, url}, agents: [{name, title, command, state, url, notes}]}`: `kind` is `local` (this Meko, linked to Meko Cloud or not; an older Meko also sent `cloud`); the installed agents in the order above, `command` with `~` for the home folder, `url` the agent's `meko` server's (null with none), `notes` what's worth showing (a Claude Code folder whose own `meko` wins there, a config Meko can't read) |
| `POST /api/v1/agents/<name>/connect`, `/disconnect` | The owner (a browser, remote or local) or the admin token; a client token, or none with `auth = "none"`, gets 403 `OWNER_ONLY` | `{agent, notes}`: the agent's row after it, and notes only for what the user should know (the `meko` server elsewhere connect replaced, a Claude Code folder's own). Disconnecting takes out a `meko` server of Meko's own whether it's turned off or not; one whose `meko` points elsewhere, turned off or not, changes nothing and says so in a note; one with no `meko` server at all changes nothing. 404 `UNKNOWN_AGENT`, 409 `AGENT_NOT_INSTALLED`, 502 `AGENT_CLI_FAILED` (the agent's CLI, or its config file, failed; the message says why) |

Connect takes the owner because it writes the client token into the agent's config, which an
agent's own client token mustn't be able to set off for another agent.

`meko agent list` prints a row per installed agent and where agents connect; `--json` prints the
route's `data`. `meko agent connect <agent>` prints `Connected Kiro CLI to Meko`, a note when there's
one, and what to run next: starting a new session of the agent (ones already running need a
restart), after `meko start` when Meko isn't running, then the steps not set up yet; alone, it prints the name, URL, header and token any
MCP client needs, this Meko's, linked to Meko Cloud or not, and `meko agent connect <agent>` for
each agent installed. `meko agent disconnect
<agent>` prints `Disconnected Claude Code from Meko`. They act in the CLI's own process, reading the
client token themselves, so they work with the server stopped.

## Projects

A project files this Meko's datapacks in folders: project, then folder, then datapack, with no
deeper nesting. Routes, shapes, rules and layouts are Meko Cloud's (its `/projects` routes and
`project_*` tools), so a project means the same on both.

- **Names**: a project's or folder's is 2 to 60 characters, trimmed, with no HTML and no `/` (a
  path is `project/folder`): `VALIDATION_ERROR`. A project name is unique, and a folder name is
  unique in its project: `CONFLICT`.
- **Making one**: `POST /projects {project_name, description?, theme_key?, folders?}`. A layout
  (`GET /projects/themes`: `adlc` "Software delivery", `support` "Customer support", `custom`) gives
  the first folders, copied once; `folders` replaces them. `theme_key` defaults to `custom`, which
  has none, and a project starts with one folder at least.
- **Filing**: a datapack is in one folder at most (`datapack_placements`, keyed by the datapack).
  `POST /datapacks/:id/placement {folder_id}` files it, or moves it; `DELETE` unfiles it.
  `GET /projects/placements?datapack_ids=` (1,000 at most, else `INVALID_DATAPACK_IDS`) maps each
  filed one to `{project_id, project_name, folder_id, folder_name, path}`; an Unfiled one has no
  key. `POST /datapacks` takes `folder_id` too, checked before the datapack is made, while unlinked
  (new datapacks are Meko Cloud's while linked: 400).
- **Deleting** a project or a folder deletes structure, never content: its datapacks become
  Unfiled. Deleting a datapack drops its placement.
- **A project's page**: `GET /projects/:id` is `{project, folders, datapacks, members}`, each
  datapack with `memory_count`, `awaiting_review_count` (learnings), `promoted_count` and
  `knowledge_count`; `members` is `{people: 1, agents: 0}`, the owner. `/stats` is Cloud's totals:
  searches by tool from the call log (90 days), conversations, knowledge files by MIME type and
  their embedded chunks, artifacts and their bytes. `/activity-log` pages a datapack's activity
  log's shape, newest first, over the folders made, the datapacks filed, and their file uploads
  and promotions, each with `datapack_id`, `datapack_name`, `folder_id` and `folder_name` (none of
  the datapack's on a folder made). Like Cloud's, it's read from the rows that exist: a deleted
  file, a deleted folder or a moved datapack's earlier filing isn't in it.
- **Owner**: every project here is the local user's, so `GET /projects` gives `shared: []`, and
  nothing answers "not found" for a project shared with the caller, as Cloud does.
- **While Meko Cloud is linked**, the routes stay this Meko's: a project here files only this
  Meko's datapacks. Meko Cloud's projects are in its web app.

## Learnings, promotion and artifacts

`0005_learnings_artifacts.sql` adds them.

- **Learnings**: `memories.promotion_action` is `''` for a learning (every memory starts as one,
  as in Meko Cloud) and `keep_as_memory` once the user keeps it (`POST /keep-as-memory`).
  The memory list's `scope=learnings` is the learnings; `scope=memories` (the default) is learnings
  and kept memories.
- **Promotion** (`memory_promote`, and `POST /promote-memories`) moves learnings into the
  datapack's collective memory, as Cloud does. Each is copied into `promoted_memories` with every
  column of its row but the lemmas (id, text, provenance, role, actor, hash, both dates), the copy
  commits, and then the memory is deleted through the context engine (which also unlinks mem0's entities),
  so memory search no longer finds it. An id given twice is promoted once. A kept memory isn't a
  learning, so it's not found, as in Cloud. A separate table hides promoted memories from search
  without a filter on every scan. Updating or deleting a promoted id gets `memory_is_promoted`.
- **When the context engine fails a delete**, the copy is removed only while the memory is still there: a
  request cut off after the context engine got it may still have deleted it, and then the copy is all
  that's left (it's reported inserted). With the context engine down or starting, the call stops with
  `context_engine_unavailable` so the caller retries; any other failure leaves that one a learning, in
  `not_found_ids`. An error after some ids were done carries `inserted_ids` and `not_found_ids`
  beside `error` and `detail`. A memory left copied but not deleted (the undo failed too) is
  finished by promoting it again.
- **Counts** (`datapack_describe`): `memory_count` is learnings and kept, `learnings_count` the
  learnings, `collective_memory_count` and `shared_knowledge_count` the promoted ones.
- Promotion also puts the memory into the knowledge base as a chunk with the
  memory's own vector, so `knowledgebase_search` finds it at once and `promoted_to_kb_at` is set
  ([knowledge.md](knowledge.md)).
- **Provenance**: `memories.connector_id` (`''` for none) beside `agent_id`, `conversation_id`
  and `source`, so every memory records where it came from from day one. Nothing sets it until
  connectors exist, and replies don't show it yet.
- **Artifacts**: `artifacts` holds the bytes in the database, once per datapack and SHA-256, up to
  5 MiB (Cloud's limit). `artifact_get` returns them inline as `content_base64`, which Kode reads
  as well as Cloud's `local_path`, and records when the file was last read. It's annotated
  read-only as in Cloud: that time is bookkeeping, not a change to the artifact. The bytes go
  with the datapack's export, and count toward the storage limit.

## Kode's calls

`internal/mcp/kode_contract_test.go` replays every call Kode's Meko client makes
(`src/extensions/agentk/src/server/meko.ts`), with the same tool names and arguments:

- `check` (a ping);
- `ensureConversation`, including the service conversation with a null datapack;
- `listDatapacks`, `createDatapack`, `setDatapackDescription`, `describeDatapack`;
- `retitleConversation`;
- `addMemory`, `similar`, `updateMemory` (as the writer and with a null agent);
- `search`;
- `putArtifact`, `getArtifact`.

Every call carries `X-Meko-Client: kode`, so none of Kode's own searches is a question on
[Context Gaps](#context-gaps). Kode reads and marks a project's questions through the Context Gaps
routes, with the client token.

It checks each reply has every field MekoClient reads. When a method in `meko.ts` changes a call
or reads a new field, change its step there. Once Kode's own tests run against a real Meko,
this replay can go.

## REST at /api/v1

`internal/rest` serves the subset of Meko Cloud's REST routes that the web UI, Kode and
`meko-cli export` use, plus a few of Meko's own (marked below), with Cloud's paths and shapes in the
`{data, error}` envelope, mounted on the server's `/api/v1` group (1 MB body limit), behind the
same credential check as `/mcp`. Shapes MCP shares come from `internal/wire`; REST-only ones are in
the package. Its browser client is the web UI ([web-ui.md](web-ui.md)), the only page whose origin
the server takes. (The CLI calls `/api/v1/status`, which `internal/server` serves, and `meko-cli export` calls
`/datapacks/:id/export`.)

- A `datapack_id` that isn't a UUID gets 400 `VALIDATION_ERROR`, and one that doesn't exist
  gets 404 `NOT_FOUND`. Any form of UUID Cloud's uuid column takes (upper case, no hyphens,
  braces) is read as the id. A route that isn't served gets 404 `NOT_FOUND` too, so a reply
  doesn't tell the two apart.
- A body that isn't JSON gets 400 `INVALID_JSON`.

| Area | Routes | Notes |
|---|---|---|
| Local user | `GET /auth/config`, `GET /auth/me`, `PATCH /auth/me`, `PATCH /auth/me/profile`, `GET /auth/me/usage` | `{provider: "none"}`. `/auth/me` gives the install's user as `account_id`, the profile kept in `settings` (Local User until changed), `email_verified: true`, `user_type: "pro"`; onboarding starts done (the web UI has no onboarding). Usage counts datapacks, conversations, searches and adds; `token_burn` sums the call log's token counts, which no tool writes, so new calls add nothing to it. |
| Datapacks | `GET`, `POST /datapacks`; `GET`, `PATCH`, `DELETE /datapacks/:id`; `GET /datapacks/:id/provision-status`, `/agents`, `/conversations/count` | The list is by name (this Meko's, and the linked Meko Cloud's with them, below), each with `web_url`, every one of this Meko's `grant: "owner"` with the local user as owner, counts left at 0 as in Cloud; describe counts. `POST` makes it here while Meko Cloud isn't linked (in the linked Meko Cloud otherwise, below), and replies 201 with Cloud's blanked `mcp_server` and `db_access`. `provision-status` (Meko Cloud's route; this web UI doesn't call it) gives the MCP URL and the client token as `mcp_api_key`, only to a request that sent a token: with `auth = "none"`, or to a browser (local access, which every user of the computer has, or remote access, which anyone who reaches the port has), it's `""`, and `meko token` prints it. The token lets a caller do what those don't (`knowledgebase_upload_file` reads a path as Meko's user), and keeps its meaning once auth or access changes. Agents are those seen in memories, conversations and the call log. |
| Projects | `GET /projects/themes`, `GET /projects/placements`, `GET`, `POST /projects`; `GET`, `PATCH`, `DELETE /projects/:id`; `GET /projects/:id/activity-log`, `/stats`; `POST /projects/:id/folders`; `PATCH`, `DELETE /projects/:id/folders/:fid`; `POST`, `DELETE /datapacks/:id/placement` | [Projects](#projects). |
| Metrics | `GET /datapacks/:id/metrics`, `GET /datapacks/:id/token-savings` | From the call log (90 days): searches (`context_search` as hybrid, `memory_search` as memory, `knowledgebase_search` as kb: `total_requests`), agents, last access, 30 days of activity, and context efficiency and quality as Cloud measures them ([the call log](#context-efficiency-and-quality)): `savings_requests` (the `context_search` calls that sent something), `tokens_sent_total`, `tokens_saved_total`, `tokens_if_raw_total`, `savings_pct` (0 to 100) and `score_{high,mid,low}_total` over those calls. `artifact_count` counts its artifacts. `context_size` is the context size tile's tokens, in all and by source (`{tokens, knowledge, memories, conversations: {count, tokens}}`). Sizes come from the store, knowledge files' (`kb_file_count`, `kb_chunk_count`, `kb_bytes`) too. Extraction fields are 0 until extraction is built. `agent_count` leaves out the web UI's own agent, `meko_web_ui`: it's the user. `?days=N` (Meko's own) narrows the searches and the activity to the last N days (at most 90); without it they're Cloud's: 90 days of totals, 30 of activity. |
| Export (Meko's own) | `GET /datapacks/:id/export`, `GET /datapacks/export?name=` | The second takes the name of one of this Meko's datapacks (a 404 for any other, a 400 without one): `meko-cli export` names a datapack this way, so an export never asks Meko Cloud. One datapack as a zip to download (`meko-<name>-<date>.zip`), streamed. JSON Lines per kind: `memories.jsonl` (`{id, text, hash, state (learning or kept), agent_id, conversation_id, role, actor_id, attributed_to, expiration_date, metadata, created_at, updated_at, history, embedding}`), `collective_memories.jsonl` (`{..., source, connector_id, promoted_at, promoted_by, embedding}`), `conversations.jsonl` (`{id, title, agent_id, session_id, run_id, metadata, created_at, updated_at, turns: [{id, input, output, reasoning, plan, metadata, created_at, chunks: [{index, text, embedding}]}]}`), `knowledge.jsonl` (`{id, filename, type, sha256, size_bytes, status, error, uploaded_at, completed_at, path, chunks: [{index, text, metadata, embedding}]}`), `artifacts.jsonl` (`{id, filename, content_type, sha256, size_bytes, agent_id, created_at, path}`) and `call_log.jsonl` (every call with its steps). The bytes are at each `path`: `knowledge/<sha256>.<ext>` and `artifacts/<sha256>.<ext>`. Knowledge files live on disk, outside the snapshot, so one deleted while the export runs goes out with `path: ""` and no bytes. `datapack.json`, written last, is `{format: "meko-datapack-export", version: 2, exported_at, meko_version, embedding: {model, dims}, left_out, counts, datapack}`. An `embedding` is null until the sweep has embedded its text. Ids and dates are kept, and every read goes through one snapshot of the database, so writes made while it runs neither drop nor repeat a row; a memory a promotion stopped partway on is exported once, as a collective memory. Keyword indexes and entities are left out (rebuilt from the text on import). Nothing imports it yet: it's the first half of moving a datapack to Meko Cloud. A failure before the body starts gets an error reply; one after it is logged and the connection is cut, so the download fails instead of ending cleanly. `meko-cli export` calls it, checks the zip opens and holds `datapack.json`, and won't replace a file unless `--force`. |
| Memory map (Meko's own) | `GET /datapacks/:id/memory-map` | The datapack's newest 300 memories and up to 300 collective memories, laid out by meaning for the web UI's memory graph: `{points: [{id, text, state (learning, kept or collective), agent_id, conversation_id, message_id, created_at, x, y, z, similarity}], links: [{a, b, similarity}], query: [x, y], query_z}`. `x` and `y` are the embeddings projected onto their two main directions (PCA by power iteration), scaled into [-1, 1]; `z` (and `query_z`) is the third, on the same scale, for the 3D view. Each memory is linked to its 3 nearest at a cosine of 0.35 or more (MiniLM scores short related facts 0.3 to 0.5); `a` and `b` index `points`. With `?q=`, the query is embedded and placed the same way (`query`), and each point gets its cosine to it (`similarity`). `?ids=` (comma-separated, up to 100) adds those memories even when they're older than the newest 300, as a turn's trace asks for what its searches returned; unknown or deleted ids are skipped. A memory whose promotion stopped partway is drawn once, as collective. A memory the sweep hasn't embedded yet is left out. |
| Search map (Meko's own) | `GET /datapacks/:id/search-map` | Search's Graph view: the 100 memories, knowledge-base chunks (promoted memories' included) and conversation turns nearest `?q=` (required) among `?sources=` (`memory`, `knowledge_base`, `conversation`, comma-separated; all by default), laid out as the memory map is, with the query placed among them: `{points: [{id, text, source, conversation_id, message_id, x, y, z, similarity}], links: [], query: [x, y], query_z}`. A turn is one point, at its nearest chunk, with its message id as `id`. `?hits=` (what the search returned: memory and chunk ids, turns' message ids) are drawn even past the nearest 100, as long as they're among their source's nearest 100 by vector (turns: those in the nearest 400 chunks), so a keyword-only knowledge-base match further than that isn't. A memory whose promotion stopped partway is drawn once, as its chunk. No links: on a map whose point is the question they're clutter. |
| Usage (Meko's own) | `GET /datapacks/:id/usage` | From the call log (90 days), for the web UI's Metrics tab; Cloud has no such route. `{calls, errors, tools: [{tool, calls, errors, p50_ms, p95_ms}], steps: [{step, calls, p50_ms, p95_ms}], agents: [{agent_id, calls, searches, last_at}], recent: [{id, at, tool, agent_id, ok, error_code, ms, memory_n, kb_n, conversation_n, steps: [{step, ms, n, ids}]}] (the latest 25), input_tokens, output_tokens}`, over 90 days or `?days=N`. The token counts are the call log's, which no tool writes, so new calls add nothing to them. |
| Context Gaps (Meko's own) | `GET /datapacks/:id/questions`, `POST .../questions/mark`, `POST .../questions/teach`, `DELETE .../questions/asks` | [Context Gaps](#context-gaps). `GET ?state=open\|dismissed\|taught\|all` (open by default) `&after=<last_at>&after_key=<key>` `&conversation_id=` → `{questions: [{key, query, quality (empty or weak), tool, results, top_score, top_raw, asks, agents, conversations, asked_by_conversation, first_at, last_at, state (open, dismissed or taught), marked_at, taught: {text, memory_id, at, conversation_id} or null, dismissal: {conversation_id, memory_id, memory_text} or null}], more, counts: {open, dismissed, taught}, open: {empty, weak}, searches, since}`; `searches` counts the datapack's searches in the call log (90 days, not the web UI's) since `since`, and `asked_by_conversation` says whether `conversation_id` asked the question. `mark {key, state: "dismissed" \| "taught" \| null, text?, memory_id?, conversation_id?}` → 204: `null` restores, `taught` needs `text`, and `conversation_id` names the agent's conversation (a person's mark has none). `teach {key, text}` → the question, taught (on a Meko Cloud datapack, its memory saved there). `DELETE asks?conversation_id=&before=` (RFC 3339, now by default) → `{deleted}`. The list also says `location` (`local` or `cloud`). An unknown key is a 404 `NOT_FOUND`. |
| Artifacts | `GET /datapacks/:id/artifacts`, `POST .../artifacts/:hash/download-url`, `GET .../artifacts/:hash` | Pages from 1 (25, at most 200), newest first, `q` on the filename. `download-url` has no `url` (the bytes are in the database), so a client reads them from the `GET`. A hash that isn't 64 hex: 400 `INVALID_PARAM`; missing: 404 `ARTIFACT_NOT_FOUND`. |
| Search answers (Meko's own) | `GET`, `PUT /settings/answers`, `POST /datapacks/:id/answer` | The web UI's Search writes an answer from its results through the user's own Claude Code, run as memory extraction runs it ([memory-extraction.md](memory-extraction.md#search-answers)). `GET` is `{enabled, harness, command, model}`; `PUT {harness, command, model}` takes the owner only (the admin token, remote or local access; 403 `FORBIDDEN` otherwise), `harness` `claude` or `""` for off, `command` its absolute path (the admin token only: 403 for anyone else) or left out for the server to find it, `model` `haiku` by default, and makes one test call first (400 with why when it fails). `answer` takes `{query, passages: [{source, id, text}]}`, the first 10 passages each cut to 8,000 characters, and replies `{answer, cited, model}`: `cited` numbers the passages used, from 1, only ones it was given. `answer` takes a linked Meko Cloud's datapack too (an id this Meko doesn't have, while linked): Meko Cloud is asked only whether it exists (`GET /datapacks/:id`; one it doesn't have is its 404, with no call of the user's quota), and the answer is written here from the passages sent; unlinked, such an id is a 404. 409 `ANSWERS_OFF` while off, 502 `ANSWER_FAILED` when the call fails (saying why, never the text). |
| Memory extraction (Meko's own) | `GET`, `PUT /settings/memory-extractor`, `POST /settings/memory-extractor/run`, `GET`, `PATCH /datapacks/:id/memory-extraction` | [memory-extraction.md](memory-extraction.md). `GET` is `{enabled, harness, command, model, interval_seconds, queued, last_run_at, last_error, extracted}`. `PUT {harness, command, model, interval_seconds}` takes the owner only (the admin token, remote or local access; 403 `FORBIDDEN` otherwise): `harness` is `claude` (`""` turns it off), `command` its absolute path (the admin token only: 403 for anyone else) or left out for the server to find it as it finds agents (400 when it can't), `model` defaults to `haiku`, the interval to 300 seconds (60 at least); it makes one test call first and replies 400 with why when that fails. `run` extracts the waiting turns now (up to 50 conversations) and replies `{conversations, turns, memories, failed, last_error}`: `failed` counts the conversations whose call failed, their turns still queued; 409 `EXTRACTOR_OFF` while off. A datapack's is `{datapack_id, opt_out, profile, instructions, profiles}`; `PATCH` takes any of the three (`profile` `general` or `coding`, `instructions` up to 2,000 characters). |
| Memories | `GET /memories`, `DELETE /memories/:id`, `GET /memories/:id/history` (Meko's own: `{memory_id, history: [{memory_id, action (ADD, UPDATE, DELETE), previous_value, new_value, created_at, updated_at, is_deleted}]}`, oldest first, as mem0 recorded them; only for a memory the local user can get, as `GET` on it would be: another user's, a deleted or a promoted memory is 404; the id is matched in any case), `POST /promote-memories`, `POST /keep-as-memory`, `GET /promoted-memories`, `DELETE /promoted-memories/:id` | The list takes `datapack_id`, `scope=learnings|memories`, `q` (any case) and pages of 20 (at most 100), newest first, `top_k: 0`, every row the local user's (`is_mine`). A memory the memory extractor saved also has `source: "extract"` and `message_id`, its turn. Promote and keep take `{datapack_id, memory_ids}` (UUIDs, any case). A promotion that stops partway (the context engine went down) replies 500 `INTERNAL_ERROR` with `promoted <id>` in `details` for each one it did. |
| Knowledge files | Under `/datapacks/:id/knowledge-bases/`: `POST upload-url`, `upload-complete`, `create`, `download-url`; `GET document-status`, `status`, `documents`, `summary`, `pending-uploads`, `activity-log`; `DELETE pending-uploads?key=`, `documents/:document_id` | Cloud's shapes. `upload-url` `{filename, size, content_hash, client}` gives a link on Meko (`/api/v1/knowledge-uploads/<ticket>`) with `fields: {key}`, or `already_uploaded`; the file is registered and queued when it arrives (204), so `upload-complete` only checks the key and `create` only marks the datapack as having a knowledge base. `document-status` is `{document_key, filename, state (awaiting_upload, indexing, completed, failed), message, upload?, document?: {chunks_processed, uploaded_at, size_bytes, status}}` plus Cloud's top-level `index_name, source_uri, document_name, document_status, chunks_processed`. `documents` pages from 1 (50, at most 200) with `q`, `type_filter`, `status_filter`. `pending-uploads` is always empty (nothing is stored unregistered); its DELETE cancels a waiting link (409 `OBJECT_REFERENCED` for a stored file). `download-url` `{document_uri}` (`local://<key>`) gives a link (`/api/v1/knowledge-downloads/<ticket>`, `expires_in: 300`) that sends the file as an attachment, HTML as plain text. A key outside the datapack is 403 `FORBIDDEN`; deleting a file still indexing is 409 `DOCUMENT_PROCESSING`. |
| Calls (Meko's own) | `GET /calls`, `GET /calls/:id`, `DELETE /calls/contents`, `GET`, `PUT /settings/call-contents` | The web UI's Calls page ([call contents](#call-contents)). `GET /calls` is the call log, this Meko's calls and the ones sent on to Meko Cloud alike (never saying which), newest first: `{calls, more}`, each call `/usage`'s recent call plus `datapack_id`, `conversation_id`, `client` and `has_contents`, filtered by `agent`, `conversation`, `datapack`, `tool`, `client` and `failed=true`, `limit` 1 to 200 (50), and `before` an id, the last of the page before (400 `VALIDATION_ERROR` otherwise). `GET /calls/:id` is one call, with `args` (JSON as sent), `reply` and `cut` while its contents are kept (404 `NOT_FOUND` for no such call). `GET /settings/call-contents` is `{keep, retention_days, calls, bytes}`, what's kept now. `PUT {keep}` and `DELETE /calls/contents` (every call's contents; the calls stay) take the owner only (the admin token, remote or local access; 403 `FORBIDDEN` otherwise) and reply as `GET` does. Any credential reads them. |
| Usage stats | `GET /settings/usage-stats`, `PATCH /settings/usage-stats` | `{enabled, forced_off, by, sends, url}` (`callhome.State`; what they send is in [internal/callhome](../internal/callhome/callhome.go)); `url` is where they go while `sends`. `PATCH {enabled}` saves the web UI's setting (`call_home_enabled`); with usage stats forced off by `config.toml` or the environment it's saved, but they stay off. A missing `enabled` is 400 `VALIDATION_ERROR`. `/api/v1/status` (and `/api/v1/server`, which gives the same reply) carries the same state as `usage_stats`, and `storage`: `{used_bytes, limit_bytes, memories, conversations, knowledge, artifacts}`, how much content Meko holds, by kind, against its storage limit. |
| Sync to Meko Cloud (Meko's own) | `POST /datapacks/:id/cloud-sync/precheck`, `POST /datapacks/:id/cloud-sync`, `GET /datapacks/:id/cloud-sync`, `GET`, `PUT /settings/cloud-sync` | One of this Meko's datapacks moved to the linked Meko Cloud ([cloud.md](cloud.md#syncing-a-datapack-to-meko-cloud)); the owner only (403 `FORBIDDEN` for a client token). `precheck` is `{ok, plan, checks}`. `POST` prechecks, then answers 202 with the run `{datapack_id, datapack_name, state: syncing, done or failed, step: exporting, uploading or importing, error, precheck, web_url, started_at, ended_at, phases, upload}`; `phases` is its timeline, `[{name, started_at, ended_at}]` in order (exporting, uploading, importing, then Meko Cloud's steps as it reports them, then finishing), the last one open while it runs and the one it failed in when it fails, and `upload` is `{done, total}` bytes of the export: one that doesn't fit is `failed` with its `precheck`, and nothing is synced. `GET` is the datapack's latest run since Meko started, by id (a synced datapack is gone here; 400 `VALIDATION_ERROR` for an id that isn't a UUID), 404 without one. `error` is Meko Cloud's message, or a generic one for a failure on this computer. 409 `CLOUD_SYNC_OFF` until Cloud Sync is on (`GET`, `PUT /settings/cloud-sync {enabled}`, off by default; `PUT` is the owner's), `CLOUD_NOT_LINKED` while unlinked, `CLOUD_SYNC_UNSUPPORTED` when Meko Cloud has no import routes, `DATAPACK_SYNCING` for a second sync. While one runs, every write to the datapack is 409 `DATAPACK_SYNCING`. |
| Meko Cloud link (Meko's own) | `GET`, `PUT`, `DELETE /settings/meko-cloud` | The link Meko keeps for its extensions ([cloud.md](cloud.md)): `{set, linked, url, web_url, api_url, effective_url, effective_web_url, effective_api_url, key_hint, default_url, default_web_url}`, never the key. `PUT {url?, web_url?, api_url?, api_key?}` checks a change before saving it; a refusal is 400 `VALIDATION_ERROR` with why. A saved change's reply adds `agents: {moved: [{name, title}], left: [{name, title, url}], failed: [{name, title, error}]}`: the agents it moved back from Meko Cloud ([cloud.md](cloud.md#agents-stay-on-this-meko)). For the owner: a browser, or the admin token (`meko cloud-link`); a client token gets 403. `POST /settings/meko-cloud/sign-in {url?, web_url?, api_url?}` starts the web UI's sign-in with the browser and answers `{authorize_url}`; `POST /settings/meko-cloud/sign-in/finish {code, state}` makes a key with what Meko Cloud sent the browser back with and links with it, answering as `PUT` does. Both are the owner's too ([cloud.md](cloud.md#signing-in)). |
| Meko Cloud's datapacks (Meko's own) | `GET /datapacks`, `POST /datapacks` (Cloud while linked), and the `:id` routes below | The linked Meko Cloud's datapacks go through this Meko's routes ([cloud.md](cloud.md#meko-clouds-datapacks-on-this-mekos-routes)): `GET /datapacks` lists this Meko's rows and Cloud's (`{datapack_id, datapack_name, description, grant, created_at, updated_at, web_url}`) as one list sorted by name, one row per id, each row's `web_url` opening it (`/datapacks/<id>` here, Cloud's web app for Cloud's; only this Meko's while unlinked); a create goes to Cloud while linked, its reply's `web_url` saying where the new datapack opens; and on the `:id` routes Meko Cloud has too (describe, update, delete, provision status, agents, metrics, token savings, artifacts, conversations, knowledge files), plus `search` and `memories`, an id this Meko doesn't have goes to Meko Cloud with the link's key, which no reply holds, for any token (a browser's stays here: the web UI opens Meko Cloud's datapacks in its web app); Meko's own `:id` routes (usage, export, the maps, memory extraction) serve this Meko's alone, and `answer` writes Meko Cloud's datapacks' answers here. The routes only Meko Cloud has, sharing (`GET /datapacks/incoming-shares`, `POST /datapacks/invite-action`, `POST /share/:token/redeem`, `POST /datapacks/:id/share`, `POST .../invite/:invite/resend`, `DELETE .../invite/:invite`, `GET .../member-list`, `GET .../outgoing-shares`, `GET` and `PUT .../share-link`), are passed on while linked: 409 `CLOUD_NOT_LINKED` while unlinked, 400 `VALIDATION_ERROR` for a datapack that isn't a UUID, and 409 `DATAPACK_LOCAL` for one this Meko has. A path parameter that could name another path in Meko Cloud (`.`, `..`, or one holding `/`, `\` or `%`) is a 400 `VALIDATION_ERROR` on every route that passes on. No route takes or says a location (one sent is ignored), but Context Gaps' (above), whose list says which side, and a browser's `?location=local`, which only a web UI tab from before sends: it gets this Meko's datapacks alone, and its `:id` routes stay here. Creating in Meko Cloud takes the owner or the admin token (a client token gets 403); every other route takes any credential. Meko Cloud's own 4xx keeps its status and code; its other failures are 502 with a code: `CLOUD_NO_API_URL`, `CLOUD_UNREACHABLE`, `CLOUD_KEY_REFUSED`, `CLOUD_LIST_FAILED` or `CLOUD_CALL_FAILED`. |
| Search and memories (Meko's own) | `POST /datapacks/:id/search`, `POST /datapacks/:id/memories` | What `context_search` and `memory_add` do, on the datapack in the path: `{query, limit?, force_source?, agent_id?, conversation_id?, filters?}` and `{text, agent_id?, conversation_id?, metadata?}`, replying with the tool's reply. `filters` and `metadata` are JSON objects ([filters](#search-filters)); anything else is a 400 (`invalid_filters`, `VALIDATION_ERROR`), and `filters` on a Meko Cloud datapack is a 400 `filters_not_supported`. On this Meko's datapack the tool runs in-process as `/mcp` runs it, recorded in the call log the same way; on the linked Meko Cloud's, Cloud's MCP tool runs it (Cloud's REST API has no such routes). An error the tool replies with maps by its code: a missing datapack is a 404 `NOT_FOUND`, the tool's own failure (`*_failed`) a 500 (502 `CLOUD_CALL_FAILED` from Meko Cloud), `context_engine_unavailable` a 503, `storage_limit_exceeded` a 402 `STORAGE_LIMIT_EXCEEDED`, and the rest a 400 with the tool's code (`invalid_force_source`). `conversation_id` defaults to a fixed id. |
| Conversations | `GET /datapacks/:id/conversations`, `GET /datapacks/:id/conversations/:cid`, `PATCH /datapacks/:id/conversation-search-opt-out` | The list is most recently active first, 20 to a page (200 at most), with `first_message`, `messages`, `memories_added`; `q` matches the title or any turn. A conversation's thread is oldest first, 100 turns to a page (500 at most). Each turn also carries `calls` (Meko's own): its decision trace, the conversation's calls since the turn before (and since the conversation was created), shaped as `/usage`'s recent calls plus `read_only` (from the tool's definition), without `conversation_create` and `conversation_add_message`, and with the conversation's calls that failed before their datapack was known; matched by time as its memories are; with its `reasoning` and `plan`, they're what the UI's decision trace shows. Each turn carries the memories it produced, by time window (below). `llm_calls`, `latency_ms` and `total_tokens` are 0, and `can_index` false. |

### Which memories a turn produced

An extracted memory is its named turn's ([memory-extraction.md](memory-extraction.md)). Any other
memory is the turn's when it was saved in its conversation (a memory's `conversation_id`) after the
turn before it and no later than it, as Meko Cloud infers them. So a memory counts for a turn only when the agent records the turn
(`conversation_add_message`) after that turn's `memory_add`s; a turn recorded before them gives
them to the next turn. Turns come from the agents' own MCP calls (Kode's Meko client records
none), so the attribution depends on their order. Promoted ones are listed apart
(`promoted_memory_ids`, `promoted_memory_texts`).

Meko has one local user and no billing or sharing of its own: its `/auth` routes serve that user,
and it serves no billing summary, `/runtime-config.js` or message traces; its sharing routes pass on
to the linked Meko Cloud (above). `/me/meko-tokens` would
come with per-client keys.
