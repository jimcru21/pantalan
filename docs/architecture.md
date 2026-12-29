# Architecture

Pantalan is a self-hosted PaaS in the same family as Coolify, Dokploy and
Tugport: push to git, get a running container behind a domain.

## Shape: modular monolith, ports & adapters

One `pantalan` binary runs the dashboard, REST API, deploy workers and the
reverse proxy. Installing it means copying one file and adding a systemd unit,
the same model as Tugport.

Inside, the code follows ports & adapters (hexagonal):

```
                 ┌─ cmd/pantalan + internal/pantalan (wiring) ────────────┐
                 │                                                       │
  HTTP ──► httpapi ──► service (use cases) ◄── ports.go: interfaces      │
             │  │         │                                              │
             │  │         ▼ calls ports, never adapters                  │
             │  │  store/sqlite  source(git)  build  runtime/docker      │
             │  │  health  proxy  sshclient  nodelink (adapters: each    │
             │  │  implements service/ports.go interfaces)               │
             │  └──► nodeinfo, publicip (read-only Node information,     │
             │       through httpapi's own Host, Docker, Events and      │
             │       PublicIP interfaces)                                │
             └──► dashboard (mounted at /: the embedded SPA from web,    │
                  behind the session gate for pages) and nodelink's      │
                  Endpoint (the Node agents'), handed in as handlers     │
                 └───────────────────────────────────────────────────────┘
```

Dependency rule: `domain` imports nothing internal. `service` imports
`domain` and may use small stdlib-only helpers with no internal imports
(such as `poll`). Adapters import `service` and `domain`, never each other.
`internal/pantalan` wires the services and the HTTP handlers from ports,
runs startup recovery and starts the background workers (ADR 0010); it
imports `domain`, `service`, `httpapi` and `dashboard`, never an adapter.
Only `cmd/pantalan` imports the adapters: it builds them and hands them
to `pantalan.Start`, as the httpapi test seam hands it fakes. This keeps
the deploy pipeline testable with fakes (`service/deployer_test.go`) and
lets each adapter be replaced on its own. Build Nodes keep the rule the
same way: `cmd/pantalan` hands `service` the installer's Node script
(`deploy.PrepareNode`) and `httpapi` the Node agents' endpoint
(`nodelink.Endpoint`, made through `Edges.NodeAgents` once `Start` has
the `NodeService`), and `pantalan agent` gives `nodelink.Agent` how it
trusts the Dashboard certificate (`dashtls.KeyPin`) and reads its Node
(`nodeinfo.AgentReader`). Small stdlib-only helpers that several
adapters share and that
import nothing internal (`execx`, `sessioncookie`) aren't adapters, and
any adapter may import them.

One exception, on purpose: the Node overview's reads skip the service
layer. `internal/httpapi` declares the small interfaces it reads through
(`NodeHost`, `NodeDocker`, `NodeEvents`, `NodePublicIP`) and imports
`internal/nodeinfo` for their value types (`Snapshot`, `DockerSummary`,
`EventLog`, ...); `cmd/pantalan` wires the `nodeinfo` implementations and
the `publicip` resolver in, and `httpapi` never builds one. There is no use case between the two:
no rule, no state and no write, only data to render, so a service port
would be a pass-through that re-declares every `nodeinfo` type. If a
read ever grows a rule (an alert, a decision a deployment acts on), it
moves into `service` behind a port. The Node's status is one:
`service.NodeReading.Status` decides it for the overview and for
`service.WatchNodeStatus`, the background check that notifies when it
gets worse, which reads the Node through the `NodeReader` port that
`nodeinfo.StatusReader` implements: the host from the sampler, and
Docker at most once a minute, since each read is several Engine API
calls. It checks each added Node too, by the same rule on what the Node
agent reads of it (`NodeService.Status`), with "can't be reached" as
one more, worst, level while its Node agent isn't connected; its
Notifications are limited to one an hour for each level
(`NotificationService.NotifyFailure`). An added Node counts as can't be
reached only after 2 minutes, the time its Node agent has to connect again
after either end restarts, and only can't be reached notifies again, each
hour, while it lasts.

## Deploy pipeline

`service.Deployer` runs a zero-downtime (blue-green) swap:

1. **queued**: `Start` records the deployment and enqueues it, with the
   App's Source as it is then (build type, repository, Dockerfile
   settings; an Image's reference is the ref). `Redeploy` replays the
   earlier Deployment's Source at its commit or digest. `Rollback` reuses
   a successful Git Deployment's verified image and records the target
   Deployment's ID. Every new Deployment takes the App's health settings
   at queue time.
2. **building**: for an Image, pull it: `Runtime.Pull` gives every
   docker command a throwaway `--config` directory, removed afterwards,
   so the Node's own Docker config is never read or written. With a
   registry login, `docker login` reads the password on stdin, never
   its arguments; the App's login is used only while its Source is an
   Image on the same registry as the reference pulled, so a rollback to
   an image on another registry pulls anonymously. The pulled image's
   repo digest is the Deployment's revision (its `commit`); the image is
   tagged `pantalan/<app>:<deployment>` and the source reference untagged,
   so deleting the App frees the disk. A Git rollback verifies the exact
   image on the assigned App Node, trying the Build Node's registry if
   needed; it never fetches Git. Otherwise fetch the exact ref into
   `$DATA/builds/<id>`, then build an image with the Deployment's build
   type: `dockerfile` runs `docker build`; `railpack` runs `railpack
   prepare`, which writes a build plan outside the checkout, then `docker buildx build` with the plan and the Railpack
   frontend (`BUILDKIT_SYNTAX`). Both build types see the App's env
   vars, all of them, as build secrets, never build arguments (ADR 0018):
   their names on the command lines (Railpack's `--env NAME`;
   `--secret id=NAME,env=PANTALAN_BUILD_SECRET_<i>` for both, so the
   App's value wins even for a name Pantalan's own environment has, while
   docker itself runs with Pantalan's), their values in the processes'
   environment only, and a sha256 of the values as a build argument, so a
   changed value rebuilds the layers that use it: Railpack's
   `secrets-hash`, and a Dockerfile build's `PANTALAN_ENV_HASH`, which
   rebuilds the steps after `ARG PANTALAN_ENV_HASH` in a Dockerfile that
   declares it. A Dockerfile reads a secret with
   `RUN --mount=type=secret,id=NAME,env=NAME`. A Railpack build also
   passes `--build-arg cache-key=<App ID>`, so its cache mounts (package
   managers, framework caches) are the App's own: no App's build reads
   what another App's build cached, a renamed App keeps its cache, and a
   deleted App's is left to BuildKit's own cleanup. No `github-token`.
   With a ready Build Node the same commands build there instead (see
   Builds on the Build Node). Every build ends by logging `==> the build
   took <duration>`, wherever it ran.
   The building stage (the fetch and build, or the pull) has an hour,
   the Deployer's `BuildLimit` (tests set a short one; there is no
   setting): one still running then is stopped through its context,
   which kills the docker CLI and so the build on the Build Node too, and
   the Deployment fails with `the build took longer than 1h, its time
   limit`, its Notification sent and its build directory removed as for
   any failure. Time queued doesn't count, in the queue or for a turn on a
   Node: a build's wait for its turn on the Build Node behind a Node
   refresh or a replacement of the pinned containers, or a Deployment's
   for its turn on its added App Node behind a Node refresh. The limit and
   the took line both read the time worked from the Deployment's turns
   (`DeploymentTurns`, see Turns on a Node), which leaves those waits out.
   The Admin can cancel a Deployment while it is queued or building
   (`Deployer.Cancel`). A building one is stopped through the same
   context as the limit, with its own cause, so its build stops on the
   Build Node too, but it ends **cancelled**, not failed: its log ends
   `==> cancelled by the Admin`, no Notification is sent, and its build
   directory is removed. A queued one is marked cancelled at once and
   skipped when the queue reaches it, so it has no log; one the queue has
   reached, waiting for an Upgrade or its App Node's Node agent, stops
   waiting and ends as a building one does. Once starting, a
   cancel is refused (409); a cancelled Deployment is final, so startup
   recovery leaves it alone.
   A `https://github.com/owner/repo` whose owner has an installed GitHub
   Connection is fetched with a fresh installation token, which reaches
   git only through its environment (`GIT_CONFIG_*`, as an
   `http.https://github.com/.extraHeader`), never its command line or
   `.git/config`.
3. **starting**: pick the port (the App's, else its `PORT` env var, else
   the image's single exposed port, else 3000; several exposed ports fail
   the deployment), record it on the deployment, create the Project's
   network `pantalan-<project id>` (label `pantalan.project`) if it is
   missing, and run the new container next to the old one, on that network
   under the App's Internal name, with `PORT` set unless the App's env vars
   set it, and each of the App's Volumes that isn't removed mounted (see
   below). Startup recovery looks the container up on the recorded port.
   Deleting the Project removes the network.
4. Health-check the replacement directly on its App Node. An explicit
   readiness path requires a direct HTTP GET returning 2xx without
   redirects. With no path, a serving Domain (on or off, checked after
   the build) uses the ordinary HTTP probe: follow redirects and accept a
   final status below 500. With neither, wait 5 s and check the container
   is still running; HTTP timing settings do not apply. An HTTP check
   tries immediately and retries at a one-second cadence. It can succeed
   during the startup grace period (default 0 s); it has until grace plus
   timeout (default 60 s), with each request limited to 5 s and the
   remaining budget. An observed container exit or restart fails the
   check, even during grace. A replacement gets the App's Internal name
   only after passing. On failure, remove it; the previous Deployment
   keeps serving.
