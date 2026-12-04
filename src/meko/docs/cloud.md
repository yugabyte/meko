# Meko backend: the Meko Cloud link

Meko keeps one link to Meko Cloud, or to another Meko server: the MCP URL, the web app and REST API
URLs, and the API key. While it's linked, this Meko is the way to Meko Cloud for everything on this
computer: agents and extensions still connect here, and `/mcp` and `/api/v1` send each call to Meko
Cloud unless it names a datapack this Meko has, with the key, which never leaves Meko. Kode keeps each
project's datapack there and shares projects through it; with no link, everything uses this Meko's
own datapacks. Meko owns the link: it's set in one place, checked before it's saved, and read by
every extension the same way (`internal/cloudlink`).

## Decisions

| Decision | Why |
|---|---|
| **Meko owns the link, and extensions read whether it's on** | One place to link Meko Cloud, whatever extensions are installed, rather than a key in each extension's own settings. |
| **While linked, `/mcp` offers Meko Cloud's tools and routes each call by its datapack id** ([below](#mcp-while-linked)): a call that names a datapack this Meko has runs here, and every other call (a blank id, an id this Meko doesn't have, a tool only Meko Cloud has) goes to Meko Cloud. The listings hold both sides, and nothing tells a client which side a datapack is on | Moving the datapacks already here into Meko Cloud takes time, needs an import API Meko Cloud doesn't have yet, and may meet the account's datapack limit, so many stay here for a while; they must keep working for the agents and projects that use them. Agents see one Meko of names and ids: the id is enough to route by, since both sides use UUIDs and no datapack is made here while linked. Serving only Meko Cloud's while linked, with this Meko's datapacks out of agents' view until they're moved, was the alternative; so was a second MCP server or separate tool names for this Meko's, which would make every agent pick a side. |
| **An id on both sides is this Meko's, until it's moved**: one rule says which datapacks this Meko serves while linked (`internal/memory`'s `servedWhileLinked`, asked through `ServesHere` and `ServedDatapacks`), and everything that routes or lists by it asks it: MCP's per-call routing and merged listings (`servedHere`, `localMatches`), and REST's `:id` routes and `GET /datapacks` (`inCloud`, `listDatapacks`) | An export keeps ids, so Meko Cloud can hold a datapack of the same id. Serving this Meko's copy loses nothing the user can't see; the move to Meko Cloud, when it's built, keeps ids too, so it must stop serving the copy here. Changing that one rule then moves calls, the web UI's routes and every listing together. |
| **No datapack is made here while linked**, and a blank `datapack_id` is Meko Cloud's default: MCP's `datapack_create`, REST's `POST /datapacks`, the web UI's **+** and `meko-cli create_datapack` make it in Meko Cloud | New work goes where the agents work. A blank id meaning this Meko's default would quietly split one session across two Mekos. |
| **Meko Cloud is for larger datasets**: this Meko keeps content up to its storage limit (200 MB by default, [design.md](design.md#the-storage-limit)), and a write past it says to link Meko Cloud. Meko Cloud's datapacks don't count toward the limit, so while linked new work, made in Meko Cloud, has room | Search here slows past the size it was measured at. Meko Cloud is where the user's data goes as it grows. Moving datapacks already here into Meko Cloud waits on the move described above, so until then a user at the limit deletes what isn't needed or keeps new work in Meko Cloud. |
| **Extensions reach Meko Cloud through this Meko's own `/api/v1`**: `meko token --json` says whether it's linked and its web app, never the key. A route that takes a datapack and that Meko Cloud has too serves this Meko's and passes any other id on with the key, and the routes only Meko Cloud has (sharing) are passed on by name ([below](#passing-a-request-on-to-meko-cloud)) | The key stays in Meko's secret store: no extension, agent or agent config holds it. Extensions don't record which Meko a datapack is on (Kode's projects keep only its id), so the id must route REST as it routes `/mcp`. A pass-through of every path to Meko Cloud would send a datapack made here before the link to Meko Cloud, which doesn't have it, and would make a second REST API beside this one. A Cloud-only route is named one by one, so a mistyped path never reaches Meko Cloud with the key. Replies lose the credentials no caller of a client-token route should get (below). |
| **The URLs go in `cloud.toml` beside `config.toml` (0600), and the key in the secret store** as `meko_cloud_key` ([install.md](install.md#secrets)) | `cloud.toml` is a file Meko writes itself, as `web.toml` is, so `config.toml` stays the user's. The key never sits in a file of its own outside the secret store, and never reaches a log or a reply. The CLI reads both without the server, so `meko token --json` works while Meko is stopped. `cloud.toml` existing means the link was set, linked (`linked = true`) or unlinked since. |
| **Set in the web UI (Settings › Meko Cloud, `/settings/meko-cloud`) or with `meko cloud-link`** | The page is for a person at a browser; `meko cloud-link` is for a computer without one (with local access, a headless server's web UI can't be reached from another computer). |
| **Linked by signing in with the browser, or with an API key** ([below](#signing-in)): Meko signs in to the MCP server the link names as the `@yugabytedb/meko-mcp` installer's "Sign in with browser" does (the MCP authorization spec, then `POST /api-keys`), and links with the key it makes as with a typed one | A person signs in the way they always do (Google, LinkedIn, or email and password) rather than making a key in Meko Cloud's web app and pasting it. Signing in with an email and password through Meko Cloud's own login was the alternative: it can't sign in an account that uses Google or LinkedIn. Keeping Meko Cloud's sign-in session rather than a key was another: the link's every use takes a key, and a session would need refreshing. Pasting a key stays, for a key made by hand. |
| **Only the key a sign-in makes is kept**, and a key that's replaced, or that a failed check leaves behind, stays in the account | The access token, PKCE verifier and registered client live in memory for the sign-in. Meko Cloud has no route to delete a key, so an error names a key it leaves, and the user revokes old keys in Meko Cloud's Settings. Meko Cloud decides how long a key lasts. |
| **A change is checked before it's saved**: a new server or key with an MCP `initialize` handshake carrying the key (10 s, `CheckMCP`); a web app or API URL that was typed, when it moves the API URL, by asking its `/datapacks/incoming-shares` without the key, which must answer in Meko's `{data}` or `{error: {code}}` envelope (`CheckAPI`) | A link that doesn't work isn't saved, and a mistyped API host never gets the key. No ping follows the handshake: a stateless server on the MCP Go SDK, as Meko's own is, refuses a ping that carries no protocol version. |
| **A saved key goes only where it already goes, or to Meko Cloud** (`Service.Link`): a change of the MCP, web app or API URL to another origin without the key typed again is refused, before anything is sent | Otherwise anyone who reaches the web UI could point the link at their own server and read the key off the check, or off an extension's next call. |
| **Meko Cloud's MCP URL is saved as empty**, and its web app and API URLs are worked out (`https://cloud.mekodata.ai`, plus `/api/v1`); another server's web app must be set | A server whose web app isn't known has no datapack links or sharing until it's set, which the page says. |
| **Unlink keeps the URLs and removes the key** | Linking again takes only the key. Unlinked, `/mcp` and the extensions use this Meko's datapacks again. `meko destroy` removes the key from the secret store with the client token, so none is left in the Keychain. |
| **Extensions read the link from `meko token --json`**, and are told when it changes (below) | Extensions already run it for this Meko's own MCP URL and token; one command gives them both. |
| **The server reads the link once**, at its first use, and keeps it as changes save it | Every tool call asks whether Meko Cloud is linked, and on macOS each read of the key runs a program. A key changed behind Meko's back (in the Keychain, or the secrets file) is read at the next start; `meko cloud-link` goes through the running server. |
| **Meko lists the linked Meko Cloud's datapacks itself** (`GET /api/v1/datapacks`, with this Meko's; `Service.Datapacks`), asking the link's REST API for `GET /datapacks` with the key | The web UI shows them beside this Meko's, and the key never leaves Meko. It's the REST API and key Kode's knowledge uploads and Present's decks already use with Meko Cloud. A link to another server with no web app or API URL has no API to ask, so it says to set one. |
| **Any client token can list them**, unlike the link's own routes | An agent or extension may want to know which datapacks the linked account has. The reply holds names, descriptions and grants, never the key, and the client token still can't read or change the link. |
| **Only the fields Meko shows are copied** from Meko Cloud's rows, and a route that passes a request on takes the credentials out of every reply | Cloud's rows also carry each datapack's database user and connection string (and a create's reply an MCP key), which no caller of a route that takes the client token should get. |
| **This Meko's own `/api/v1` routes act on the linked Meko Cloud's datapacks** ([below](#meko-clouds-datapacks-on-this-mekos-routes)): on a route Meko Cloud has too, a datapack id this Meko doesn't have goes to Meko Cloud, a listing holds both sides, and a create goes to Meko Cloud while it's linked. No route takes or says a location (one sent is ignored), but Context Gaps' ([api.md](api.md#context-gaps)), whose list says which side a datapack's questions are of so Kode links the page that shows them. The server makes the call with the link's key | One API for the web UI and `meko-cli`, with Meko Cloud's paths and shapes, and the key never leaves the server. The id is enough to tell the sides apart: both are UUIDs. A client never has to know where a datapack lives; each listing row's `web_url` says where to open it. Meko Cloud's REST API serves what it has a route for; it has none that searches a datapack or adds a memory with an API key, so those two use its MCP tools. A saved key goes only where the link sends it: the routes take no URL, and another Meko Cloud is set with `meko cloud-link --url --api-url`. |
| **Only `POST /datapacks` takes the owner or the admin token to act on Meko Cloud**; every other route that reaches it takes any credential the data routes take, the client token included | `/mcp` already lets the client token do all of it, so the routes give it nothing new, and extensions, which hold the client token, need them. A client creates through `/mcp`. While linked, a client token's mistyped id gets Meko Cloud's answer, as on `/mcp`, not this Meko's 404. |
| **Through `/mcp` and `/api/v1`, any credential may do anything on Meko Cloud**, deletes included, and `auth = "none"` too | The owner chose to link, and agents held the key itself before they stayed here, which could already do all of it. Per-client keys, which could scope it, aren't planned. |
| **Agents stay on this Meko** ([below](#agents-stay-on-this-meko)): linked or not, they connect to this Meko's `/mcp` with the client token, and a link change moves back the ones a Meko from before connected to Meko Cloud | Every agent, Kode and its capture use the same Meko, which sends their calls to Meko Cloud, and no agent config holds the key. |
| **When Meko Cloud fails, the listings fail**: MCP's `datapack_list` and `datapack_search` and REST's `GET /datapacks` answer with its failure, not this Meko's datapacks alone, while calls that name one of this Meko's datapacks keep working | A list that silently lacks Meko Cloud's datapacks would look whole. |
| **Forwarded calls are in this Meko's call log, marked as Meko Cloud's** (`location`, [api.md](api.md#the-call-log)) | What agents did through this Meko is on record, and on the Calls page with what they sent and got back while Settings keeps call contents ([api.md](api.md#call-contents)), with no location shown; this Meko's metrics, usage and usage stats read only its own calls, so no Meko Cloud call counts toward a datapack here, even one of the same id. Context Gaps keeps the questions of the searches it passed on, under their datapack's id ([api.md](api.md#context-gaps)), but they aren't in the usage stats either, except the marks an agent on this computer (Kode's learn step) made on them. |

## Routes and command

- `GET /api/v1/settings/meko-cloud` reads the link: `{set, linked, url, web_url, api_url,
  effective_url, effective_web_url, effective_api_url, key_hint, default_url, default_web_url}`.
  `key_hint` is the key's last four characters ("" for a key under 12, null with none), never the
  key. `PUT` takes `{url?, web_url?, api_url?, api_key?}` (a field left out is unchanged; an empty
  `api_key` keeps the saved one) and answers the same shape, or 400 `VALIDATION_ERROR` with why it
  was refused. `DELETE` unlinks.
- They take the owner: a browser, with local or remote access, from Meko's own origin, or the
  admin token, for `meko cloud-link` (`ownerOnly`); an agent's client token gets 403, so it can't
  read the link's state or redirect the key.
- `POST /api/v1/settings/meko-cloud/sign-in {url?, web_url?, api_url?}` starts the web UI's sign-in
  and answers `{authorize_url}`, where the browser goes to sign in; `POST
  …/sign-in/finish {code, state}` finishes it and answers as `PUT` does
  ([below](#signing-in)). For the owner too.
- `meko cloud-link [--url U] [--web-url W] [--api-url A] [--no-browser]`, on a terminal, asks
  whether to sign in with the browser (the default) or enter an API key (asked for with echo off;
  Enter keeps a saved one), and links; piped, it reads the key from stdin. `--off` unlinks. With a server
  running it goes through the server (admin token), so the running extensions are told;
  otherwise it saves the link itself, and they read it when they next ask. A link ends
  with `✓ Linked to <url> (key …abcd)` and what to run next. `meko status`, `start` and
  `install` show the link in their link rows (`Cloud`, the linked web app's URL, or `not
  linked`), and `meko status --verbose` with its key hint (`Meko Cloud:     linked to …`, or `not
  linked`).
- A saved change (`PUT` or `DELETE`, through the server or not) ends every browser session that
  signing in to remote access made ([below](#signing-in-to-remote-access-through-meko-cloud)).
- A saved change (`PUT` or `DELETE`) moves back the agents a Meko from before connected to Meko
  Cloud ([below](#agents-stay-on-this-meko)), and its reply adds `agents: {moved: [{name, title}],
  left: [{name, title, url}], failed: [{name, title, error}]}`. `meko cloud-link` prints a line when
  it moved any (`Moved Claude Code and Kiro CLI back to Meko on this computer; their sessions
  already running need a restart`) and one for each it couldn't (`Couldn't move Kiro CLI: <why>; run
  meko agent connect kiro`).

## Signing in

Meko signs in to the MCP server the link names (Meko Cloud's, or the one typed under *Your own Meko
server*) as the `@yugabytedb/meko-mcp` installer does (`internal/cloudlink`'s `oauth.go`):

1. **Discovery:** a `POST` of `initialize` with no credential, whose 401 names the resource metadata in
   `WWW-Authenticate`; then `/.well-known/oauth-protected-resource<path>` and the authorization server's
   `/.well-known/oauth-authorization-server` (or `openid-configuration`), for its authorize, token and
   registration endpoints and the scope. A server that has none "doesn't offer sign-in": paste a key.
2. **Registration** of a public client (`client_name` "Meko") for the redirect URI, then the browser
   to the authorize endpoint with PKCE (S256), a random `state`, the scope and the resource. Meko
   Cloud asks the person to allow access, then to sign in.
3. **The code**, back at the redirect URI, is traded for an access token with the verifier, and the
   token for a key: `POST <MCP server's origin and path, less /mcp>/api-keys {name}`, the name
   `Meko on <host name> <UTC time>`. Meko Cloud's 429 (the account has as many keys as it can), 403
   `account_not_provisioned` (a login with no Meko Cloud account, such as Google for an account made
   with email) and a 404 (a server that makes no keys this way) each say what to do.
4. **The key is linked** through `Service.Link` as a typed key: the MCP check, the save, the agents'
   move and the extensions told, as for a pasted one, pinned to the server signed in to. A check
   that refuses the key leaves it in the account, and the error names it; any other failure (the
   secret store, the data folder) is an internal error, whose log line names it.

Every request takes at most 30 s and its reply 1 MiB, and every address (the authorization server
the metadata names, its endpoints, and any redirect) must be https but one on this computer. No
error, reply or log holds the code, token, verifier or key.

- **The web UI** (`Service.StartSignIn`, `FinishSignIn`): the server registers the client and keeps
  the sign-in (its state, verifier and the link's URLs, pinned to the server it signs in to) in
  memory for 10 minutes, one at a time; a new one replaces it, and a finish with its own state uses
  it up (one with another state is refused and leaves it waiting). The key is linked to the server
  signed in to, even if the saved link changed meanwhile. The redirect URI is Meko's own address
  as the browser reached it, plus `/settings/meko-cloud/callback`: a page of the web UI, not an
  `/api/v1` route, since Meko Cloud's redirect is another site's request, which Meko's
  routes refuse to a browser (`SameSite`) and its pages don't. The page takes the code out of the address and
  POSTs it from Meko's own origin. Meko Cloud takes a remote-access `https://<host>:<port>` redirect
  URI as well as a loopback one. The registered client is kept for each server and redirect URI, so
  signing in again registers none.
- **`meko cloud-link`** does it in its own process: it listens on `http://127.0.0.1:<random>/callback`
  for 5 minutes, opens the browser (`--no-browser` prints the address only), and links with the key
  through the running server's `PUT` (or by itself), as with a typed key. A browser on another
  computer (over SSH) can't reach that callback: the address it ended on, pasted at the prompt, does
  the same. With the web UI off, signing in still works.

## Signing in to remote access through Meko Cloud

With `[web] access = "remote"` and `[web] signin = "cloud"` ([web.md](web.md#signing-in-to-remote-access)),
a browser on another computer signs in to this Meko with the Meko Cloud account it's linked to.
Meko learns one thing, whether the person who signed in owns that account, and then sets a session
cookie of its own. No Meko Cloud password or token reaches it: it uses the link's key it already
has. This is apart from [signing in](#signing-in) to link Meko, which it doesn't change.

```mermaid
sequenceDiagram
    participant B as Browser
    participant L as Meko local
    participant W as Meko Cloud web app
    participant A as Meko Cloud API
    B->>L: open https://host:7777/ (remote, no session)
    L-->>B: /signin page: "Sign in with Meko Cloud"
    B->>L: POST /api/v1/auth/signin/start {next}
    L->>L: make state + code_verifier + browser nonce (kept 10 min, in memory)
    L-->>B: URL of W/meko-signin?return_to=https://host:7777/signin/callback&state&code_challenge, Set-Cookie __Host-meko_signin (nonce)
    B->>W: open /meko-signin (signs in to Meko Cloud first if needed)
    W-->>B: "Sign in to Meko on host:7777?" Allow
    W-->>B: redirect to return_to?code&state (a single-use code, Meko Cloud's own)
    B->>L: /signin/callback page, then POST /api/v1/auth/signin/finish {code, state} (with the nonce cookie)
    L->>A: POST /api/v1/auth/meko-signin/exchange {code, code_verifier, return_to} (Bearer link key)
    A->>A: use the code up (always); check return_to, S256(verifier) = challenge, account = key's owner
    A-->>L: {same_account, email}
    L->>L: same_account: new session (cookie's SHA-256 in auth_sessions, 7 days)
    L-->>B: Set-Cookie __Host-meko_session (HttpOnly, Secure, SameSite=Lax); go to next
```

Step by step, with who does what:

| # | Who | What happens |
|---|---|---|
| 1 | The person | Opens Meko's address from another computer. |
| 2 | Browser → Meko | Meko finds no session: the web UI shows **Sign in with Meko Cloud**. |
| 3 | The person | Clicks it. |
| 4 | Browser → Meko | `start`: Meko alone makes a secret (the PKCE verifier) and keeps it in memory, and answers a link to Meko Cloud's `/meko-signin` page carrying only its fingerprint (the S256 challenge), a `state` and its own callback address. It also sets a 10-minute cookie, `__Host-meko_signin`, holding a nonce only this browser has. Meko Cloud isn't contacted. |
| 5 | Browser → Meko Cloud | Follows the link, signing in to Meko Cloud first if it isn't. |
| 6 | Meko Cloud → browser | Asks "Sign in to Meko on `<host>:<port>`?" |
| 7 | The person | Clicks **Allow**. |
| 8 | Meko Cloud → browser | Meko Cloud sends the browser back to the callback address with a one-time code for the account. |
| 9 | Browser → Meko | Back at `/signin/callback?code&state`, the page sends both to `finish`, and the browser sends the nonce cookie with them. Meko takes them only with the nonce of the browser that started. |
| 10 | Meko → Meko Cloud, directly | `exchange` with the code, the secret and the link's key. Meko Cloud uses the code up whatever happens, checks the secret against the fingerprint and the callback address, and answers whether the account that signed in owns the key. |
| 11 | Meko → browser | Yes: a 7-day session cookie, and on to the page asked for. No: "Signed in as someone else". |

The browser only ever holds the code and the fingerprint, never the secret. The code and state
travel in the callback's address, where anyone who copies it could see them (a shared screen, a
browser extension), so `finish` also needs the nonce cookie the starting browser holds: copied to
another browser, the address signs no one in. Each sign-in is used up by its first `finish`,
whatever it comes to.

What Meko does and relies on (`internal/cloudlink`'s `browser_signin.go`, `internal/server`'s
`signin.go`):

- **The callback address is Meko's own**, `https://<[web] name or the FQDN>:<port>/signin/callback`,
  and `start` refuses a request addressed to any other Host (400 `WRONG_ADDRESS`). A Host is
  whatever the client writes: taken from the request, it would let someone have a code sent to a
  site of theirs, by getting the owner to click Allow on a link they made, and finish the sign-in
  here. A link edited to another address after `start` fails at `exchange`, which compares the
  address Meko kept with the one the code was issued for.
- **Meko Cloud sends the browser back to a web UI page**, as the link's sign-in does: its redirect
  is another site's, which the browsers' checks refuse on an API route. The page POSTs `finish`
  from Meko's own origin.
- **The sign-ins waiting are kept in memory**, by `state`, with the SHA-256 of the starting
  browser's nonce, for 10 minutes, at most 32 (a new one drops the oldest: `start` needs no
  credential). A restart forgets them; the person signs in again. Each is used up by its first
  `finish`, and `start` and `finish` check the address before they use anything up.
- **Meko Cloud's contract**: its web app's `GET /meko-signin?return_to&state&code_challenge` sends
  the browser to `return_to?code&state` on Allow, `return_to?error=access_denied&state` on
  Cancel. `POST /api/v1/auth/meko-signin/exchange {code, code_verifier, return_to}` with the link's
  key answers `{same_account, email}` (the email only when it's the same account), or 400
  `INVALID_SIGNIN_CODE` for a code that's unknown, expired or used, a wrong verifier or another
  `return_to`. How Meko Cloud issues the code is its own. A Meko Cloud from before these routes
  has no `/meko-signin` page either, so the browser lands on its not-found page and never comes
  back; `start` doesn't ask Meko Cloud first. Only an `exchange` that meets a 404 that isn't Meko
  Cloud's `NOT_FOUND` says `CLOUD_SIGNIN_UNSUPPORTED` (409), as Cloud Sync says
  `CLOUD_SYNC_UNSUPPORTED`.
- **The session** is a random 32-byte cookie, `__Host-meko_session` (HttpOnly, Secure,
  SameSite=Lax, 7 days); `auth_sessions` keeps its SHA-256, its expiry, the User-Agent and the
  peer's address. Signing out deletes it and closes the extension WebSockets it opened. **Any change to the link** ends every session, and closes every WebSocket opened under one, through
  the server (the `Changed` hook) or `meko cloud-link` with no server running: the link says who
  the owner is. It also voids the sign-ins started under the link before: the waiting ones are
  dropped, and `finish` keeps a session only if the link it asked about is still the one saved
  once the session is stored (`BrowserSignInCurrent`), so a change that lands while Meko Cloud
  is being asked can't leave the old owner signed in.
- **Unlinked, nobody signs in from another computer**: `start` says `CLOUD_NOT_LINKED` (409).
  `serve` still starts and serves agents and this computer, whatever the link: a setting about
  browsers on other computers never stops the server.

## /mcp while linked

`internal/mcp`'s `cloud.go`, over `cloudlink.Service` (`CloudTools`, `Forward`; `remote.go`):

- **Which server:** each request's server is picked by the link's state: this Meko's tools while
  unlinked, Meko Cloud's tool list while linked, each call routed as below. A link that can't be read (a secret store that refused) counts
  as linked: a call that names one of this Meko's datapacks still runs here, and the others fail
  with `cloud_call_failed` and the reason in the log, rather than land in this Meko's default
  datapack or listings. A session already running keeps the tool list it read at
  `initialize`; a stateless server can't tell it of a change, so agents' sessions see a link
  change once restarted. `meko cloud-link` says so only for the agents it moved back.
- **The tools** are Meko Cloud's own, as its `tools/list` gives them (names, schemas,
  annotations), and so are the `initialize` instructions. They're read at start, after each link
  change, and again once 15 minutes old; a request before the first read waits for it up to 10 s.
  Until a read works, the tools this Meko shares with Meko Cloud stand in (not `datapack_metrics`,
  which reads this Meko's call log, nor the `project_*` tools, which Meko Cloud doesn't always
  offer) with instructions of Meko's own.
- **A call that names a datapack this Meko has runs here** (`routed`, `byDatapack`), but for the
  `project_*` tools, which are always Meko Cloud's while linked (its folders are the ones an agent
  sees there): a tool this
  Meko has that takes `datapack_id`, whose id (in any form a UUID takes, as on REST's routes) is one
  this Meko serves (`servedHere`, over `ServesHere`), runs this
  Meko's tool of that name, recorded as this Meko's call, exactly as while unlinked. Meko Cloud's
  schemas fit: this Meko's tools take Cloud's arguments and ignore ones they don't know. When the
  store can't say, the call fails with the tool's own failure code (the reason in the log), never
  sent to Meko Cloud on a guess.
- **Every other call goes to Meko Cloud as it came**, its arguments untouched, and Meko Cloud's
  result comes back as it is, its `{"error", "detail"}` replies included: a blank `datapack_id`
  (Meko Cloud's default datapack), an id this Meko doesn't have, `datapack_create`, and a tool only
  Meko Cloud has (`amp_*`), whatever datapack it names.
- **The listings add this Meko's datapacks** to Meko Cloud's reply, in the same row shape, one row
  per id (Meko Cloud's row of an id this Meko has is left out), with no word of the side:
  - `datapack_list`: Meko Cloud's rows, then this Meko's matching `query`, newest first, the whole
    cut to `limit`.
  - `datapack_search`: on the first page (no `cursor`), this Meko's matches (`query`, `name`,
    `sort`; none for `grant: "shared"`) come first, every one of them, so the page can be longer
    than `limit`. A page asked for with a cursor adds none: the cursor is Meko Cloud's.
    `meko-cli` finds a datapack by name this way.
  - Every page leaves out Meko Cloud's row of an id this Meko lists on it; one whose copy here
    doesn't match the query keeps Meko Cloud's row. A `total` Meko Cloud gave counts this Meko's
    matches too, less the rows that page left out (an id on both sides on another page is counted
    twice); a null `total` stays null.
  - This Meko's rows carry an empty `user_id`: the account's id is Meko Cloud's, and Kode takes it
    from an owner row's `user_id`.
  - An error reply or failure from Meko Cloud passes as it is: no partial list.
- **`knowledgebase_upload_file`** stays this Meko's, since only it can read a path on this
  computer: it checks and reads the file as for this Meko's datapacks (the client or admin token
  only), asks Meko Cloud's `knowledgebase_upload_document` for an upload link, posts the file there,
  and answers with Meko Cloud's `knowledgebase_document_status` reply plus `already_uploaded`.
  Meko Cloud's own tool of that name, if it had one, isn't offered.
- **One session is kept** with Meko Cloud's MCP server, with the key, and shared by every call.
  It's dropped only when it's gone (Meko Cloud says it lacks it, or its connection closed), never for
  one call's timeout or cancel, which would fail the others on it. A call is made once more only when
  Meko Cloud said it lacks the session, so it never ran; any other failure is reported, since the call
  may have run. A link change drops the session and the tool list at once, and a call or a list read
  that started under the old link can't connect it again or keep its result (each carries the link's
  generation). A call takes at most 2 minutes. The REST routes' search and memories for a Meko Cloud
  datapack use the same session.
- **A call that doesn't reach Meko Cloud** replies `cloud_unreachable`, `cloud_key_refused`,
  `cloud_not_linked` or `cloud_call_failed`, with what to do (`Link it again in Settings › Meko
  Cloud, or with meko cloud-link`). Nothing falls back to this Meko's datapacks.
- **The call log** gets a row for each call sent to Meko Cloud, `location = 'cloud'`, with its tool, datapack, agent,
  conversation, credential, outcome (Meko Cloud's error code, when it replied with one) and time;
  no counts or steps, since Meko Cloud's reply isn't read.

## Passing a request on to Meko Cloud

A route that passes a request on (`internal/rest`'s `pass`, over `cloudlink.Service.Pass`: the
routes Meko Cloud has too, for a datapack this Meko doesn't have, and the sharing routes) sends it to
the link's REST API at the same path after `/api/v1`, with its method, query, body and content type,
and the key as a Bearer token, within 30 s, and answers with Meko Cloud's status, content type and
body; no other header is passed either way. Which routes do is [below](#meko-clouds-datapacks-on-this-mekos-routes).

- **Credentials never pass:** a JSON reply loses, at any depth, every field whose name holds
  `password`, `conn_str`, `connection_string`, `ysql`, `db_access`, `db_user` or `api_key`: a
  datapack's database user, password and connection string, and an MCP server's key. Numbers and the
  rest keep their values; a reply that isn't JSON passes as it came.
- **Failures:** a 401 from Meko Cloud is a 502 `CLOUD_KEY_REFUSED` (the key is Meko's, not the
  caller's), also on a route Meko Cloud keeps for a signed-in user; a link with no API URL is a 502
  `CLOUD_NO_API_URL`, one that doesn't reach Meko Cloud a 502 `CLOUD_UNREACHABLE`, and Meko Cloud's
  own failure (a 5xx, with the message its envelope holds) or a reply over 8 MiB a 502
  `CLOUD_CALL_FAILED` rather than its reply or a body cut short, each in Meko's `{data, error:
  {code, message}}` envelope. Its 4xx passes as it came.

## Agents stay on this Meko

The agents on this computer connect to this Meko's MCP URL with the client token, linked or not
([api.md](api.md#agents)). Before agents stayed here, a link moved them to Meko Cloud with its key; a
link change now moves those back. After a change is saved (a link, a new key or URL, an unlink),
`Service.Link` and `Unlink` call their `Moved` hook, still under the change's lock so moves happen
in the changes' order and before the extensions are told. It moves back every installed agent whose
`meko` server is at the link before the change with that link's key (or on this computer, at an old
token), the way `meko agent connect` would. One at Meko Cloud with a key of its own, or anywhere
else, is the user's: it's left, and reported. The server's routes do it in `serve`; `meko
cloud-link` with the server stopped does it itself. Both hold the agents' lock (`run/agents.lock`),
and a move has `agents.MoveTimeout` (the lock's wait, then up to three runs of each agent's CLI),
which `meko cloud-link` waits out, with the checks and a minute to spare.

- **A failed move never undoes the link.** The agent is reported as failed, with why (its CLI's
  error, the key blanked), and shows as elsewhere until it's connected again.
- **A Meko linked while agents followed the link** moves them back once, at its first start where
  they stay here (`agents_on_this_meko` in Meko's settings records it, linked or not), in the
  background, under the changes' lock (`Service.MoveAgents`); a stop during it leaves it for the
  next start.
- **It edits the user's agent configs without asking**, only their `meko` server and only one Meko
  put there. Running sessions keep the old server until they restart.
- **`serve` may not see what the user's shell sees** (a service's thin PATH, or no
  `CLAUDE_CONFIG_DIR`): Meko also looks in each agent's usual folders and on the user's login
  shell's PATH, and a move it can't make is reported, never a reason to refuse the link.

## Meko Cloud's datapacks on this Meko's routes

Every client's way to Meko Cloud's REST API, through this Meko's own routes: `internal/rest`'s
`cloud.go`, over `cloudlink.Service` (`Datapacks`, `API` and `Pass` for its REST API, `Tool` for its
MCP tools on the kept session, each within 30 s but the listing's 10 s):

| Route | On the linked Meko Cloud |
|---|---|
| `GET /datapacks` | This Meko's rows and its datapacks (below) as one list, sorted by name (ignoring case), one row per id: Meko Cloud's row of an id this Meko has is left out. Each row's `web_url` opens it: `/datapacks/<id>`, this web UI's page, for this Meko's; Meko Cloud's web app for its own. Only this Meko's while unlinked, and a 502 when Meko Cloud fails. Any credential |
| `POST /datapacks {name, description?}` | `POST /datapacks` while linked; replies 201 `{datapack_id, agent_id, name, web_url}`, nothing else of Cloud's reply (`web_url`, as a listing row's, is Meko Cloud's web app, and `/datapacks/<id>` for one made here), so the web UI opens a new datapack where the server made it. Unlinked it's made here. A client token's create while linked acts on Meko Cloud and gets 403: it creates through `/mcp` |
| `GET`, `PATCH`, `DELETE /datapacks/:id`; `…/provision-status`, `…/agents`, `…/metrics`, `…/token-savings`; `…/artifacts`, `…/artifacts/:hash`, `POST …/artifacts/:hash/download-url`; `…/conversations`, `…/conversations/count`, `…/conversations/:conversation`, `PATCH …/conversation-search-opt-out`; every `…/knowledge-bases/…` route | The same route, passed on as it came (`byID`; [above](#passing-a-request-on-to-meko-cloud)), for a token; a browser's stays here (below). Meko Cloud answers what the key may do: `DELETE` only the account's own; `upload-url` gives a presigned link the file goes to from the caller, with no key; `document-status`'s `state` is `awaiting_upload`, `indexing`, `completed`, `failed`, `abandoned` or `oversized` |
| `POST /datapacks/:id/search {query, limit?, force_source?, agent_id?, conversation_id?}` | MCP `context_search` (Meko's own route: Cloud's REST API has none) |
| `POST /datapacks/:id/memories {text, agent_id?, conversation_id?}` | MCP `memory_add` (Meko's own route, likewise) |
| `…/usage`, `…/export`, `…/memory-map`, `…/search-map`, `POST …/answer`, `…/memory-extraction` | None: Meko's own, for this Meko's datapacks alone (a 404 for any other id). Context Gaps' `…/questions` routes keep the questions of Meko Cloud's datapacks here ([api.md](api.md#context-gaps)) |
| `GET /datapacks/incoming-shares`, `POST /datapacks/invite-action`, `POST /share/:token/redeem`, `POST /datapacks/:id/share`, `POST …/invite/:invite/resend`, `DELETE …/invite/:invite`, `GET …/member-list`, `GET …/outgoing-shares`, `GET` and `PUT …/share-link` | The same route, passed on (`cloudOnly`): only Meko Cloud shares. Unlinked it's a 409 `CLOUD_NOT_LINKED`; a datapack in the path must be a UUID (a 400 `VALIDATION_ERROR` otherwise), and one that this Meko has is a 409 `DATAPACK_LOCAL` (it can be shared once it's in Meko Cloud) |

- **Which side:** the id decides (`inCloud`), as on `/mcp`. A route that takes `:id` serves this
  Meko's datapack, even when Meko Cloud has one of the same id. A UUID this Meko doesn't have goes to
  Meko Cloud while it's linked, for any token, and Meko Cloud's answer comes back (its 404 or 403
  for an id it doesn't have either). Unlinked it's this Meko's 404. A browser's (local or remote
  access) `byID` routes stay here, a 404 for such an id: the web UI opens Meko Cloud's datapacks in
  its web app, so this Meko's pages never show one.
- **Only the routes listed reach Meko Cloud:** a path parameter that could name another path
  there (`.`, `..`, or one holding `/`, `\` or an escape such as `%2F`: Echo routes on the raw path,
  and nothing cleans it) is a 400 `VALIDATION_ERROR` before anything is passed on (`pass`).
- **No location:** no route takes one or says one, but Context Gaps' ([api.md](api.md#context-gaps)).
  A `?location=` or a body's `location`, which an older `meko-cli` sends, is ignored. One exception
  keeps a web UI tab from before working as it did (`staleTab`): a browser's (local or remote access)
  `?location=local`, which only those bundles send, gets this Meko's datapacks alone from the
  listing, and keeps its search and memories here. Such a tab takes every row it lists as this
  Meko's, so Meko Cloud's rows would open as local pages that 404.
- **Search and memories on this Meko's datapacks:** they run the tools in-process as `/mcp` does
  (`mcp.Call`), recorded in the call log the same way. Their reply is the tool's.
- **A tool's error reply** (`{"error", "detail"}`) maps by its code, on either side:
  - a missing datapack (`datapack_access_denied`, `not_found`) is a 404 `NOT_FOUND`;
  - the tool's own failure (a code ending in `_failed`) is a 500, or a 502 `CLOUD_CALL_FAILED`
    from Meko Cloud;
  - `context_engine_unavailable` is a 503;
  - the rest are 400s with the tool's code.
- **The arguments sent to Meko Cloud's tools:** only those listed, since Meko Cloud refuses an
  argument it doesn't know. `conversation_id` defaults to a fixed id derived from `meko-rest`, since
  Cloud's tools require one.
- **Credential:** every route takes the credential every data route does: the client token too,
  or nothing with `[server] auth = "none"`. Only a create in Meko Cloud takes the admin token
  (`meko-cli`) or a browser; an agent's client token gets 403 there.
- **Failures:** they keep the reply off 401, which the web UI reads as Meko refusing the browser.
  - Meko Cloud's own 4xx keeps its status, code and message (`NOT_FOUND`, a 409 `CONFLICT`, a 403).
  - The rest are 502s with a code:
    - `CLOUD_NO_API_URL`: the link has no API URL;
    - `CLOUD_UNREACHABLE`: Meko Cloud couldn't be reached, or its whole reply didn't arrive within
      the time limit (a refused connection, DNS, TLS, a timeout, a reply cut short);
    - `CLOUD_KEY_REFUSED`: a 401, or a 403 on the listing;
    - `CLOUD_LIST_FAILED`: any other error on the listing, with Meko Cloud's message;
    - `CLOUD_CALL_FAILED`: any other error on the other routes, with Meko Cloud's message.
  - A link that can't be read is the usual 500.

### The listing

`Service.Datapacks` asks the link's REST API (`effective_api_url`) for `GET /datapacks` with the key
as a Bearer token, within 10 s. It sends no query: Meko Cloud answers that with every datapack the
account can see, owned and shared, in one list (a `limit` would switch it to pages).

Each row keeps:
- `datapack_id`, `datapack_name` and `description`;
- `grant`: `owner` for the account's own, while any other (such as `maintainer`, `contributor` or
  `viewer`) means it was shared with it;
- `created_at` and `updated_at`.

It gains `web_url`, the datapack in the link's web app (`<web_url>/datapacks/<id>`, null when the
web app isn't known). `GET /datapacks` sorts them by name with this Meko's.

### meko-cli

`meko-cli`'s tool commands are MCP calls to this Meko's `/mcp` with the admin token
([api.md](api.md#cli)), so while Meko Cloud is linked they work on its datapacks and this Meko's, as
an agent's do: `datapacks` lists both, a name is looked up among both (`datapack_search`'s first
page), `create_datapack` makes one in Meko Cloud, and `upload` goes to the knowledge base of the
datapack's side. Their messages never say which side a datapack is on (`Deleted datapack team-notes`). `meko-cli` never
reads the key. `export` works only on this Meko's datapacks, linked or not, since its route is
Meko's own: it passes an id to `GET /api/v1/datapacks/:id/export`, and a name to
`GET /api/v1/datapacks/export?name=`, which looks it up among this Meko's alone, so an export never
asks Meko Cloud and works while it's down or refuses the key. One this Meko doesn't
have is refused (`"team-notes" isn't one of this computer's datapacks: only those can be
exported`). While linked it takes no default (`/mcp`'s is Meko Cloud's), so the datapack must be
named; it asks the link's state (`GET /api/v1/settings/meko-cloud`) only for that, and for the
note `delete_datapack` adds about the default datapack, which it leaves out while linked.

## Syncing a datapack to Meko Cloud

One of this Meko's datapacks can be moved to the linked Meko Cloud, one at a time and once:
`POST /datapacks/:id/cloud-sync`, `meko cloud-sync <datapack>`, or Sync to Meko Cloud on the
datapack's page (`internal/cloudsync`). It's all or nothing, and it's the owner's (the admin token,
or the web UI); an agent's client token gets 403.

It's **off until the owner turns on Cloud Sync** in Settings (`PUT /settings/cloud-sync {enabled}`,
saved as `cloud_sync.enabled`): until then the button isn't shown and the precheck and the sync are
409 `CLOUD_SYNC_OFF`. Turning it on doesn't link Meko Cloud; a sync while unlinked asks for the API
key, in Settings › Meko Cloud, before anything else.

Because a sync deletes the datapack here, the web UI starts one only after the owner ticks that it
moves to Meko Cloud and is deleted from this computer, and types the datapack's name, as deleting a
datapack asks; `meko cloud-sync` asks for the name too, unless `--force`.

1. **Precheck**: Meko measures the datapack (`store.SyncSize`: memories, collective ones too; the
   turns Cloud would make searchable, none when it's opted out of conversation search; its files'
   bytes, all and the largest) and asks Meko Cloud whether that fits the account's plan. The limits
   are Meko Cloud's, so they're never copied here. One that doesn't fit isn't synced, and the reply
   says which limit it's over.
2. **No writes**: the sync starts once the writes already under way have finished, and from then on
   every write to the datapack, through `/mcp`, REST or the web UI, is refused with
   `DATAPACK_SYNCING` (409; `datapack_syncing` on `/mcp`). Each of `internal/memory`'s write methods
   holds the datapack's write gate for its whole length, and the sync takes it exclusively, so no
   path around it writes. The memory extractor skips the datapack, leaving its turns queued. A sync a
   stop interrupted holds its datapack from the next start, before anything writes (`HoldSyncs`).
   Reads work.
3. **Export**: the datapack's export (format 2), whose `datapack.json` has its `placement` (project
   and folder by name, with their descriptions, or null), from one snapshot.
4. **Import**: Meko Cloud creates the datapack with the same id and makes it searchable with its own
   models: the export carries this Meko's embeddings, which Meko Cloud discards. The import id is
   saved (`cloud_sync.jobs`) once Meko Cloud has created the import and before the upload, so a sync
   a stop interrupted is picked up at the next start (`Syncer.Resume`). A stop in between leaves Meko
   Cloud an import waiting for an upload, which the datapack's next sync replaces.
5. **Switch over**: once Meko Cloud says the import is done, the datapack is deleted here. From then
   on its id isn't this Meko's, so `/mcp` and `/api/v1` send every call on it to Meko Cloud, as for
   any of its datapacks, and the sidebar shows it with the cloud icon. A failed upload or import
   cancels the import (Meko Cloud removes what it made) and leaves the datapack here as it was. When
   the cancel can't get through, or the delete here fails after Meko Cloud has it, the datapack stays
   held and its job saved, so the next start settles it. A failed run shows Meko Cloud's own message,
   or a generic one for a failure on this computer, whose detail is in the log.

Context Gaps' questions about it stay here, under its id, as for any Meko Cloud datapack: the switch
over deletes the datapack but not them.

### What Meko Cloud serves for it

These routes are the contract; a Meko Cloud without them is `CLOUD_SYNC_UNSUPPORTED` (409), and
nothing starts. All take the link's key.

| Route | Body | Reply |
|---|---|---|
| `POST /datapacks/import/precheck` | `{datapack_id, memories, searchable_turns, files, file_bytes, largest_file_bytes}` | `{ok, plan, checks: [{check, used, adding, limit, ok, message}]}`: `check` is `datapacks`, `memory_adds`, `kb_storage`, `kb_file_size` or `searchable_turns`, and `limit` -1 is none |
| `POST /datapacks/import` | `{datapack_id, size_bytes, sha256}` | `{import_id, upload_url, fields}`: a presigned upload, posted fields first and the zip as `file` |
| `POST /datapacks/import/:import_id/start` | none | 202 once the zip is checked |
| `GET /datapacks/import/:import_id` | none | `{status: waiting_upload, importing, done or failed, error, web_url}` |
| `DELETE /datapacks/import/:import_id` | none | the import cancelled, and anything it made removed |

## What extensions see

`meko token --json` carries `cloud`: whether this Meko is linked, its web app and which account,
never the key.

```json
"cloud": {"set": true, "linked": true, "web_url": "https://cloud.mekodata.ai", "account": "3f1c09a4be7d5e21", "datapack_routing": true}
```

- `account` names the linked account without giving its key away: the first 16 hex digits of the
  SHA-256 of the MCP URL and the key. A new key or server is a new account, which an extension
  tells apart even when nothing it connects to changes (Kode forgets the old account's invites).

- `datapack_routing` is always true, and only extensions from before Meko routed every datapack by id
  read it: without it they'd call `/api/v1/cloud`, which this Meko doesn't have. Current extensions
  ignore it. It stays until those releases are gone.
- An extension calls this Meko's `/mcp` (the reply's `url` and `token`) and its `/api/v1` (the same
  origin), linked or not, and links a datapack at `/datapacks/<id>` on this Meko's web UI, which
  opens a Meko Cloud datapack in Meko Cloud's web app. Both need this Meko's server running.
- `linked` true: those also work on Meko Cloud's datapacks; `web_url` is Meko Cloud's web app ("" when
  it isn't known), whose `/share/<token>` pages are the share links.
- `set` false: the link was never set.
- `set` true and `linked` false: unlinked; use this Meko's datapacks.
- `error` set (and nothing else): the link couldn't be read (a malformed `cloud.toml`, a secret
  store that refused). The rest of the reply still answers; the extension keeps the link it last
  read rather than treat it as unlinked.
- No `cloud` at all: a Meko from before the link. A Meko from before the key stayed in Meko sends
  `url`, `api_key` and `api_url` too; extensions don't use them.

After every change, once it's saved and the change's lock is released (so a slow extension holds
up neither the reply nor the next change), Meko posts `{"what": "cloud"}` to `/_meko/changed` on each running
extension's socket, with no Origin, best effort with a 5 s timeout ([web.md](web.md)); the
extension reads `meko token --json` again. A failure to reach one is logged, never the link. `serve`
posts it once at each start too: an update or a rollback restarts it under extensions that keep
running, and may change its port, token or link.