5. **live**: route each of the App's serving Domains that's on, as they are now, to the new container (and each redirect that's on to its target),
   which leaves no route to the previous one, then mark the previous
   deployment **superseded** and remove its container. Last, delete the
   files of each Volume that was removed when the new container started
   and still is.

Deployments of the same app are serialised. Different apps build in parallel,
up to `PANTALAN_WORKERS` at a time.

Adding, changing or removing a Domain (`AppService.AddDomain`,
`UpdateDomain`, `RemoveDomain`) re-routes at once through
`Serving.ChangeDomains` (see App Nodes): each serving Domain the App has then serves the
live Deployment, each redirect answers a 308 to its target (a serving
Domain of the same App, so redirects never chain; over `https://` when
the target has a Certificate, else `http://`), and one removed or
turned off gets no route, so the proxy answers it 404 like an unknown host.
A Domain that's off stays in the store, so its hostname stays the App's.
Go-live, recovery and that change hold the same lock in `Serving`, and
read the Domains under it, so a Deployment that was building during the
change goes live on the Domains the App has at go-live. The checks that
refuse an edit (a DNS conflict, an unusable Origin CA, a redirect target)
run before it is stored. An App with no Domain is private: it is
routed nowhere.

An App's Volumes (`AppService.AddVolume`, `UpdateVolume`, `RemoveVolume`)
take effect on its next Deployment, rollbacks included: the Deployment
mounts each Volume as it was when the Deployment started running. A
Volume's files are in the named Docker volume
`pantalan-<app id>-volume-<volume id>`, so a new path, App name or Project
keeps them; when that volume is empty, Docker fills it with the image's
files at the path. Because the old and the new container run side by side
until go-live, both mount the same Volume for a moment. Removing a Volume
only marks it: the next Deployment leaves it out, and once that Deployment
is live and the old container is gone, its volume and its record are
deleted (one Docker can't remove yet waits for the next go-live). Until
then the Admin can undo the removal, and a failed Deployment deletes
nothing. Changes and that deletion hold one lock (`Deployer.ChangeVolumes`),
so an undo is never lost. A path must be absolute and clean, of letters,
digits and `. _ - @ + ~` (`--mount` reads a comma as another option),
outside `/proc`, `/sys` and `/dev`, and must not overlap another Volume of
the App. Deleting an App removes its Volumes' volumes, each removal
succeeding when the volume is already gone. An Admin can take a Volume Backup
of all active Volumes together. The App is stopped only for encrypted capture
on its App Node. Pantalan signs and uploads the capture to S3 after handling
the App's prior run state, and records protection only after S3 confirms.
Unresolved staging blocks a new capture or App deletion, not ordinary App
operation. Retrying transfers the same capture without downtime. Deleting
history never removes an S3 object; the bucket's lifecycle owns retention.

### Startup recovery

`Deployer.Recover` runs once at startup, after the store is open and before
the queue starts, so a restart never leaves a deployment stuck:

- **building** and **starting** deployments are marked **failed** with
  `interrupted by restart`; the container is removed (by its
  `pantalan-<app>-<deployment>` name, since the ID is recorded only once the
  run finishes) and `$DATA/builds/<id>` is deleted.
- **queued** deployments are re-enqueued, oldest `created_at` first.
- Each **live** deployment's upstream is re-read from Docker
  (`Runtime.Upstream`, i.e. `docker port`), saved if it changed, and its
  route restored. If Docker can't say, the stored upstream is kept. One on
  an added App Node waits for its Node agent to connect (see App Nodes).
  That rebuilds where each App's Domains are served (`Serving`, see
  App Nodes), which `CertificateService.Recover` and then
  `DNSService.Recover` follow.

Only then does `serve` ensure the TLS certificate, prune expired sessions
and start the daily maintenance tick, and last start the Node sampler, the
queue and the listeners.

The Template Setup worker picks up pending Setups after Deployment recovery.
Each Setup stores the resolved plan and reserves IDs for all Apps, Databases,
Volumes and first Deployments before writing resources. Committed resources
are found only by those IDs, never by name. All Apps and Databases are written
in one transaction with the checkpoint and removal of credentials from the
Setup plan. Every resource must be provisioned and every Database running
before the first Deployment can be admitted.
Checkpoints make the created resource links visible and distinguish a deleted
resource from one not created yet. A full Deployment queue blocks the current
admission without creating a queued row; earlier admissions stay intact.
Admission holds its worker until the durable Deployment row exists. If Pantalan
stops after that row commits, ordinary Deployment recovery takes the queued row
and Setup records that App's admission without enqueueing it again.

## Dashboard listener

One HTTPS listener on `PANTALAN_DASHBOARD_ADDR` (default `:8443`) serves the
Dashboard, `/api/v1`, `/webhooks/github` and `/healthz`. The app proxy keeps
its own plain-HTTP listener on `PANTALAN_PROXY_ADDR` (`:80`), and an unknown
host there, the Node's bare IP included, gets a 404. It also listens for
HTTPS on `PANTALAN_PROXY_TLS_ADDR` (`:443`, TLS 1.2 or later), serving each
Domain whose Certificate is issued; any other hostname fails the handshake.
If that address can't be bound, `serve` logs it and goes on with HTTP only:
no Certificate is requested, every Let's Encrypt Domain shows failed, and
none is sent to HTTPS. `serve` binds it before the Certificates start.

- Certificates come from Let's Encrypt through autocert
  (`internal/letsencrypt`): one manager per authority, files in
  `$DATA/certs/<authority>/` (ADR 0006), no contact email. A Domain that's on
  with a Let's Encrypt authority is requested in the background when it is
  added or changed, and at startup unless its Certificate is on disk;
  `service.CertificateService` keeps how each stands, in memory only; one on
  disk is issued at startup however near its expiry, which the daily tick
  judges. Only tls-alpn-01 is answered, on the HTTPS listener: autocert
  would try http-01 after a failed tls-alpn-01 in the same request, two
  failed validations, and the retries (5 minutes doubling to an hour, at
  most 4 an hour) must stay under Let's Encrypt's 5 per hostname per hour.
  `expires_at` is the served Certificate's, so it is there whatever the
  status while one is served, and the Dashboard links over `https://` by
  it. Switching a Domain between the two authorities serves the old
  Certificate until the new one is issued; none or off stops HTTPS at once
  but keeps the files, which switching or turning back reuses; removing the
  Domain, or deleting its App, deletes its files under both authorities.
- Once a Domain's Certificate is issued, plain HTTP on it gets a 308 to
  `https://` on the same host, path and query. The proxy asks `CertificateService.Lookup` at each
  request, so this starts as the Certificate is issued, with no redeploy.
  Lookups never wait on an App Node: the lock they take guards only what
  is in memory, and is never held while an App Node, the disk or
  Cloudflare is asked. Work on one hostname's files runs in order, work on
  others doesn't wait for it, and an answer counts only if the Domain
  hasn't changed meanwhile. So an App Node that is connected but doesn't
  answer delays only its own Domains, and removing a Domain, turning it
  off or leaving an authority stops HTTPS at once, its files deleted
  after.
  No HSTS: a staging Certificate, or going back to none, would lock
  browsers out.
- The Dashboard Domain (`service.DashboardDomainService`, a single-row
  `dashboard_domain` table) is one more hostname on the first Node's
  proxy: `Router.ServeDashboard` routes it to the Dashboard's handler
  (`proxy.Proxy.Dashboard`, the Dashboard listener's), over HTTPS only;
  plain HTTP there always gets a 308, Certificate or not.
  `CertificateService` tracks it as a Let's Encrypt Domain on the first
  Node (`TrackDashboard`), so `Lookup`, `Requested` and so `HostPolicy`
  know it, with the same retries, expiry check and Notifications. SQLite
  triggers keep it and the Apps' Domains apart, case aside. Changing or
  removing it drops the old hostname's route and Certificate files, and
  keeps the old hostname in `former_dashboard_domains`, so the Dashboard
  can list the GitHub Connections still sending pushes there. A GitHub
  Connection's webhook verifies TLS (`insecure_ssl: "0"`) only when its
  URL's host is the Dashboard Domain with a Certificate served
  (`CertificateService.DashboardServed`). The admin tools' listener serves
  the Dashboard Domain's Certificate for that SNI, the Dashboard certificate
  for any other. The Dashboard listener itself is unchanged.

- `dashtls.RedirectPlainHTTP` peeks at each connection's first byte: a TLS
  handshake (`0x16`) goes on to `http.Server.ServeTLS`, anything else is
  answered with a 308 to `https://<host>:<port><path>`. No HSTS.
- The certificate is a self-signed ECDSA P-256 leaf in `$DATA/tls/`
  (`cert.pem`, `key.pem` at `0600`), written atomically. `serve` generates it
  when missing and serves it through `GetCertificate` from an atomic
  pointer, so renewal (checked at startup and daily, with fewer than 30 days
  left) swaps it without a restart. Renewal keeps the private key, so the
  Node agents, which trust the key (see Node agent), keep trusting the
  renewed certificate. `pantalan tls regenerate` makes a new key, and
  only rewrites the files; the service picks them up on restart.
- The fingerprint (`SHA256:AB:CD:…` over the DER) is how the Admin tells the
  real certificate from a man in the middle: `pantalan tls fingerprint`, and
  the service log at startup and renewal.

## Dashboard

The Dashboard is a single-page app in React, Vite and TypeScript
([ADR 0003](adr/0003-react-spa-dashboard.md)), with its source in
`web/app`. Everything it shows and does goes through `/api/v1`, the API
automation uses too, with the session cookie as its credential. React
Router routes it in the browser, TanStack Query fetches, caches and polls
(its intervals pause while the browser tab is hidden), Tailwind and
shadcn/ui components style it, and Recharts draws the sparklines.

- **Build and embedding.** `make web` (`vite build`) writes `index.html`
  and content-hashed files under `assets/` into `web/dist`. `web/dist` is
  gitignored except for a placeholder, and package `web` embeds it with
  `//go:embed all:dist`, so `go build` and `go test` work without Node:
  without an `index.html` the binary serves a "frontend not built, run
  `make web`" page in its place. `make build`, `deploy/release.sh` and CI
  build the frontend first, installing with `npm ci --ignore-scripts`.
- **Serving.** `internal/dashboard` is mounted at `/`, behind `/api/`,
  `/webhooks/` and `/healthz`. `/assets/<file>` is a hashed asset, served
  to anyone with `Cache-Control: public, max-age=31536000, immutable`; a
  missing one is a 404, never a page. The build writes a brotli copy
  (`<file>.br`) beside each JS and CSS file, sent with
  `Content-Encoding: br` to a request that accepts `br` and with
  `Vary: Accept-Encoding` either way. Every other path is a page:
  - `/login` serves `index.html` to anyone. A visitor with a live session
    gets a 303 to `/`.
  - Any other page without a live session gets a 303 to
    `/login?next=<path and query>` before any app code loads, and a cookie
    naming an ended session is cleared. The SPA sends any API 401 to the
    same address, and sign-in goes on to `next` when it is a path on this
    origin.
  - A page with a live session gets `index.html`, and the SPA routes it,
    including its own "not found".
  - `index.html`, every `/api/` response and the redirects are `no-store`.
- **Headers.** Every Dashboard response carries
  `Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self' https://github.com` (connecting GitHub posts a GitHub App's manifest to github.com),
  `X-Content-Type-Options: nosniff` and `Referrer-Policy: same-origin`. So
  `index.html` has no inline script or style, there is no eval, and nothing
  may inject a `<style>` element, which rules out CSS-in-JS and shadcn/ui's
  chart wrapper. React's `style` prop is fine: it writes through the CSSOM.
- **API types.** The TypeScript types of the API's responses are generated
  from the Go structs with `tygo` (`make types`, configured in `tygo.yaml`)
  into `web/app/src/api/generated`, and CI fails when they are stale.
  The streams' event names and `done` reasons are generated the same
  way (`internal/httpapi/stream_events.go`), so a rename on either side
  fails the SPA's type check.
- **Template review.** Project → Add → Templates → Deploy opens a read-only
  review. `POST /api/v1/projects/{id}/templates/{slug}/review` takes no body
  and uses the same-origin session check. It returns the existing Project,
  the accepted release identity (`repository`, `tag`, `sha256`), the Template
  `slug` and `revision`, declared resources and inputs, and eligible App
  Nodes. It does not write resources, generate credentials, or queue
  Deployments. Refreshing the Catalog does not replace an open review.
  A confirmation must compare `TemplateReviewIdentity` against the accepted
  snapshot and read the full declaration with `CatalogSnapshot.TemplateDefinition`;
  the `TemplateReview` projection is not a resource definition to apply.
  `TemplateReviewDraft` in `web/app/src/projects/TemplateReview.tsx` holds
  unsaved choices as strings keyed by declaration input name, including App
  Node IDs; an empty string means unset. It discards the draft when the
  Admin leaves the review.
- **Template Setup.** Review offers confirmation only when Pantalan can apply
  the whole declaration. This version supports Image Apps, their Volumes and
  Domains, internal HTTP readiness, and Databases. App settings can use a
  fixed value, a declared input, an HTTPS origin or a generated credential.
  Apps and Databases can share an App Node input or use separate inputs.
  A v1 connection URL is an explicit secret input: use the Database's
  Internal name shown in the review, and update the URL if you correct its name.
  `POST /api/v1/internal-name-preview` takes `name` and returns the
  `internal_name` the ordinary workload rules derive from it.
  `PUT /api/v1/projects/{id}/template-setups/{setup}` confirms the review,
  taking its existing `identity`, the draft `inputs`, and optional `names`
  keyed by declaration name for Databases and Apps without a declared name
  input. For one App, `name` is also accepted instead of `names`. `setup` is a client-generated
  UUID; repeating it in that Project with the same identity returns the
  original Setup, including after a Catalog refresh. The Dashboard keeps the
  unresolved UUID in the tab so a reload can reopen the accepted Setup without
  saving the draft or recovering its one-time values. `extra_env` supplies a
  list of additional Env vars and secrets per declared App; names must be
  unique and cannot replace Template settings. The first accepted reply alone
  includes generated recovery values. Save them immediately; Pantalan keeps
  only the workload hashes. A stale new confirmation requires fresh review
  and has no side effects. Pending work continues without the Dashboard.
  `domain_options` is keyed by declared hostname input.
  It accepts `certificate_authority` and `replace_dns_record`. To approve a
  replacement, send `replace_dns_record: true` and the `dns_conflict_token` from
  that hostname's latest conflict response. A changed record set requires new
  approval. If it changes after acceptance, resolve the conflict in the App’s
  Domains before resuming the Setup. Confirmation checks and reserves hostnames
  before creating resources; the worker creates all Domains before it queues
  any first Deployment.
  If a Database fails to start, repair it through its ordinary Database page
  and resume the Setup. Pending Setups recover after restart, and a Setup
  blocked on a Database that is now running can resume at startup.
  Public DNS and Certificates follow the normal Domain workflow and never
  gate internal Deployment health. The Setup page shows both separately.
  The Project’s **Template Setups** list and each Setup page show created
  resources, blockers and each App’s first Deployment. A blocked Setup can be
  resumed or abandoned without deleting resources. Setup completes when all
  first Deployments are queued; each ordinary App owns its own Deployment
  status, logs and retry.
- **Development.** `make web-dev`, or the compose stack's `web` service,
  runs Vite with hot reload and proxies `/api` to Pantalan. Vite serves
  `index.html` for every path, so the page gate and the CSP don't apply
  there.

Auth surfaces on the one listener:

| Route | Session cookie | Admin Token (bearer) | Other |
|---|---|---|---|
| Dashboard pages | `/login`: not needed; any other page: a live session, or a 303 to `/login?next=…` | no: a request with an `Authorization` header gets 401 | `/assets/…` needs nothing |
| `GET /api/v1/login-info`, `POST /api/v1/sessions`, `POST …/sessions/authorize` | no | no | Password challenge and CLI Enrollment or Sign-in recovery code authorization |
| `POST …/sessions/verify`, `POST …/sessions/confirm` | only for Account settings setup | no | A challenge bound to an Account session also requires that session's cookie |
| `GET` and `DELETE …/sessions/current` | `GET` requires a live session; `DELETE` ends it if present | no | Session check and sign-out |
| `PUT …/sessions/current/password`, `POST …/sessions/current/authenticator`, `POST …/sessions/current/recovery-codes` | yes, a live session | no | Account actions also require the current password and authenticator code |
| the rest of `/api/v1/…` | yes, behind `http.CrossOriginProtection` (a cross-origin unsafe request gets 403) | yes, from any origin | an `Authorization` header is judged alone, whatever cookie comes with it; no credential, a wrong token or an ended session gets 401 |
| `/webhooks/github` | no | no | HMAC signature: a GitHub App's delivery with its Connection's webhook secret (no Connection: 401), any other with `PANTALAN_WEBHOOK_SECRET` (empty: 401) |
| `/healthz` | no | no | none needed |
| the admin tools' port (`PANTALAN_ADMIN_TOOLS_ADDR`) | yes, a live session | no: a request with an `Authorization` header gets 401 | a separate origin; the session cookie is stripped before the tool |

- The sign-in screen talks to `internal/httpapi/sessions.go`, and every
  rule behind it is `service.AdminService`'s. `GET /api/v1/login-info`
  returns `hostname`, `address` (the `ip:port` the browser reached) and
  `admin_exists`. `POST /api/v1/sessions` takes `{"username", "password"}`
  and answers 202 with `{challenge, next}` (`totp` or `enrollment`), never
  a cookie. `POST …/sessions/authorize` takes the challenge and an
  Enrollment (`enrollment`) or Sign-in recovery (`recovery`) code and
  returns a new setup challenge, the QR URI and the manual key. A Sign-in
  recovery code is spent on authorization and cannot sign the Admin in.
  `POST …/sessions/verify` takes a challenge and authenticator code. A full
  sign-in answers 204 with a new session cookie, ending any session that
  browser already had. Setup answers 200 with ten one-time recovery codes
  and a new challenge. `POST …/sessions/confirm` takes that challenge and
  safekeeping confirmation, activates the authenticator and answers 204:
  enrollment and recovery still require a fresh sign-in. Account
  replacement keeps only the initiating session. Unsafe session routes
  are behind `http.CrossOriginProtection`; stale or superseded challenges
  get 409. A wrong username and a wrong password get the same 401 and
  message. With no Admin, the screen shows the `admin create` command
  instead of the form, and sign-in gets 403. `DELETE
  /api/v1/sessions/current` ends the browser's session, if any, and
  answers 204 clearing the cookie. `GET /api/v1/sessions/current` answers
  200 with `{"username"}` (the Password panel's hidden username field for
  password managers) while the cookie names a live session and 401 once
  it doesn't, with `AdminService.CheckSession`, so checking never extends
  the session. Only a live session reads the username: `login-info`
  never names it.
- `service.AdminService` issues a `crypto/rand.Text()` token per sign-in
  and stores only its SHA-256 hex in `sessions`. The cookie, which
  `internal/sessioncookie` sets, reads and clears for both `httpapi` (which
  issues it) and `dashboard` (whose page gate reads it), is
  `__Host-pantalan_session; Path=/; Secure; HttpOnly; SameSite=Lax`, with
  no expiry: the server ends a session after 1 h idle or 24 h in all.
  Lax, so GitHub's cross-site redirects back to the Dashboard (connecting
  GitHub, installing its App) arrive signed in; cross-site POSTs still go
  without it, and every GET only reads.
  `last_seen_at` is rewritten at most once a minute. Nothing is cached in
  memory, so `admin reset-password` (which deletes every session) signs the
  browser out on its next request. Every page behind sign-in checks
  `GET /api/v1/sessions/current` every 30 s while its tab is shown, and
  again as soon as a hidden tab is shown, so an open page goes to sign-in
  within a minute of a reset even when it polls nothing (the env editor, a
  finished Deployment). The check doesn't extend the session. At most 20 sessions exist: a new
  sign-in evicts the oldest. Expired sessions are pruned at startup and on
  the daily maintenance tick that also checks TLS renewal.
- Sign-in throttling: password and second-factor failures share one
  counter, whatever username was submitted (unknown usernames verify against
  a dummy hash). Account password and authenticator proofs share it, too.
  Five failures are free; then the next attempt waits 1 s after the last
  failure, doubling to 15 min. A throttled attempt gets 429 with
  `Retry-After` and doesn't add to the count. Admission and reservation of
  a password attempt share one SQLite write transaction. Password proof
  alone does not clear the counter; a successful second factor or setup
  authorization does. An invalid Account proof is a 400 field error, not
  a 401 sign-out.
- At most 2 Argon2id hashes run at once, shared by sign-ins and Password
  changes; one that can't get a slot within 5 s gets 503 with
  `Retry-After: 5` and isn't counted. A hash
  whose PHC parameters differ from the current ones is replaced at the
  next successful sign-in; a sign-in that finds another sign-in's rehash
  in its place checks the password against it once more, rather than
  taking it for a reset.
- Log streams (`internal/httpapi/stream.go`) and the Notification stream
  (`GET /api/v1/notifications/stream`, a bare `changed` event each time
  the Notifications change, which the bell reads them again on) are
  Server-Sent Events over either credential. A stream opened with the
  cookie re-checks its session every 60 s with
  `AdminService.CheckSession`, which, unlike
  `Authenticate`, doesn't count as activity, so an open stream never keeps
  a session alive; it ends within a minute of a sign-out, an expiry or a
  reset-password, and the browser's reconnect then gets 401. An
  `EventSource` can't read the status of a refused reconnect, so the SPA
  asks `GET /api/v1/sessions/current` why: a 401 says "Signed out, reload
  to sign in", a live session that the server refused the stream itself
  (a 404 or 400), and no answer that Pantalan can't be reached; for the
  Notification stream only a 401 matters, and goes to sign in. Streams
  also end when the service shuts down. The dashboard listener has no write
  timeout, so a long stream is fine.

### Deployment Log

A Deployment's output, from the fetch to go-live or failure, is a file per
Deployment under `logs/` in the data dir, written by the Deployer.
`GET /api/v1/apps/{id}/deployments/{deployment-id}/log` serves all of it as
plain text; `…/log/stream` streams it:

- each event is a chunk of whole lines, and its `id` is the byte offset in
  the file after it, so a reconnect's `Last-Event-ID` resumes exactly;
- a first connect replays the last 256 KiB from a line start, after an
  `omitted` event (data and id: the bytes left out) when it skipped any;
- it follows the file (polled every 250 ms) while the Deployment runs,
  then sends `done` (data: the final status) and ends;
- if the Deployment is deleted with its App while the stream follows it,
  `done` says `deleted`: an event rather than a dropped connection, whose
  reconnect would get a 404 that `EventSource` can't tell from a 401.

ANSI escape codes are stripped and `\r` line ends become `\n` on the
server, in both forms. The older `GET /api/v1/deployments/{id}/logs`,
kept for scripts, serves the file byte for byte as written, as it always
has.

### App Log

What the live Deployment's container writes to stdout and stderr is the
App Log. `service.AppLogs` finds the App's live Deployment and follows its
container through the `service.ContainerLogs` port, which
`nodeinfo.Docker.FollowLogs` implements with the Engine API's
`containers/{id}/logs` (`follow`, `timestamps`, `tail=200` or `since`),
splitting its multiplexed stdout/stderr frames apart.
`GET /api/v1/apps/{id}/log/stream` streams it, ANSI stripped as above:

- each event is one line, stdout and stderr alike, and its `id` is
  `<deployment-id>@<unix-nanoseconds>` (Docker's timestamp of the line), so
  a reconnect's `Last-Event-ID` follows on with `since` from there;
- a first connect starts with the last 200 lines;
- when the container stops while its Deployment is still live and the
  App is running, Docker restarts it and the stream follows it again
  (after 1 s, from the last line sent);
- once the Admin stopped the App (its run state is `stopped`; Docker
  leaves a container stopped with `docker stop` stopped) the stream
  sends `done` with data `stopped` and ends; the Dashboard follows it
  again after Start or Restart;
- once the Deployment isn't live any more (a new one replaced it) the
  stream sends `done` with data `replaced` and ends; a reconnect whose
  `Last-Event-ID` names an earlier Deployment gets the same;
- an App with no live Deployment gets `done` with data
  `no-live-deployment` at once. These endings are events rather than HTTP
  errors, because `EventSource` can't read a status: the Dashboard can
  only say a refused stream was refused.

### App Usage

`GET /api/v1/apps/{id}/stats` answers the memory and CPU of the App's
live Deployment's container, found by its `pantalan.deployment` label,
in the Database Usage's shape and read the same way (see Databases). A
container without a memory limit reports the Node's memory as its limit.
It is a 409 when the App has no live Deployment or its container isn't
running.

### Usage history

The **Usage** of Apps and Databases (see GLOSSARY.md) is kept in the
SQLite file for 7 days (ADR 0011), in the `usage_points` table: one row
per App or Database per minute, keyed by its ID and the minute, never by
container, so the history goes on across Deployments, renames and
Project moves. A row holds the CPU (CPUs used, on average over the
minute; empty on a container's first read) and the memory used and its
limit (the container's, or the Node's memory without one) at the read.
The Node has a row a minute too (subject `node`: CPU as the busy share
of all its CPUs, averaged over the host sampler's samples of the minute,
the highest memory used, and the 1-minute load at the last sample), and
so does each disk the Node health panel shows (subject `node:` and its
path: used and total bytes, at the last sample). The sampler stamps each
sample with its time, so the collector picks the minute's out of the
10-minute ring, which stays as it is. An App's row also holds its **Traffic** (see GLOSSARY.md): requests,
those answered 5xx and their p95 in ms, empty while the App has no
Domain routed. A Database's row also holds its open connections and the
bytes its data takes, from one query a minute in its container through
`Runtime.Exec` (ADR 0008): `service.DatabaseUsageCommand` (PostgreSQL:
client backends in `pg_stat_activity` and `pg_database_size` summed;
MariaDB: `Threads_connected` and data plus index length from
`information_schema`; Redis: `connected_clients` and, as its data is in
memory, `used_memory` beyond `used_memory_startup` from `INFO`; the
query's own connection left out), parsed by
`service.ParseDatabaseUsage`. A failed query is logged, not notified,
and leaves both empty; one exec costs about 70 ms of the Database's CPU,
so it runs every minute.

The proxy counts the Traffic (`proxy.Proxy.TakeTraffic`, on the
`Router` port): each route carries its App, so all the App's Domains,
and a route replaced by a new Deployment mid-minute, count together. A
redirecting Domain, plain HTTP sent to HTTPS and an unknown host are
answered before that and add nothing; the proxy's own 502 when the App
can't be reached, or drops the connection, is a 5xx. A visitor who
leaves before the App answers is a request but not an error: the proxy
answers 499 (nginx's "client closed request", which nobody receives) and
logs no warning, and its duration is the time the visitor waited. A
request's duration is the time until the App starts answering (its
status, or the hijack of a protocol switch), so downloads, streams and
websockets count only their wait, and goes
into fixed buckets (5 ms … 10 s, and more) per App, so memory stays
bounded. The p95 is the upper bound of the bucket holding the 95th
percentile, or the slowest request past 10 s. Each minute the collector
takes and resets the counts, and writes them even when the App's
container wasn't read, so an App that is down shows its 502s; counts in
progress when Pantalan stops are lost, a gap.

`service.UsageService.Run` is the collector: `cmd/pantalan` ticks it at
each whole minute. Each tick it reads the containers through the
`UsageReader` port, which `nodeinfo.UsageReader` implements with one
container list and one one-shot stats read per running container of an
App or a Database (`Docker.Stats`, with its cap of 8 reads in flight).
An App's container counts only while its Deployment is the live one;
a stopped container, or one whose read fails, gets no row, which the
charts show as a gap. The CPU is the difference of the cumulative
counters since the collector's own read the minute before, so other
readers of the stats (the Node's containers tab, the page headers) don't
change it. Once an hour it deletes the rows older than 7 days; deleting
an App or a Database deletes its rows in the same transaction.

`GET /api/v1/apps/{id}/usage`, `/databases/{id}/usage` and `/node/usage` take
`range=1h|24h|7d` and answer 60 one-minute, 288 five-minute or 336
thirty-minute groups, the last one holding now: CPU and load averaged,
memory and disks the highest, requests and 5xx summed, p95 the highest,
connections the highest, data size the last, `null` for a group with no
row. The Database's answer also has its Size's `max_connections`. The App's answer also lists
the Deployments that went live in the range, for the charts' markers.
Both answers list the Crashes in the range too. The Usage tabs of the
App and Database pages chart them with Recharts and refetch every
minute while the browser tab is visible.

**Crashes** (see GLOSSARY.md) are kept beside the Usage, in the
`crashes` table, for 7 days and deleted with their App or Database.
`service.UsageService.ObserveContainer` hears each container event of
the Docker event stream the Node's Events tab already holds open
(`nodeinfo.EventStream.Subscribe`): a `die` or an `oom` of an App's
live container or of a Database's container is a Crash, its exit code
from the `die`; an `oom` and its `die` within 10 s are one Crash. The
stops Pantalan makes itself aren't: the services get the runtime through
`UsageService.ExpectingStops`, which records each `Stop`, `Remove` and
`RemoveLabelled` while it runs (and 5 s either side), and a `die` of
that container in it is expected. A Crash that isn't an out-of-memory
kill (which has its own Notification) makes a `crashed` Notification,
`<name> in <project> crashed with exit code N`. On an added App Node the
same is heard from its Docker's event stream, read through its Node
agent's link while it is connected.

### Nodes

Nodes are stored, in the `nodes` table, each with its role, `app` (App
Node) or `build` (Build Node), fixed when it is added. The Node Pantalan
is installed on is the first row, an App Node with the ID `node` (the
subject its Usage and Notifications already have); the migration that
made the table put it there, so a fresh install and an upgrade both have
it. It can't be removed: `NodeService.Remove` refuses it with a 409.

- `GET /api/v1/nodes`: every Node, the one Pantalan is installed on
  first, with its `id`, `role`, its `name` (its Node name), the
  `hostname` it reports, and its `status`, `host` and `host_error`
  read as `GET /api/v1/node` reads them (wire type `NodeListItem`), so
  they agree with the Overview.
- `GET /api/v1/nodes/{id}/images`: the selected Node's Local images
  (`node_name`, `images`). Each `id` is Docker's immutable image ID;
  `tags` lists all tags and `size_bytes` is the image size. `blocked_by`
  is `container` or `deployment` when the image is in use, and is omitted
  otherwise. An empty array means the inventory was read successfully;
  503 means the Node can't be reached, and 500 means the read failed.
- `DELETE /api/v1/nodes/{id}/images/{image}`: deletes one Local image by
  full Docker image ID, with `{"tags": [...]}` (an empty array for an
  untagged image). Returns 204 on deletion, 409 if the confirmation is
  stale, the image is in use, the Node is busy or Docker refuses with
  a conflict, 503 if the Node can't be reached, and 502 for other Docker
  errors. Never forces deletion, follows a tag, or prunes parents.
- `GET /api/v1/nodes/image-cleanup`: reads `enabled` and `outcomes`,
  keyed by Node ID. Each outcome has `at`, `status` (`completed`,
  `skipped`, or `failed`), `removed`, and a `reason` if applicable. A
  Node without an attempt has no outcome.
- `PUT /api/v1/nodes/image-cleanup`: sets the
  [automatic Local image cleanup](administration.md#local-images)
  switch (`{"enabled": true}` or `{"enabled": false}`) and returns the
  same response as GET.
- `PUT /api/v1/nodes/{id}`: renames any Node (`{"name": ...}`), and
  changes nothing else; 409 on `name` when another Node has it without
  regard to case, 400 when it is empty once trimmed.
- `DELETE /api/v1/nodes/{id}`: 409 for the Node Pantalan is installed
  on, for a Node being set up, and for an App Node a Project is on
  (ADR 0014).
- `PUT /api/v1/nodes/{id}/public-ip`: sets an added App Node's Public IP
  (`{"public_ip": ...}`, an IPv4 address, or empty for the one its Node
  agent reports), the target of its Domains' DNS A records; 409 for the
  Node Pantalan is installed on (`PANTALAN_PUBLIC_IP` sets it) and for a
  Build Node.
- `GET /api/v1/nodes/{id}/ssh`: [SSH sign-in settings](administration.md#ssh-sign-in-settings).
  A Dashboard session or Admin Token can read them. Returns `state: "unavailable"`
  when it can't reach the added Node's agent or the first Node's root helper.
  When `state` is `"available"`, an empty `ports` list means there are no SSH
  listeners; an omitted list means the listeners couldn't be verified.
- `POST /api/v1/nodes/{id}/ssh/apply`: starts a temporary change with
  `{"password":"disable"}` or `{"password":"remove_restriction"}`; use `root`
  instead of `password` to change direct root login. `GET` reports the pending
  change and its ID. `POST …/ssh/confirm` (after testing a fresh SSH login)
  and `POST …/ssh/revert` each take `{"id": ...}`. These actions require a
  signed-in Dashboard session and answer 204 on success, 409 with the reason
  for a refusal, or 503 if the Node can't be reached.
- `GET /api/v1/nodes/{id}/firewall`: the Node's Firewall, read from ufw on
  each request (see [Firewall](#firewall)); 503 for an added Node whose Node
  agent isn't connected.
- `PUT /api/v1/nodes/{id}/firewall`: turns it on (`{"on": true}`) or off,
  answering 204 when finished; the `GET`
  says how turning it on goes (`turning_on`, `turn_on_error`). 409, saying
  why, when it can't be turned on (`cant_turn_on`) or changed, 503 as above.
- `POST /api/v1/nodes/{id}/firewall/rules`: opens a port
  (`{"port": ..., "protocol": ..., "source": ..., "note": ...}`: a port or
  a range such as `"6000:6010"`; `tcp`, `udp` or `both`; an IP address or
  CIDR, or none for anyone; and an optional note) and answers 204; 400
  naming the field it refuses, 409 when the port is open that way already
  or the Node's Firewall can't be changed, 503 as above.
- `PUT /api/v1/nodes/{id}/firewall/rules/{rule}`: makes the simple rule with
  that `id` into the one in the body, as for opening a port, and answers
  204; its `id` changes unless only its note does. 400 naming the field it
  refuses; 404, changing nothing, when the rule is gone; 409 when it isn't a
  simple one, when that would close or limit a Required port, when another
  rule opens the port that way already or would keep it closed, and when ufw
  can't remove the old rule, so that both stay; 503 as above.
- `DELETE /api/v1/nodes/{id}/firewall/rules/{rule}`: closes the rule with
  that `id` and answers 204; 404 when it is gone, 409 when it opens a
  Required port, 503 as above.
- `POST /api/v1/nodes/{id}/refresh`: starts a Node refresh of the Build
  Node and answers 202 with it, `refreshing` true, before it ends; 409,
  saying why, for any other Node, one not `ready`, one whose Node agent
  isn't connected and one already being refreshed. `GET
  /api/v1/nodes/{id}` has `refreshing` while one runs or waits to, and
  an added Node's last one's `refreshed_at` and `refresh_error`.
- `GET /api/v1/nodes/new`: Pantalan's SSH public key and the address the
  Node agent connects to unless the Admin changes it (the Public IP and the
  Dashboard port).
- `POST /api/v1/nodes`: adds a Node of `role` `app` or `build` (202);
  409 for a second Build Node. It signs in with `private_key` when given, else saved key
  `ssh_key_id`, else Pantalan's.
- `GET /api/v1/ssh-keys`: Pantalan's key (ID `pantalan`) then the saved
  ones (`ssh_keys` table), never with a private key; `POST` saves one
  (201; 400 about `private_key`, 409 about a taken `name`); `DELETE
  /api/v1/ssh-keys/{id}` deletes one, 409 for Pantalan's. `GET /api/v1/nodes/{id}/setup/stream` follows its setup log as
  a Deployment Log stream does, ending with `done` `ready` or `failed`.

**Setup** (`service.NodeSetupService`) is the only use of SSH, a port
(`service.SSH`) with one adapter, `internal/sshclient` (x/crypto/ssh).
Pantalan's ed25519 key is made on first use and kept in the `ssh_key`
table; the server's host key is accepted and its fingerprint logged. The
Node is stored `setting-up` (so its Node agent's secret works) and run in
the background: sign in, check root or passwordless sudo, the installer's
rules (`deploy.PrepareNode`, piped to `sh -s`), copy the running binary,
write `/etc/pantalan/agent.conf`, install and start
`pantalan-agent.service`, wait for the link, run a test build (see Builds
on the Build Node), mark it `ready`. The copy fails once it has sent
nothing for 60 s, as a network that drops large packets stalls it for
good; a step cut off closes the whole SSH connection, never only its
session, since a stuck write holds the connection's lock. A failed
step is logged as `==> Setup failed while <step>: <reason>`, the Node
agent's files it wrote are removed (signing in again if the connection
was closed), and the Node is deleted. The log is `$PANTALAN_DATA_DIR/node-setups/<id>.log`. A Node left
`setting-up` by a stop is deleted at startup.

The Dashboard's Nodes page, in the sidebar, lists them with their role,
status and current CPU, memory and disks, polled every 5 s. The Overview
stays about the Node Pantalan is installed on. An added Node is `ok`
("Ready") while its Node agent is connected and `unreachable` ("Can't be
reached", the worst level) while it isn't, and shows the `hostname` its
Node agent last reported.

### Node agent

An added Node runs a Node agent: the `pantalan` binary as `pantalan
agent`, a root systemd service (ADR 0012). Both ends of its link are in
`internal/nodelink`.

- **Its file.** `/etc/pantalan/agent.conf` (`PANTALAN_AGENT_CONFIG` names
  another), which setup writes `0600` root: `server=` the Dashboard
  listener's host:port, `secret=` the Node's secret, `dashboard-key=` the
  Dashboard certificate's key pin. The agent refuses a file others can
  read.
- **Trust.** The agent connects out over TLS to `server` and talks only to
  a server whose certificate is for the pinned key: the hex SHA-256 of
  its public key (`dashtls.KeyPin`). Verification is never skipped; the
  chain and names aren't checked, since the certificate is self-signed and
  `server` may be an address it doesn't name. Renewal keeps the key, so
  the pin outlives every renewal; `pantalan tls regenerate` makes a new
  one, after which every Node must be set up again.
- **Its secret.** Random (`crypto/rand.Text`, 130 bits), made per Node when
  it is added; only its SHA-256 is stored
  (`nodes.secret_sha256`). It is never logged or returned by the API.
- **The endpoint.** `GET /node-agent` on the Dashboard listener, outside
  `/api/`: it takes `Authorization: Bearer <the Node's secret>` and
  nothing else (the Admin Token and a session get 401), and a Node's
  secret opens no other endpoint but `/node-agent/registry/`, for an App
  Node's pulls (see Builds on the Build Node). The agent sends `Upgrade:
  pantalan-node-agent` and `Pantalan-Hostname`; Pantalan answers 101 and
  takes the connection over (`nodelink.Endpoint`, through
  `nodelink.Upgrade`).
- **The link.** Over the upgraded connection Pantalan is an HTTP/2 client
  (prior knowledge, inside the connection's TLS) and the agent an HTTP/2
  server, all from `net/http`. Each `Link.DialDocker` is one stream: a
  connection to the Node's Docker socket, both ways at once, half-closes
  passed on, ended on the Node when it ends on the App Node. That is what
  a buildx build through the Node's Docker needs (#282); many run at once
  over the one link. Each end pings a quiet link every 30 s and drops it
  after 15 s without an answer. Each end's receive window is 32 MiB per
  stream (Go's defaults, 1 MiB on the agent and 4 MiB on Pantalan, capped
  a build's context near 20 MiB/s at 50 ms between Nodes) and 1 GiB for
  the connection, which every stream shares.
- **Connected.** `NodeService` keeps each connected Node's link in memory:
  a Node is ready while it has one. The link drops when the network does,
  and when Pantalan stops. The agent then reconnects by itself, after 1 s
  and up to 30 s between tries.

### App Nodes

Each App and Database is assigned to an App Node when created (`node_id`
on `POST /api/v1/apps` and `POST /api/v1/databases`). Pantalan only
preselects a Node when exactly one is eligible; otherwise the Admin must
choose. Projects have no App Node and do not prepare networks until
workloads need them. Changing an App's Project changes its private access,
not its assigned App Node, Volumes, or Domain Serving.

Apps on the same Node reach each other directly on their Project's
Docker bridge. Across Nodes, Pantalan relays TCP connections by
Internal name through authenticated Node connectivity without publishing
relay ports. If a link drops, only the connections using that link fail;
they never fall back to a Domain or a Public IP. Once the link returns,
Apps reconnect by the same name.

- **Setup.** As a Build Node's, and also refused while ports 80 or 443
  are in use or its `/etc/docker/daemon.json` turns live-restore off;
  live-restore is turned on in it otherwise, so its Apps keep running
  while a Node refresh upgrades its Docker.
- **Waiting for the Node agent.** A Deployment to an added App Node first
  waits, still `queued`, for its agent as a build does for the Build
  Node's (`NodeService.awaitAgent`, through `AppNodes.awaitDocker`): up
  to 30 s to connect, logging `==> waiting for the App Node <name>'s Node
  agent to connect`, then up to 2 minutes to replace itself with
  Pantalan's version, as both happen after an Upgrade. Otherwise it fails
  with `the App Node <name> can't be reached: ...`, having fetched and
  built nothing. The wait isn't part of the building stage, so the time
  limit doesn't count it. A cancel ends it at once, and a stop of Pantalan
  leaves the Deployment `queued` for the restart, as while an Upgrade
  holds it. Only Deployments wait.
- **Turns on a Node.** `service.Turns` alone knows who may work on each
  Node, and when. Work that runs alone on its Node (a Node refresh, and the
  replacement of the Build Node's pinned containers) starts once the work
  already there has ended. Until it ends, a Deployment to that Node and a
  build on it wait, and Database work is refused. A Node's turns are first
  come, first served, so that holds from when the work that runs alone
  starts to wait, and Nodes don't hold each other up. Callers say their kind
  of work and its Node and get back a `done`. Nothing ever runs alone on the
  Node Pantalan is installed on, so work there always starts at once and no
  caller checks for it. A Deployment takes its turns on Nodes through one
  `DeploymentTurns` (`Turns.OfDeployment`), which its build request carries
  to the builder that builds on the Build Node. It measures the time the
  Deployment has worked, which stands still while it waits for a turn, but
  not while it waits for a Node agent: that wait is about reaching the Node.
- **An Upgrade's turn.** `Turns` also knows who may work on the install: an
  Upgrade runs alone on all of it. It starts once no Deployment builds or
  starts and no Backup or restore runs (`Turns.Upgrade`); `UpgradeService`
  only asks, and the Upgrades panel reads what a waiting one waits for from
  the same counts (`Turns.UpgradeState`). From when it waits, a Deployment
  waits before it builds (`Turns.BuildAndStart`), still `queued`, logging
  `==> waiting for the Upgrade of Pantalan to end`. A Backup or a restore
  takes its Node's turn and the Upgrade's in one call (`Turns.Backup`,
  `Turns.Restore`): a waiting Upgrade waits for it too, and a running one
  refuses it with a conflict. Other Database work is neither waited for nor
  refused. Whether an Upgrade runs is the root runner's to say (its request
  file is there), also after a restart, so a Deployment held by one looks
  again every 10 s and goes on when a failed Upgrade leaves Pantalan up.
- **Waiting for a Node refresh.** A Deployment takes its turn on its App
  Node (`DeploymentTurns.AppNode`) just before it first
  uses its Docker: before the built image is sent or pulled there, or
  before an Image App's pull. It gives the turn back when its run ends,
  however it ends. So a Node refresh there waits for the Deployments
  pulling, loading, starting or being health checked, but never for one
  still building elsewhere, and a Deployment that arrives while one runs or
  waits to waits behind it, logging `==> waiting for the App Node <name> to
  be brought up to date`. It waits while `building`, so a cancel ends the
  wait at once. A Deployment may wait for its turn on its App Node while its
  build has one on the Build Node, never the other way round. A rollback
  releases its App Node turn after a Local image miss and takes the
  Build Node's turn before reacquiring the App Node's for recovery.
  A Node refresh runs on one Node at a time, so they can't deadlock.
- **Databases and a Node refresh.** Work on a Database on an added App Node
  takes its turn there until it ends, however it ends: a Backup;
  a restore, its "Before restore" Backup included; a start (create, Start,
  Restart, a Size change, or one `Recover` watches again) until the
  Database is running or failed or another action ends the start; and a
  password change, which cut off could leave the engine with a password
  Pantalan doesn't have. Unlike a Deployment it never waits for its turn,
  since Database actions run under one lock shared by every Database:
  `Turns.DatabaseWork` refuses it with a conflict naming the Node while
  a Node refresh runs or waits to, before anything is stored or a start
  already running is ended. `RunSchedule` skips a Backup so refused with a
  log line, as during an Upgrade, and its next check takes it. Letting new
  work in past a waiting Node refresh could put that off forever, so one
  behind a long Backup refuses work there for as long. Stop, Delete and the
  admin tools take no turn: each can be repeated.
- **Reaching an App Node.** `service.AppNodes` is the one lookup of an App
  Node, by ID (`Reach`), and alone picks between two adapters of `AppNode`
  ([ADR 0020](adr/0020-modules-reach-an-app-node-through-one-seam.md)):
  `localNode`, the ports of the Node Pantalan is installed on, and
  `linkNode`, an added App Node through its Node agent's link. Behind it are
  its Docker, the taking of an image built on the first Node, its
  Certificates, the wait for a new Deployment's upstream
  to answer, a connection to its loopback (for an admin tool), the serving
  of its Domains, the Traffic its proxy counted and its Public IP. The Public IP the Admin set for an added App Node counts
  while its Node agent isn't connected too, so it is asked through
  `AppNodes.PublicIP`, not `Reach`. `AppNodes.Docker` is an App Node's Docker (its `Runtime`, Logs
  and Usage reader) with the Node as stored, and `AppNodes.Project` a
  Project's; an added one's is reached through `Link.DialDocker` and made
  once per Node. The Deployer, the Databases, the admin tools, Usage and
  live stats all go through it. A Node whose agent isn't connected fails at
  once with `ErrNotConnected`. `linkNode` gives its short calls
  (`nodeReadTimeout`) 10 s, as both adapters do a read of all the App
  Node's containers for Usage; waiting for an upstream, taking an image
  and obtaining or requesting a Certificate have no such limit.
- **Images.** Builds stay where they are (the first Node or the Build
  Node). An added App Node pulls an image built on the Build Node itself
  (see Pulls on an added App Node). One built on the first Node is sent to
  it: `docker save` there piped into `docker load` on the App Node, logged
  as `==> sending the image to the App Node <name>`, and removed from the
  first Node (`AppNode.TakeImage`, which does nothing for that one).
- **Domains.** `Serving` hands an App Node its whole table
  (`NodeDomain`s: the Domains of the Apps live there, and those of its
  Projects' Apps not live anywhere, for their Certificates) on each
  change, the same way whichever Node it is (`AppNode.ServeDomains`).
  It reads every App again for that; when they can't be listed, it makes
  the table from the Apps as last read and the one that changed.
  On the first Node, `localNode` turns the table into the proxy's routes
  and redirects, and removes the ones of the table before that aren't in
  it. It removes no other route, so the Dashboard Domain's, which
  `DashboardDomainService` sets on the same proxy, stays. Each added App
  Node's Node agent runs a proxy of its own on ports 80 and 443 and gets
  its Domains' Certificates itself. `linkNode` sends it the table, and it
  gets it again each time it connects, since it keeps it in memory only.
  Before republishing, Serving refreshes the published port of the
  Deployment already backing each primary route, even if its predecessor
  is still recorded as live. If Docker cannot report the port, the last
  known address stays in use. A Node that isn't connected is skipped
  until then. Health checks run on the Node, where the upstream is on its
  loopback.
- **Where a Domain is served.** `service.Serving` is the module that
  answers it, and updates what follows when it changes. Callers say
  what happened to an App: its Domains changed (`ChangeDomains`, from
  `AppService`), it went live (`WentLive`), it moved with nothing live
  (`Moved`) or it was deleted (`Deleted`, all three from the
  Deployer). `Serving` then updates the routes, the Certificates
  (`CertificateService`) and the managed DNS records (`DNSService`),
  in that order; those two modules keep their own jobs and only ask
  `Serving.Node` where a Domain is. The composition package wires them
  to it (`Serving.Follow`). The answer for every
  App: the App Node its App is live on (a stopped App still counts), or
  its assigned App Node when nothing is live. Routes, Certificates and
  managed DNS records all follow it; changing Projects doesn't change
  where the App is served. If a Deployment goes live on a different Node
  from its predecessor, at go-live the answer changes
  first, then each Domain's Certificate is requested on the new Node
  (the old one stays served until it is issued), and each managed DNS
  record switches to the new Node's Public IP, but a Domain on
  Cloudflare Origin CA's only once the new Node holds its Certificate,
  since Cloudflare's proxy would fail on a Node without it. Anything
  else that writes a managed record meanwhile (a Domain added or its
  conflicting records replaced, the Cloudflare Connection saved, a
  restart, the new Node's Node agent connecting) points it at the Node
  serving the Domain, as does a failed write's retry, read when the
  retry runs. The API reports the assigned App Node's Public IP
  separately from the one Serving. The answer is kept in memory, rebuilt
  by `Deployer.Recover` (`Serving.Restore`) at
  startup before Certificates are taken up, and reading it never waits
  for a route change, an App Node or Cloudflare.
- **Cloudflare Origin CA access.** Each App Node accepts requests to
  Domains on Cloudflare Origin CA only from Cloudflare's published proxy
  IP ranges, including when the Domain redirects. A direct request gets
  403. If the Admin manages the DNS record by hand, it must be proxied
  through Cloudflare too. Each Node starts with bundled ranges and
  refreshes both IP families together; a failed refresh keeps the last
  valid set. This checks the connection's IP, not its Cloudflare account
  or Zone.
- **The link's endpoints**, beside `/docker`: `/reading` (host and
  Docker readings), `/domains` (the table), `/health` (wait for an
  upstream), `/certificate` (obtain, read, forget one), `/traffic`
  (take the Traffic counted since the last take, read each minute for
  the Usage history), `/loopback?port=` (a connection to a port on the
  Node's loopback, which the admin tools' proxy dials),
  `/relay-registry` (a port of the Node's loopback for one pull),
  `/firewall` (read or change the Node's Firewall), `/remove`, `/replace` and
  `/upgrade-docker`.
- **A dropped link.** A Certificate request cut off by it waits for the
  Node to connect again rather than failing. Deployments a restart cut
  off there are failed at startup, and their containers removed once the
  Node agent is back.
- **An App Node that can't be asked.** Asked which Certificate it holds
  for a Domain, an App Node holds one, holds none (its Node agent answers
  404), or couldn't be asked: not connected, or no answer within 10
  seconds. That last may still hold one, so its Domain's Certificate
  stays pending, with no failure, no Notification and nothing requested
  or signed. It is asked again after the delays a failed request waits
  (5 minutes doubling to an hour) and at once when its Node agent
  connects; then a Certificate it holds is served, and one it doesn't is
  requested. Removing, turning off or changing the Domain stops that.
  The daily expiry check keeps the last known expiry of a Certificate
  whose App Node couldn't be asked, and leaves that App Node's other
  Domains for the next day's check, so it waits once, not once per
  Domain, while other App Nodes' Domains are still checked.
- **Capacity.** `GET /api/v1/nodes/{id}/capacity` gives the selected App
  Node's CPUs and memory and what its assigned Apps and Databases have
  committed across Projects. The Database's create and resize forms use
  this Node capacity, not its Project's legacy placement.

### Builds on the Build Node

The build step has a second path. `NodeService.Builders` wraps each
build type's builder: with no Build Node, or one still `setting-up`, it
builds on the App Node as before; with a `ready` one it logs `==> building
on the Build Node <hostname>` and builds through the Build Node's
builder. When that Node's agent isn't connected the build logs `==> waiting
for the Build Node <name>'s Node agent to connect` and waits up to 30 s
(the agent reconnects within that, as after Pantalan restarts); if it
doesn't connect, it fails the build (`the Build Node <name> can't be
reached: ...`) and never falls back. A build whose link drops partway
through fails. As a build there ends, it logs `==> the build on the Build
Node <name> moved <n> to it and <n> from it`: the bytes
`ServeBuildNodeDocker` piped over the link while it ran, marked `(shared with
other builds on the Build Node at the time)` when another build there
overlapped it, since connections aren't tied to a build. The build
pushes its image to the Build Node's registry as
`127.0.0.1:5000/pantalan/<app>:<deployment>`, never `--load`, and the
App Node the App runs on then pulls it. Pantalan's Node pulls that
reference through the relay (see The registry) with `Runtime.Pull`, which tags it `pantalan/<app>:<deployment>`
and removes the registry's tag, logging `==> pulling the image from the
Build Node <name>'s registry`, Docker's pull progress, and `==> pulling
the image from the Build Node <name>'s registry took <duration>: <n>`:
the bytes the relay received while it ran (pulls run one at a time, so
they are its own), only the layers Pantalan's Node lacked. A failed push
(BuildKit's error says `failed to push`) fails the build with `push the
image to the Build Node's registry: ...`; a failed pull fails it with
`pull the image from the Build Node <name>'s registry: ...`; neither
falls back to `--load`. The pull runs inside the build's turn, and a
Build Node removed while it builds takes no new connection, so that
Deployment fails at its pull. Once the App Node has the image, every step
is the same wherever it was built, so rollbacks, redeploys, deleting an
App and `PANTALAN_WORKERS` behave as before; an Image is pulled on the
App Node as before.

- **Pulls on an added App Node.** Its Docker pulls the image itself, so it
  never lands on Pantalan's Node. The pull first waits for a Node refresh
  of the App Node (see Waiting for a Node refresh), then for its agent as
  the build did for the Build Node's (`==> waiting for the App Node
  <name>'s Node agent to ...`). For each pull that agent then listens
  on a free port of its Node's loopback (`Link.RelayRegistry`, one stream
  that ends with the pull, closing the port) and the same `Runtime.Pull`
  pulls `127.0.0.1:<port>/pantalan/<app>:<deployment>`. The agent passes
  each request on to `/node-agent/registry/v2/...` on the Dashboard
  listener, over HTTPS with the pinned key and its Node's secret, and
  `nodelink.Endpoint` passes it to the registry through the Build Node's
  link, without the secret. `NodeService.AuthorizePull` decides what may
  pass, as the registry has no auth: only `GET` and `HEAD`, only from a
  ready App Node a pull is running on, only that App's repository and the
  version check (`/v2/`); the rest gets 403, and what still runs when the
  pull ends is cut off. The log lines are those above, with `on the App
  Node <name>` after `registry`, and the bytes are those Pantalan
  received from the registry for that pull, counted apart from any other
  Node's. A failed pull fails the build with `pull the image from the
  Build Node <name>'s registry on the App Node <name>: ...`, and nothing
  is sent instead. It is part of the build: the time limit and cancelling
  stop it.

- **The socket.** Pantalan serves the Build Node's Docker on
  `$PANTALAN_DATA_DIR/build-node/docker.sock` (directory `0700`, socket
  `0600`, Pantalan's user: whoever opens it is root on the Build Node).
  Each connection is piped to one `Link.DialDocker` stream; when either
  end closes, or Pantalan stops, both do.
- **The builder** (`build.BuildNode`). The first build of a run points a
  Docker context, `pantalan-build-node-docker`, at the socket and makes
  (or updates) a `docker-container` buildx builder, `pantalan-build-node`,
  named apart from the context: buildx lists every context as a `docker`
  builder of the same name, which would build and keep the image on the
  Build Node. The builds are the App Node's own commands with
  `BUILDX_BUILDER=pantalan-build-node`, `--output
  type=registry,registry.insecure=true` in place of `--load`: an image
  named in a registry is pushed there over plain HTTP. Setup's test build
  names none, so it is still loaded. BuildKit runs in a container buildx
  makes on the Build Node (`buildx_buildkit_pantalan-build-node0`), on
  the host's network (`--driver-opt network=host`) so it reaches the
  registry on the Build Node's loopback, and keeps its cache, pruned by
  its own default limits, each App's Railpack cache mounts apart by
  `cache-key` as on the App Node.
- **The registry** (ADR 0019). A zot container, `pantalan-registry`,
  on `ghcr.io/project-zot/zot:<version>@sha256:<digest>` pinned in
  `build.BuildNode`, created through the Build Node's Docker with
  `--restart unless-stopped`, the host's network, its storage in the
  named volume `pantalan-registry` and a config (copied in: the image has
  no shell) that listens on `127.0.0.1:5000` only, without auth, with GC
  on and one retention policy deleting every tag 24 hours after its push.
  Pantalan listens on `127.0.0.1:5000` on its own Node too and pipes each
  connection to a `Link.DialLoopback` stream to port 5000 on the Build
  Node, so a registry name is the same on both Nodes: builds on the Build
  Node push to it and Pantalan's Node pulls from it, and Docker pulls
  from a loopback registry over plain HTTP with no `daemon.json` change.
- **Pinned containers.** The builder is created with
  `--driver-opt image=moby/buildkit:<version>@sha256:<digest>`, pinned in
  `build.BuildNode`, so BuildKit moves only with Upgrades, as the
  registry does. Before each build on the Build Node, Pantalan reads the
  image BuildKit's and the registry's containers run
  (`service.PinnedContainers`; no BuildKit container yet counts as
  pinned, as buildx creates it on its pin; no registry container doesn't).
  When one differs from its pin, the build logs `==> bringing BuildKit and
  the registry on the Build Node <name> to Pantalan's versions, once the
  builds running there end`, and then, alone on the Build Node as a Node
  refresh is (running builds end first, new ones wait, logging `==> waiting for
  the Build Node to be brought up to date`), runs `buildx rm --keep-state`
  and creates the builder again with the same name, so the next build
  starts BuildKit on the pin with the cache volume it had; the registry's
  container is removed and created again, keeping its volume. A failed
  replacement fails the build.
- **Node refresh** (`NodeService.RunRefreshes`). On its own daily tick
  each ready, connected added Node, one at a time, waits its turn to run
  alone there (`Turns.Alone`, once the builds on the Build Node, or the
  Deployments and Database work using an App Node's Docker, have ended),
  has its Node agent upgrade Docker's packages (`/upgrade-docker`)
  and, on the Build Node, then replaces the pinned containers that differ
  from their pins as above. `POST /api/v1/nodes/{id}/refresh` queues the
  same for the Build Node on that worker, so it never runs twice at once.
  Each records `refreshed_at`, Docker's version and `refresh_error`
  and notifies no one.
- **What crosses the link** is what buildx sends: the checkout as the
  build context, a Railpack plan and its frontend's name, build secrets,
  the progress output (streamed into the Deployment Log as it comes);
  the image crosses afterwards, as the pull from the registry, which
  moves only the layers the App Node lacks. For an added App Node they
  cross two links: the Build Node's to Pantalan and the App Node's from it. The
  git fetch, its GitHub token and `railpack prepare` stay on the App
  Node; the Build Node needs neither git nor Railpack.
- **Stopping.** Killing `docker` (the build's context ends) closes its
  socket connections, which ends their streams and BuildKit's work on the
  Build Node (#282); Pantalan stopping closes them all.
- **Setup's test build.** Setup's last step before `ready` builds a
  one-file `FROM scratch` image (`pantalan/build-node-test`) through the
  Build Node's builder; a failed test build fails the setup.

### Node overview

The Dashboard's home page shows the Node's health, read by
`internal/nodeinfo`, stdlib only and nothing persisted:

- **Host**: `/proc` (`stat`, `meminfo`, `loadavg`, `uptime`,
  `sys/kernel/*`) and `statfs`. A background sampler reads it every 5 s
  into a 120-sample in-memory ring (10 minutes) that feeds the sparklines
  and the CPU delta.
- **Pantalan**: on the same tick, the sampler reads the cgroup v2 cgroup
  Pantalan runs in (normally `pantalan.service`'s, so the programs it
  starts count too), found from its `/proc/self/cgroup` entry under the
  cgroup filesystem (`World.CgroupRoot`, `/sys/fs/cgroup`): its memory
  is `memory.current` less `memory.stat`'s `inactive_file`, the
  Containers tab's rule, and its CPU the change in `cpu.stat`'s
  `usage_usec` over the Node's total CPU time between two samples (a
  share of all CPUs, none on the first, as the Node's). It goes into
  the same ring and is not Usage. A cgroup it can't read (cgroup v1,
  not a systemd service) is logged once per distinct error and leaves
  the host's reading alone. The Node agent doesn't read it. A
  Deployment's build runs in Docker, outside Pantalan's cgroup, so its
  heavy work shows in the Node's figures, not Pantalan's.
- **Docker**: the Engine API on the unix socket (`nodeinfo.Docker`,
  `net/http` with a unix dialer, no SDK), read on demand. The Overview and
  Containers requests can reuse a successful Docker summary for one
  second; failed summaries and current container stats aren't reused.
  Each fresh read starts with `/_ping`, whose `Api-Version` the following
  calls use, capped at `dockerengine.MaxAPIVersion`; a failed ping
  is "Docker unreachable". It uses `info`, `containers/json`, one-shot
  `containers/{id}/stats` (at most 8 in flight across all requests),
  `images/json`, `version` and `system/df`, and follows
  `containers/{id}/logs` for the App Log. These are reads only:
  container lifecycle for deployments stays on the docker CLI (see
  Decisions).
- **Docker events**: `nodeinfo.EventStream` holds one `/events` stream
  open, filtered at the source to container `start`, `stop`, `die`,
  `oom`, `kill`, `restart`, `health_status` and `destroy`, into a
  100-event in-memory ring. A dropped stream reconnects after 1 s,
  doubling to 30 s while attempts fail and back to 1 s once one connects,
  and backfills with `since=<last event time>` (or the time it last
  connected, before any event). dockerd replays its buffer from `since`
  inclusive, so a replay that starts with the ring's last event proves
  the gap was covered; one that doesn't (the buffer moved past it, or
  dockerd restarted) puts a "stream reconnected" marker before the next
  event. A drop before the ring holds any event leaves nothing to check
  the replay against, so the next event always gets the marker. A
  `/events` request that gets no response headers within 5 s is given up
  and retried like a drop; once the headers arrive the stream has no
  timeout.

`/api/v1` serves it as JSON, to the SPA and to automation alike, with raw
values (bytes, ratios where 0.25 is 25 %, counts, RFC 3339 times) that the
browser formats with `Intl`. The rules, such as the status level and its
reasons, are decided in Go (`internal/httpapi`). The wire types are in
`internal/httpapi/node_types.go`.

- `GET /api/v1/node`: the top bar, the Node health panel and the
  sidebar's Node status: `ip` (the address the request came in on), `public_ip` (the Node's Public IP, from
  `PANTALAN_PUBLIC_IP`, else the first public IPv4 on its interfaces,
  else the answer of `https://api.ipify.org`, asked in the background
  and kept an hour, or a minute after a failure; missing while unknown),
  `arch`,
  `status` (`level` `ok`, `warn`, `down` or `off` before the first host
  reading, and `reasons`), `host` (missing until the sampler has a
  reading: hostname, OS, uptime, load, CPU and memory with the sampler's
  ring as `history`, the disks, and `pantalan`: Pantalan's
  `memory_used` in bytes, `cpu_ratio` (missing until the second
  sample), and `memory_history` and `cpu_history` entry for entry with
  the tiles' histories, `null` where Pantalan had no reading; missing
  with a `pantalan_error` while its cgroup can't be read), `host_error`,
  and `docker` (`reachable`, or the `error`, with the version and
  container counts).
  It answers while Docker is down, and never calls `system/df`.
- `GET /api/v1/node/containers`, `/images` and `/docker`: one per tab.
  While Docker is unreachable they answer 503 with
  `{"error": "Docker unreachable: …"}`. `system/df` is slow and grows with
  the Node's data, so the Docker tab's is shared between requests for 60 s
  after Docker computed it, by the handler's clock. Both response shapes
  are read: the per-kind summaries of API 1.52+ and the item lists of
  older daemons.
- `GET /api/v1/node/events`: the event ring, newest first, each event
  with `gap_before` where earlier events may be missing, and
  `stream_error` while the stream is down. It answers while Docker is
  down.

The Overview:

- The top bar's status dot is red when Docker is unreachable, amber when
  a shown disk or `MemAvailable` is under 10 % free, a container is
  unhealthy or restarting, or Docker reports `Warnings`, and green
  otherwise, with the reasons in its tooltip.
- The Node health panel has CPU and memory with sparklines of the
  sampler's ring that show the value at the point hovered, disk free/total for Docker's
  root dir (plus `/` when that is another filesystem, by statfs
  filesystem ID), the containers' running/total and unhealthy count, and
  the Docker version. The CPU and Memory tiles have a `Pantalan …` line
  (`–` without a reading), and each sparkline a second, muted line for
  Pantalan on the Node line's scale, with both values on hover. The top
  bar and the panel poll `GET /api/v1/node` every 5 s.
- The Overview links to **Node inventory** for the Node Pantalan is
  installed on. It does not load inventory or Docker diagnostics itself.

The Node inventory:

- **Containers** and **Images** support search, filters, and 25 results
  per page. Only running containers on the visible page get CPU and
  memory stats; App-owned containers are linked to their App. Images
  can be sorted by size, and a stopped container's image still counts
  as in use.
- **Docker** shows Engine facts and aggregate disk usage. **Events**
  shows the recent event ring, with reconnect gaps; **Usage** shows
  Node resource history.
- Only the open tab fetches: Containers and Events every 5 s, Images
  every 30 s, Usage every minute, and Docker only when opened or
  refreshed. With Docker down, Containers, Images, and Docker show
  an error with a `systemctl status docker` hint; Overview host tiles
  keep updating and Events retains its earlier entries.

### Firewall

ufw alone holds a Node's rules (ADR 0021), so `internal/firewall` asks it
each time and keeps nothing. `firewall.Firewall` is the module: it parses
what `ufw show added` prints (which, unlike `ufw status`, has the rules
while ufw is off), names each rule by a hash of its text, works out which
Required ports are open and marks the rules that open them or let SSH in.
It sits on the `UFW` interface, whose `System` runs the commands, with
argument lists and never a shell; the API tests put a fake there.

It also reads what the rules don't decide: ufw's default incoming policy,
from `/etc/default/ufw` (ufw prints it only while it is on), which decides
on a Required port no rule is about; and, from the Node's Docker
(`nodeinfo.Docker`), the running containers with ports published on every
address, which Docker forwards ahead of ufw. `cmd/pantalan` injects this
read into the Firewall. When listing fails, `containers_error` says why;
an already reported Docker backend still counts for activation.

It must run as root. On the Node Pantalan is installed on the service asks
the root helper for it: `firewall.Helper` connects to
`/run/pantalan-firewall.sock`, systemd starts `pantalan firewall` as root
for that connection, and it answers one JSON request with one JSON answer.
The socket's mode (`0600`, owned by `pantalan`) is what keeps other users
out. With no socket, as in the dev stack, the Firewall is `unavailable`.

On an added Node the Node agent, already root, has a `firewall.Firewall` of
its own and answers over its link (`/firewall`), with the Required ports of
its role (`firewall.RolePorts`). Both transports share the `service`
Firewall request and reply contract. `service.FirewallService` picks the Node's
by its ID: `service.Firewall` is one interface, met by `firewall.Helper` and
by the Node agent's link. It isn't behind the App Node seam (ADR 0020), as
the Build Node has a Firewall too.

Opening a port, and editing and closing a rule, are requests of the same
protocol, and what runs as root doesn't trust whoever asks:
`firewall.Firewall` checks every value itself (`domain.PortRule.Normalize`),
edits or closes a rule only by the ID of one ufw has now, and refuses to
close or limit a Required port, including scoped access. Opening a Required
port or enabling ufw refuses a blocking rule without replacing it. Closing
deletes the rule by the text ufw prints for it. ufw takes no range without
a protocol, so a range for both TCP and UDP is two rules, the first taken
back if the second fails.

Editing a rule (`firewall.Firewall.EditRule`) adds the new one, reads the
rules again to check that it is there and that no deny comes before it, and
only then deletes the old one; until that last step a failure takes the new
one back. ufw goes by the first rule about a port and `ufw insert` takes a
place, so the new rule goes right before the old one. ufw keeps the rules
for IPv6 in a list of their own, whose order `ufw show added` doesn't show,
so a rule that has an IPv6 source or gains IPv6 goes last. ufw knows a rule
by all but its action and note: given it again, it changes those in place,
which is how a note is edited, and `ufw insert` silently adds nothing, so an
edit into what another rule is about is refused.

Changes to a Node's Firewall run one at a time, holding a lock on
`/run/pantalan-firewall.lock`: a file, as the root helper is a process for
each request, and the installer takes it too. Once it has begun a change
runs to its end, though the request or the link drops; a Node agent that is
being removed or replaced waits for it. The service waits up to 2 minutes
for other changes and 30 seconds for a read.

Turning the Firewall on can wait for apt, so its request has no service
deadline and returns once the change finishes. The root helper or agent
holds the lock to the end. `/run/pantalan-firewall.lock.turning-on` tells every
other process: empty while it is under way, its error after a failure, gone
once the Firewall is on. Empty with nobody holding the lock means that what
was turning it on died, which is said as a failure too. Meanwhile a read
answers `turning_on`, and a change is refused at once rather than wait for
the lock. The panel shows progress locally and refreshes on completion or
focus; it never polls. ufw is turned on last, after the Required
ports, SSH and `PANTALAN_FIREWALL` in `pantalan.env`, so a step that fails
leaves it off.

## Databases

`service.DatabaseService` runs each Project's Databases. Pantalan reaches
a Database only through the `Runtime` port
([ADR 0008](adr/0008-pantalan-reaches-a-database-only-through-the-runtime.md)):
health checks, Backups, restores and password changes are commands run
inside its container (`Exec`, `ExecStream`), never a connection over the
network or a read of its volume.

- **Container.** `pantalan-db-<id>` runs the official `postgres`,
  `mariadb` or `redis` image on a volume of the same name (none for a Redis
  one with Persistence off), on the Project's network under its Internal
  name and on the Project's Databases network
  (`pantalan-<project>-databases`), with no published port, restart
  policy `unless-stopped`, and its Size's CPUs, memory (swap off) and
  engine settings as command-line flags (`service.DatabaseContainer`).
  What differs between the engines (image, mount, flags, health check,
  the Backup, restore and password commands) is one `engineSpec` each in
  `service/engines.go`.
- **Redis.** Created with its Persistence, which nothing changes
  afterwards, and no username or database name. With it on, the
  append-only file, synced once a second, is all it writes, and writes
  fail beyond `maxmemory` (`noeviction`). With it off, it writes nothing
  and has no data mount, so it comes back empty from every stop, restart,
  Size change and Crash, and it drops its least recently used data beyond
  `maxmemory` (`allkeys-lru`); the 8.4 image declares a volume itself, so
  Docker gives that container an anonymous one, which stays empty and goes
  with it. RDB snapshots are off either way, and `maxmemory` is 75% of the
  Size's memory, the rest being Redis's own overhead. `redis-cli` exits 0
  even when Redis refuses it or is still loading its data, so the health check passes only on the
  answer `PONG`. A password change is `CONFIG SET requirepass`, with no
  restart; the container's command line keeps the password it was started
  with, so the command also writes the new one to a file inside the
  container, which Redis includes when Docker starts that container again
  (a Crash, a restart of the Node). The next container has the stored
  password on its command line and no such file. It has no Backups: their
  routes refuse it (`databaseWithBackups`) and `RunSchedule` skips it. It
  has no admin tool either. `maxclients` is the Size's connections,
  Pantalan's own commands included, so at the limit its usage query is
  refused too and the minute has no connections or data size; so are a
  password change and the health check of a starting Database.
- **States.** Starting, running, stopped and failed are stored. A start
  runs in the background on the service's clock: the health check every
  second until it passes, failed with the last 20 Database Log lines once
  the container stops or 2 minutes pass. `Recover` watches the starting
  ones again at startup. Actions run one at a time under one lock, and
  Stop, Restart, Delete, a Size change and Change password are refused
  while a Backup or a restore (the Database's activity, in memory) runs.
  Before a restore dispatches replacement SQL, it also records a durable
  fence for the exact Database container generation. The App Node's
  in-container marker lets Pantalan cancel an unclaimed restore or
  confirm completion after reconnecting. Startup restores the fence
  before workers run; losing the Docker client does not release it.
  On an added App Node, whatever starts a container, Backups, restores and
  Change password are also refused during its Node refresh (see Databases
  and a Node refresh).
- **Size.** Create and `ChangeSize` refuse a Size above the Node's
  CPUs or memory (`Runtime.NodeTotals`). A Size change recreates the
  container on the same volume; it is refused while the Database starts.
- **Backups.** Pantalan stages each in `$DATA/backups/<database-id>/`
  (`.dump` for PostgreSQL, `.sql.gz` for MariaDB), renaming the `.tmp` file
  only after the dump exited 0 and passed validation. A configured
  [S3 destination](administration.md#database-backup-destination) gets the
  validated file; Pantalan records the confirmed object key in SQLite
  before removing the file. `Recover` removes partial dumps, fails
  unconfirmed Backups without deleting validated stages, and finishes
  cleanup for confirmed uploads. `RunSchedule` checks at startup and once
  a minute: a running Database with daily Backups is due if it hasn't
  attempted one since 02:00 by the server's clock. The keep-last number
  prunes only scheduled local Backups.
- **Restore.** A "Before restore" Backup first, then the Backup's file fed
  to the restore command's stdin. Its error is recorded when it starts as
  "Pantalan stopped while the restore ran", hidden while it runs and
  replaced by how it ends, so a restore a restart cut off shows as failed.
- **Out of memory.** `Runtime.OutOfMemoryKills` follows Docker's `oom`
  events for containers labelled `pantalan.database`, and each is
  recorded on its Database until dismissed or the Size changes. The
  Deployer follows those labelled `pantalan.app` the same way: each is
  recorded on its App until dismissed or a new Deployment goes live
  (saving Limits keeps it: they apply from the next Deployment).
- **Usage.** `GET /api/v1/databases/{id}/stats` (and an App's) is read
  on the Database's App Node: the Node overview's containers read narrowed
  to the Database's running container, found by
  its `pantalan.database` label as the containers tab finds an App's, so
  it stays inside that exception: no rule, only data to render.

### Admin tools

`service.AdminToolService` runs one pgAdmin per Project for its
PostgreSQL Databases and one phpMyAdmin for its MariaDB ones, on the
Project's Databases network only (no App joins it), with no login screen,
logged in to each Database as its own user. A tool is created on the
first Open, removed whenever a Database of its engine in the Project is
created, deleted or given a new password (the next Open creates it
afresh), stopped after 30 minutes without a request (`RunIdleStop`, which
counts a tool left running from before Pantalan started as used at its
start), and started again on the next Open. phpMyAdmin also starts with
the Project's Upload limit (`UPLOAD_LIMIT`, which the image maps to PHP's
`upload_max_filesize` and `post_max_size`) and `MEMORY_LIMIT=192M`,
below its 256 MiB container cap so a large import fails with an error
instead of being killed; `ProjectService.SaveSettings` removes it through
the same `Changed` hook when the Upload limit changes.

The tools are served on the Dashboard's second HTTPS listener,
`PANTALAN_ADMIN_TOOLS_ADDR` (`:8444`), by `httpapi.NewAdminToolsHandler`:
another origin, so a script-injection bug in a tool can't act as the
Admin on the Dashboard, whose API refuses cross-origin requests on every
state-changing route. Every request needs a live Dashboard session and no
`Authorization` header. The proxy strips the session cookie and forwards
the path unchanged (`/pgadmin/<project>/`, `/phpmyadmin/<project>/`) to the
tool's port, published on the Dashboard Node's loopback. The tools reach
remote Databases through their Node agents without publishing Database ports.
A request it proxies, a
WebSocket included, ends within a minute of its session ending, as a log
stream does. While the tool doesn't answer yet, the proxy answers a
Starting page that reloads every 2 s. `GET /api/v1/databases/{id}/admin-tool`
redirects the browser there, on the host it reached the Dashboard by.

## Installer

`deploy/install.sh` is a POSIX `sh` script (`set -eu`, ShellCheck-clean,
run by dash on the supported distros) shipped as a release asset, with
`DEFAULT_VERSION=@VERSION@` replaced by the tag at release time. Every
function is defined before the line that runs `main`, the last, and `main`
runs one function per step: preflight (read-only), download and verify, collect
inputs, packages, files, Admin, service, firewall, then the summary. The
firewall comes last, once the service answers: preflight classifies the
host (`classify_firewall`: mode from `PANTALAN_FIREWALL`, other firewall
managers, an active ufw, a finished install whose ufw is off and stays off,
risks that make it stage rather than enable, and the SSH ports as a union
of sources) and `configure_firewall` reconciles the `pantalan`-commented
rules and, until an install has finished, adds `pantalan-ssh` ones
(ADR 0021): `plan_firewall` works out the changes and the summary's
Firewall line, `apply_firewall` runs `ufw`. An install has finished once that step wrote
`/etc/pantalan/installed`; the env file is written earlier, so it doesn't
tell. Each step is split into probe, decide and apply: the probes
are the only functions preflight's decisions ask the host with, and the
fixed host paths they read are prefixed with `HOST_ROOT`. Nothing on the
host changes before the packages step: collecting inputs asks the
downloaded binary's `admin show` whether an Admin exists, and `show` opens
the database read-only (`sqlite.OpenReadOnly`: no migration, no snapshot).
Each step converges, so a re-run
resumes, repairs or upgrades. Preflight's `compare_installed_version` puts
the target against the installed `pantalan version` with `sort -V`: newer
is an upgrade (the summary opens with `Upgraded vA → vB`), the same a
repair, and older is refused with how to restore a `pantalan.db.bak-*`
snapshot. What's missing is asked for on `/dev/tty` (the Admin username,
and the Dashboard port when the default can't be used); with no tty the
run stops and names the flag, so nothing is ever picked silently. Output
goes through `tee` into `/var/log/pantalan-install.log` except the Admin
password, which is printed after the log is closed.
`PANTALAN_RELEASE_BASE_URL` (test-only) points downloads at a fake release,
and `PANTALAN_INSTALL_NO_MAIN` (test-only) makes sourcing the script define
its functions and run nothing.

The installer also installs `railpack` into `/usr/local/bin`: the version
pinned in `RAILPACK_VERSION`, downloaded with the release and checked
against its pinned per-architecture checksum before anything changes.
Railpack builds go through Docker's buildx plugin, so a reused Docker
without it stops the install ("Docker's buildx plugin is missing"); a
Docker the installer sets up has it.

`--uninstall` and `--purge` take a separate, shorter path through `main`
(`remove_pantalan`): `--uninstall` removes only what an install puts back
(unit, binary), so a reinstall finds the kept database and Admin and asks
the downloaded binary about them; `--purge` also removes config, data,
drop-ins, app containers, `pantalan/*` images and the user, after `purge` is
typed at `/dev/tty` or `--yes` is given. Both delete the `pantalan` ufw
rules and keep the `pantalan-ssh` ones. Docker, ufw and git are never
removed.

The decisions have unit tests with no build tag, run by `make check`
(`deploy/installtest/install_unit_test.go`): the test sources the script
in dash with `PANTALAN_INSTALL_NO_MAIN` set, replaces the probes with stubs
and points `HOST_ROOT` at a temp dir, then calls one decision and checks
its output and exit status.

`deploy/installtest` (build tag `installtest`) tests it end to end: Go tests
drive a `Substrate` that boots a fresh Node per path, run the script as
`curl | sh` against a fake release built from the working tree, and check
the result from outside the Node with shared post-install assertions.
`ci.yml` runs it on every PR to `main` and every push to `main`, in
privileged systemd containers (per-distro images
in `deploy/installtest/images/`) on Debian 12/13 and Ubuntu
24.04/26.04, on amd64 and arm64. `installer-vm.yml` runs the VM-only paths
(reboot, `IPV6=no` staging, snap Docker, `ssh.socket`, upgrade from the
previous published release, and the install → reboot → upgrade →
`--uninstall` → `--purge` sequence) on x64 KVM VMs from the official cloud
images, reached over SSH on libvirt's `virbr0`: nightly, by hand, and as
`release.yml`'s gate on the exact assets it built.

Releases come from `release.yml` on a `vX.Y.Z` tag push, any other tag
failing first. It runs `ci.yml` as its gate, builds the assets with
`deploy/release.sh` (the same script the harness builds its fake release
with, putting a stand-in `npm` on its `PATH` so it needs no Node) in a job
with read-only access; the script builds the Dashboard's frontend with
`npm ci --ignore-scripts` before the binaries that embed it. The workflow
then runs the VM tier on the assets, and hands them as a workflow artifact to the one job with write access (which needs
the VM tier, so a failed gate leaves no draft), which runs no repository code: it checks
the assets, attests the binaries' provenance, creates a draft release,
uploads and publishes last.

## Packages

| Path | Role |
|---|---|
| `cmd/pantalan` | Entrypoint and config; builds the adapters and hands them to `pantalan.Start`; `pantalan upgrade` is the root runner of an Upgrade ([ADR 0013](adr/0013-an-upgrade-runs-the-new-releases-installer-as-root.md)), `pantalan firewall` the Firewall's root helper ([ADR 0021](adr/0021-a-root-helper-changes-the-firewall-ufw-holds.md)) |
| `internal/pantalan` | The wiring (ADR 0010): `Start` builds the services and HTTP handlers from the adapters in `Edges`, runs startup recovery in order and starts the background workers; `cmd/pantalan` and the httpapi test seam both call it |
| `internal/domain` | Entities (`App`, `Deployment`, `Admin`, `Database`, `Backup`), the Sizes, the Limits, validation, sentinel errors |
| `internal/service` | Use cases (`AppService`, `AdminService`, `Deployer`, `AppLogs`, `CertificateService`, `Serving` (where each App's Domains are served: told by `AppService` and the Deployer what happened to an App, it updates the routes, then the Certificates, then the DNS records), `DatabaseService` with its Backups, restores and schedule, `AdminToolService`, `NodeService`, `AppNodes` (the lookup of an App Node, the one Pantalan is installed on or an added one, to do there all that Pantalan does on one: see "Reaching an App Node"), `Turns` (which work may run on each Node and, beside an Upgrade, on the install, and which waits or is refused), `UpgradeService`, which checks for a newer Release and asks the root runner for an Upgrade once `Turns` says the builds, Backups and restores have ended) and the port interfaces; `AdminService` owns every rule about the Admin, for both the Dashboard and `pantalan admin` (`admin show` only reads the store). `AppLogs` follows an App Log through the `ContainerLogs` port. Deleting an App is `Deployer.DeleteApp`, not `AppService`'s: it removes the containers, images and Deployment Logs (`Serving.Deleted` the routes, Certificates and DNS records), so it needs the runtime and the data dir that only the Deployer has, and it takes the lock `Start` read-locks, so no Deployment can be queued between its in-flight check and the removal |
| `internal/httpapi` | REST API (Admin Token or session cookie), sign-in and the session cookie, the Node overview's JSON, GitHub webhook, `/healthz`; mounts the Dashboard at `/`; the admin tools' proxy on the second port |
| `internal/dashtls` | Dashboard certificate (generate, load, renew, key pin) and the listener that redirects plain HTTP |
| `internal/sshclient` | The `SSH` port over `golang.org/x/crypto/ssh`: Pantalan's ed25519 key, signing in to a server it adds as a Node and running setup's commands there |
| `internal/nodelink` | Both ends of a Node agent's link: `Endpoint` and `Upgrade` (Pantalan's end, a `Link`: Docker, readings, Domains, health, Certificates, Traffic, loopback, and the relay of the Build Node's registry for an added App Node's pulls) and `Agent` (`pantalan agent`'s end, with an added App Node's proxy) |
| `internal/password` | Argon2id hashing of the Admin password into a PHC string |
| `internal/store/sqlite` | Nodes, App, deployment, Database and Backup repositories, the Usage points and the Admin's credentials (Admin and sessions) in SQLite, plus the schema migrations |
| `internal/source` | Git checkout |
| `internal/webhook` | The `WebhookSender` port over `net/http`: POSTs a Notification to the Notification Webhook, a Discord or Slack message when the URL's host is theirs, plain JSON otherwise. Its errors name the host only, never the URL, which carries a token |
| `internal/github` | The `GitHub` port over GitHub's REST API: a manifest's App, its installation, each call signed with the App's JWT (stdlib RSA); and the `Releases` port, Pantalan's own latest Release, asked without a credential. Its errors say only the method, path, status and GitHub's message |
| `internal/build` | The two builders: `Dockerfile` runs `docker build` with the App's Dockerfile path, context and stage, all relative to the checkout (validated in `domain.App` so they cannot leave it), the App's env vars as build secrets and their hash as `PANTALAN_ENV_HASH`; `Railpack` runs `railpack prepare`, then `docker buildx build` with the Railpack frontend of the same version, the App's env vars as build secrets. With `On` set (`BuildNode`), the same commands build on the Build Node through its buildx builder, pushing to the registry the image is named in, on the BuildKit image pinned there, and keeps the pinned zot registry there; `BuildNode` replaces either when it differs |
| `internal/runtime/docker` | Container lifecycle through the docker CLI, and what Databases and Apps need of it: volumes, limits, commands run inside a container, out-of-memory kills, the Node's totals. Local image operations use the shared Engine API transport in `internal/dockerengine` |
| `internal/health` | HTTP readiness probe |
| `internal/proxy` | Host-based reverse proxy (the `Router` port), counting each App's Traffic; serves the Dashboard at the Dashboard Domain |
| `internal/letsencrypt` | The `Certificates` port over autocert, one manager per Let's Encrypt authority, and the HTTPS listener's certificate lookup (tls-alpn-01 included) |
| `internal/queue` | In-process job queue |
| `internal/execx` | Shared helpers for running external commands |
| `internal/firewall` | A Node's Firewall: reads and changes ufw as root, the root helper's one-request protocol, and the `service.Firewall` port that asks it over the helper's socket |
| `internal/sessioncookie` | The Dashboard's session cookie (name, attributes, read, set, clear), shared by `httpapi` and `dashboard` so neither imports the other |
| `internal/dashboard` | Serves the embedded SPA: `index.html` for every page behind the session gate, the hashed assets (their brotli copies to a client that accepts `br`), the "frontend not built" page, and the security and cache headers |
| `internal/nodeinfo` | Read-only Node information: host health from `/proc` and `statfs`, the background sampler's ring, Docker through the Engine API on its unix socket, and the container event ring fed by its `/events` stream. It also follows a container's output for the App Log (`Docker.FollowLogs`, the `service.ContainerLogs` port), and reads an added Node for its Node agent (`AgentReader`) |
| `internal/publicip` | The Node's Public IP: `PANTALAN_PUBLIC_IP`, else the first public IPv4 on its interfaces, else `https://api.ipify.org`'s answer, looked up in the background and cached; it implements `httpapi.NodePublicIP` |
| `web` | The Dashboard SPA: its source in `web/app` (React, Vite, TypeScript) and the build in `web/dist`, which package `web` embeds into the binary |

## Decisions

- **Standard library first.** `net/http` routing, `log/slog` and
  `httputil.ReverseProxy` cover the scaffold. Add a dependency only when it
  replaces real code: `modernc.org/sqlite` and `golang.org/x/crypto` (Argon2id)
  so far. `tygo`, which generates the API's TypeScript types, is a Go
  `tool` dependency, so the binary doesn't depend on it.
- **The Dashboard is a React SPA over the one `/api/v1`**
  ([ADR 0003](adr/0003-react-spa-dashboard.md), superseding the
  server-rendered htmx Dashboard of [ADR 0002](adr/0002-server-rendered-dashboard-with-htmx.md)).
  Pages change without a reload, a log keeps streaming across pages, and
  charts answer hover. The Dashboard and automation share the resource
  API, but the Admin Token cannot replace a Dashboard session or use
  browser-only Account and Database tool actions. The build is
  embedded, so the binary stays one file; `go build` without Node still
  works and says the frontend isn't built. Sign-in needs JavaScript.
- **A small, locked frontend supply chain.** npm installs from the
  committed lockfile with `npm ci --ignore-scripts` in CI and the release,
  so no package runs code at install; Dependabot groups npm updates into
  one pull request a week; and a new runtime dependency's pull request
  says why it's needed (dev tooling is exempt). This is the frontend's
  "standard library first".
- **Docker CLI for container lifecycle, the Engine API for reads.**
  Deployments build, run, look up ports and remove containers through the
  docker CLI (`internal/runtime/docker`): it has no dependencies and its
  errors match what an operator sees. The Node overview's reads (container
  list, one-shot stats, images, info, version, `system/df` and the event
  stream) go through the Engine API on the unix socket with `net/http`
  instead (`internal/nodeinfo`): raw numbers rather than display strings,
  one-shot stats in milliseconds instead of a 2 s CLI call, and a real
  event stream. No SDK: the API version is negotiated from `/_ping`.
- **Built-in proxy rather than Traefik or Caddy.** There's no second process
  to configure and no label syncing; routes change atomically in memory.
  Coolify and Dokploy use Traefik, which is a valid alternative behind the
  same `Router` interface.
- **One SQLite file for all state** ([ADR 0001](adr/0001-single-sqlite-file-shared-by-service-and-cli.md)).
  `internal/store/sqlite` keeps apps and deployments in
  `$PANTALAN_DATA_DIR/pantalan.db` (`0600`, WAL) through `modernc.org/sqlite`,
  which is pure Go, so the binary stays a single static file. Every process
  that opens the file migrates it first: the numbered `.sql` files in
  `internal/store/sqlite/migrations` are embedded, forward-only and applied
  in one transaction, with the schema version in `PRAGMA user_version`. When
  migrations are pending the old database is copied to
  `pantalan.db.bak-<version>` first (the two newest copies are kept), and a
  database newer than the binary is refused. Tests use the same store on a
  temp directory; there is no in-memory store.

- **The Railpack frontend is pinned through the railpack binary.**
  Railpack recommends building a plan with the frontend of the version
  that wrote it, and each release publishes
  `ghcr.io/railwayapp/railpack-frontend:v<version>`. The Railpack builder
  reads the version from `railpack prepare`'s info file and uses that
  tag, so the installer's `RAILPACK_VERSION` pins both, and a bump is one
  place (plus the dev setup, which a test keeps in step). A development
  build of railpack (version `dev`) gets the untagged, latest frontend.

## Known simplifications

These are in the scaffold on purpose and are listed here so nobody mistakes
them for design:

- Containers publish on `127.0.0.1:<ephemeral>`. That port can change if
  Docker restarts the container; upstreams are refreshed only at startup.
  The production fix is a shared Docker network with the proxy reaching
  containers by name.
- The Dashboard listener is HTTPS-only with a self-signed certificate; see
  "Dashboard listener" above.
- One Admin and one shared Admin Token: no other users, roles or scoped API keys.
- Env values are stored in plaintext. Encrypt them at rest before real use.
  So are Databases' passwords, and Backups hold their data unencrypted.
- An admin tool's port is published on the Node's loopback, where the
  proxy reaches it, and asks for no password: any local user or process
  on the Node can reach it without the Dashboard's session (see
  [Administration](administration.md#databases-admin-tools)).

## Where it grows

```
internal/agent/           the Node agent on added Nodes (ADR 0012)
internal/compose/         docker-compose stacks
internal/backup/          Backups copied to S3-compatible storage
internal/auth/            more users, roles, scoped API keys
internal/events/          pub/sub for live logs and status over SSE
```
