# Development

How to run Pantalan from source, test the installer and cut a release.
New here? The [Contributing](../README.md#-contributing) section of
the README has the two-minute version.

## Requirements for building from source

- Go 1.26+
- Docker
- git
- Node 24.22.2 with npm (the version in `web/app/.nvmrc`), for the
  Dashboard SPA in `web/app` and for `make check`. `go build` and `go test`
  don't need it, so Go-only work never waits on Node.

- [Railpack](https://railpack.com), the version `deploy/install.sh` pins
  (`RAILPACK_VERSION`), and Docker's buildx plugin, only to deploy Apps
  with the Railpack build type.

Apps build from a Dockerfile, by default the one at the root of their
repository, or the path, context and stage set on the App; or, for a repo
with no Dockerfile, with Railpack: `railpack prepare` writes a build plan,
then `docker buildx build` builds it with the Railpack frontend of the
same version. Both see the App's env vars as build secrets (ADR 0018): a
Railpack build through its frontend (set `RAILPACK_*` ones to steer
it), a Dockerfile build with `RUN --mount=type=secret,id=NAME,env=NAME`,
after `ARG PANTALAN_ENV_HASH` for the steps that should rebuild when a
value changes.

## Run locally

### Set up a fresh VPS for development

[dev/setup-vps.sh](../dev/setup-vps.sh) gets a fresh Debian or Ubuntu server
(amd64 or arm64) ready for both ways of developing below. It installs Go
(the newest patch release of the version in `go.mod`, checksum-verified,
in `/usr/local/go`), Docker CE with the buildx and Compose plugins from
Docker's apt repository, Railpack (the version the installer pins,
checksum-verified), git, make, gcc (for `go test -race`), shellcheck, jq
and the GitHub CLI. It also adds you to the `docker` group.

For working on the repo with Claude Code, it also installs, in your home:

- [Claude Code](https://code.claude.com/docs/en/setup), with its native
  installer (it updates itself).
- [colgrep](https://github.com/lightonai/next-plaid/tree/main/colgrep),
  semantic code search, with its Claude Code hooks.
- [semble](https://github.com/MinishLab/semble), code search, installed
  with uv and set up as a Claude Code MCP server and sub-agent.
- [Matt Pocock's skills](https://github.com/mattpocock/skills), from a
  checkout of their newest release in `~/.local/share/mattpocock-skills`,
  linked into `~/.claude/skills`. This isn't the Claude Code plugin, which
  trails the releases. Their per-repo setup is already in
  [docs/agents](agents).

Run it as your normal user with sudo, so that user is the one it sets up:

```sh
curl -fL --max-time 120 -o setup-vps.sh https://raw.githubusercontent.com/jimcru21/pantalan/main/dev/setup-vps.sh
sudo sh setup-vps.sh --clone ~/pantalan
```

or `sudo sh dev/setup-vps.sh` from a checkout. `--user NAME` sets up a
user other than the one who ran sudo, `--go-version 1.26.1` pins a Go
release, and `--no-agent-tools` skips Claude Code and its tools. Run it
again any time: it moves Go, colgrep, semble and the skills to their newest
releases and leaves everything else as it is. It never touches the
firewall, and it refuses to replace a Docker that isn't Docker CE
(`docker.io`, snap). Then log out and back in so the `docker` group and
the new `PATH` apply, and run `claude` to sign in.

### Develop with Docker

The easiest way: all you need is Docker with Compose (no Go, git or
anything else on your machine).

```sh
docker compose up
```

The first start builds the dev image, then prints the Dashboard URL, the
dev Admin (`dev`) and its password (shown once) and the Admin Token. Sign
in at https://localhost:5173 and accept the browser's warning about the
self-signed certificate. Sign in with the Admin username and password.
To enable two-factor sign-in, [enroll an authenticator](administration.md#first-enrollment)
in **Settings → Account**.
The Dashboard is the React SPA in `web/app`
(ADR 0003), on Vite's dev server with Pantalan's certificate and `/api`
proxied to Pantalan on https://localhost:8443. Edits under `web/app/src`
show up in the open page at once (hot reload), with no refresh. Edit any
`.go` or migration file and Pantalan rebuilds and restarts within seconds
([air](https://github.com/air-verse/air) watches the checkout). A change
that doesn't compile prints the error and keeps the last good build
running.

8443 itself serves the Dashboard embedded in the binary, which is only
there once `make web` has built it into `web/dist` (air then rebuilds);
until then it serves a "frontend not built" page. Vite serves the SPA for
every path and doesn't send the CSP, so the page gate and the CSP are
only checked against the built binary.

Apps you deploy run in the stack's own Docker daemon (Docker-in-Docker, the
`docker` service), not in your machine's Docker, and are reachable through
the app proxy at http://localhost:8080 with their domain as the `Host`
header (`curl -H 'Host: myapp.example.com' http://localhost:8080`).

```sh
docker compose up -d                                             # in the background
docker compose logs -f pantalan                                  # follow the build and server output
docker compose logs -f web                                       # the SPA dev server's output
docker compose exec pantalan pantalan admin reset-password       # a new Admin password
docker compose exec pantalan cat /data/dev-secrets.env           # the Admin Token and webhook secret
docker compose down                                              # stop (data, apps and caches stay)
docker compose down -v                                           # stop and wipe everything: a fresh start
```

The stack's settings go in a `.env` file next to `compose.yaml` (ignored by
git). [.env.example](../.env.example) lists them all with their defaults:

```sh
cp .env.example .env
```

**On a VPS**, to open the Dashboard from your own browser, make the ports
listen on every address in `.env`:

```sh
PANTALAN_DEV_BIND=0.0.0.0
PANTALAN_DEV_HOST=203.0.113.10   # the VPS's public IP, for the printed URLs
```

then `docker compose up -d` and open `https://<public-ip>:5173` (the
API is on `https://<public-ip>:8443`). Docker's published ports bypass
ufw, so the provider's firewall or security group is what decides who can
reach them: open 8443 and 5173 (and 8080 to try the app proxy), ideally
only to your own IP. The Admin Token and webhook secret are random,
made on first start and kept in the data volume, because anyone who can
reach the API with the token can deploy containers on the VPS.

To open an App's test domain (`<name>.<public-ip>.sslip.io`) from the
internet, publish only the app proxy, on ports 80 and 443, where its links
point and where Let's Encrypt validates its Certificate:

```sh
PANTALAN_DEV_PROXY_BIND=0.0.0.0
PANTALAN_DEV_PROXY_PORT=80
PANTALAN_DEV_PROXY_TLS_PORT=443
```

The Dashboard and SPA stay on `PANTALAN_DEV_BIND`.

The `docker` service runs privileged, which Docker-in-Docker needs.

### Without Docker

With Go 1.26+, git and Docker on your machine (and Node for the SPA):

```sh
make run      # API (and the Dashboard built by make web) on https://localhost:8443, app proxy on :8080
make web-dev  # the SPA with hot reload on https://localhost:5173, /api proxied to make run
make check    # Go: vet, race tests, gofmt; SPA: type check, ESLint, Prettier, tests
```

`make run` doesn't rebuild on changes: stop it and run it again.
`make web-dev` uses the certificate `make run` keeps in `./data/tls`, so
start `make run` first.

### The Dashboard SPA

The Dashboard's frontend is a React, Vite and TypeScript SPA in `web/app`
([ADR 0003](adr/0003-react-spa-dashboard.md)), styled with Tailwind v4 and
shadcn/ui on the UI SDK base (`components.json`,
[ADR 0009](adr/0009-dashboard-components-on-ui-sdk.md); add a component
with `npx shadcn add <name>` in `web/app`, the pinned CLI). Pages are routed by React
Router and fetch through TanStack Query; log streams and the Notification
stream use `EventSource`.
The CSP forbids `<style>` elements, so nothing may inject one: no CSS-in-JS,
no shadcn/ui chart wrapper. React's `style` prop is fine.

```sh
make web-deps   # npm ci --ignore-scripts, from the lockfile (make does it when needed)
make web-check  # tsc, ESLint, Prettier and the tests (part of make check)
make web        # build into web/dist, which the binary embeds
make build      # make web, then go build: bin/pantalan with the SPA embedded
make types      # regenerate the API's TypeScript types from the Go structs
```

In `web/app`, `npm run format` fixes formatting and `npx vitest` runs the
tests in watch mode.

**Tests** render the whole app at a route with Vitest and React Testing
Library, and stub only `fetch` and `EventSource`
(`src/test/render.tsx` and `src/test/network.ts`). No hook or component is
mocked. A request no test handler answers fails the test, except the
shell's session check (`GET /api/v1/sessions/current`), which `renderApp`
answers as alice's live session unless the test's handlers say otherwise. Fixtures are typed
by the generated API types (`src/test/fixtures.ts`).

**Smoke tests** in `web/app/e2e` drive Chromium with
[Playwright](https://playwright.dev) against the binary built with its
embedded frontend. They're the only tests where the embedding, the session
cookie, the cross-origin check and the CSP work together. The suite starts
`bin/pantalan` itself, on free loopback ports with a fresh data dir and an
Admin made by `pantalan admin create`, and stops it at the end. Every test
fails if the browser's console reports a CSP violation. CI runs them in
the `smoke` job; they aren't part of `make check`.

The Automation API contract gate always runs, including for documentation
changes. On pull requests and pushes to `main`, CI selects the remaining checks
from the complete diff. Documentation-only changes skip those test jobs.
Dashboard-only changes skip the installer matrix, and changes limited to Go
unit tests skip browser and installer tests. Mixed changes run the combined
checks; unrecognized paths or an unavailable diff run all checks, as do release
tags.

```sh
make smoke-docker   # make build, then the suite in Playwright's Docker image
make smoke          # on this machine: make build, then npm run smoke in web/app
```

`make smoke` needs Chromium and its system libraries, installed once with
`npx playwright install --with-deps chromium` in `web/app`. Without them,
use `make smoke-docker`, which runs the suite in
`mcr.microsoft.com/playwright` at the version in `package.json`, as your
own user. One test deploys a real App (a `busybox` web server committed to
a throwaway git repo), watches its Deployment Log stream to `done` and then
reads the live container's App Log on the App's page, so
the suite needs `git` and Docker: `make smoke-docker` hands the container
this machine's Docker socket and `docker` CLI and runs it on the host
network. The test removes the App's container and image afterwards. Off CI
it is skipped when `docker` doesn't answer. With the binary already built, `npm run smoke -- --headed` (or
`--ui`, `-g <test name>`) in `web/app` runs it again. `PANTALAN_BIN` points
it at another binary. Tracing is disabled because the shared fixtures send
credentials in browser and API requests. CI retains only explicit screenshots;
mask or omit secrets when adding one.

**API types** in `web/app/src/api/generated` are generated from the Go
structs by [tygo](https://github.com/gzuidhof/tygo), a Go tool dependency
configured in `tygo.yaml`. They're committed, and CI fails when they're
stale: after changing a response struct, or adding one to `tygo.yaml`, run
`make types` and commit the result. Each Go package has one entry and one
output file: tygo silently ignores a second entry for the same package, so
add a new file to the package's `include_files` instead. Exported
constants come through too: a string the SPA must match exactly, like a
stream's event names, belongs in a Go constant the SPA imports, never
copied by hand.

### Frontend dependencies

CI and the release install with `npm ci --ignore-scripts`, so no package
runs code at install. Dependabot opens one grouped npm update a week for
minor and patch bumps, and a separate pull request for each major. It
skips TypeScript majors until typescript-eslint supports them, and
`@types/node` majors until `web/app/.nvmrc` moves to that Node major. A
pull request that adds a runtime dependency (one in `dependencies`, which
ends up in the bundle) must say why it's needed and why the platform or an
existing dependency won't do. Dev tooling in `devDependencies` is exempt.

### Test the installer

For the v1.0 Admin access checks and human sign-off, follow the
[secure Admin access drill](admin-access-drill.md).

`deploy/installtest` runs `deploy/install.sh` end to end in privileged
systemd containers, one fresh container per path, against two fake
releases built from your working tree (`v0.0.1` and `v0.0.2`, for the
upgrade and downgrade paths). It needs Docker and network access to the
distro and Docker apt repositories, and takes a minute or two per distro.

For installed Dashboard enrollment in Chromium, install the smoke test's
browser prerequisites and set `INSTALLTEST_ADMIN_BROWSER=1`. This embeds
the production Dashboard in the local fixture Releases, rather than a
placeholder page. Exact-asset VM qualification runs the same browser
enrollment against the candidate without rebuilding those assets.

```sh
make shellcheck                                 # lint the script (needs shellcheck)
make installtest                                # all four distros, on this machine's arch
INSTALLTEST_DISTROS=debian-12 make installtest  # one distro
```

The VM tier runs the paths containers can't (a real reboot, a global
IPv6 address with ufw's `IPV6=no`, snap Docker on Ubuntu 24.04,
`ssh.socket`, the upgrade from the previous published release) on KVM
VMs booted from each distro's official x64 cloud image.
`.github/workflows/installer-vm.yml` runs it nightly, by hand, and as the
release gate. Locally it needs x64 Linux with `/dev/kvm`, libvirt's
default network, `virt-install`, `qemu-img` and `cloud-localds`; without
them every path skips:

```sh
INSTALLTEST_VM_DIR=/var/lib/libvirt/images/pantalan-installtest make installtest-vm
```

### Qualify Local recovery point capture

```sh
INSTALLTEST_LOCAL_RECOVERY=1 INSTALLTEST_VM_REQUIRED=1 INSTALLTEST_SUBSTRATE=vm \
INSTALLTEST_DISTROS=debian-12 go test -tags installtest -count=1 -v -timeout 15m \
  ./deploy/installtest/ -run '^TestVMLocalRecoveryCapture$'
```

This uses four local fixture Releases to exercise live SQLite writes,
interruption, low space, three successful captures, retention and
integrity. It supplements `TestUpgradeFromThePreviousRelease`, which
uses the published predecessor and the candidate Release assets.

An Upgrade downloads the originating Release's `SHA256SUMS`, not its
binary, to check the installed binary before replacing anything. Local
recovery points are under `/var/lib/pantalan-recovery`, separate from
`pantalan.db.bak-*`. Keep that directory private: points contain plaintext
credentials. The installer will not prune a usable point to make space.
`--uninstall` retains the points; `--purge` deletes them.

The offline inventory convention for recovery tooling is:

- `pantalan local-recovery list` returns a JSON array, newest usable point
  first; `pantalan local-recovery validate <point-id>` returns the selected
  point's JSON or fails. Both require root. A recovery launcher must use its
  own trusted, independent executable, not the active installation's
  `pantalan`.
- Each completed directory has `manifest.json` (format 1, ID, Release,
  UTC `capturedAt`, architecture and `files`), `manifest.sha256` and a
  `files/` tree.
  Manifest file keys are absolute installation paths without the leading
  slash. Values give SHA-256, permission bits, UID and GID to restore;
  stored copies themselves stay root-only. Optional managed files absent
  from the manifest were absent from the source. Never restore an entire
  directory such as `/var/lib/pantalan`; only the validated members.
- Validation checks the saved binary, standalone SQLite state and
  compatibility, required settings, Dashboard TLS identity and all
  inventory digests. `.capture-*` directories are never usable points.
  Before replacement, validate the selected ID again while holding
  `/run/pantalan-installer.lock`. Do not reuse the active database's
  `-wal` or `-shm` sidecars.
- Capture supports the installer's fixed paths and uses the same 256 MiB
  consistent SQLite image limit as Installation Backup capture. Workload
  storage, Database Backup dumps, Volume Backups, and arbitrary paths
  referenced from custom systemd overrides are not captured.

### Drill a clean-Node recovery

Run on a disposable Linux Docker host with the installer prerequisites above,
Node/npm, OpenSSL and Chromium. Do not use a production Docker host, agent,
provider account or DNS Zone. The drill uses three Debian 12 systemd
containers as Nodes, each with its own Docker daemon. A separate Garage
container stores the artifact; its TLS listener is on the Docker bridge,
with generated credentials and a separate read-only retrieval key. No
ports are published to the internet. Package and fixture image downloads
need internet access. DNS for the drill Domain is scoped to the replacement
Node's resolver; no public records or Certificates are requested.

```sh
make web-deps
(cd web/app && npx playwright install --with-deps chromium)
INSTALLTEST_RECOVERY_DRILL=1 INSTALLTEST_DISTROS=debian-12 \
  go test -tags installtest -count=1 -v -timeout 30m ./deploy/installtest/ \
  -run '^(TestCleanNodeRecoveryDrill|TestRestoreInstallationBackupOnCleanNode)$'
```

The opt-in builds fixtures with the real Dashboard. Do not use the normal
installer CI fixture assets for this run: they do not contain the Dashboard.
The first test must pass, not skip, for evidence of recovery. The second test
exercises rejected inputs and installer interruption/retry with two Release
fixtures. Preserve the test names, environment and outcomes for human
acceptance of [#581](https://github.com/jimcru21/pantalan/issues/581); do not
keep credentials, cookies, keys or copies of the encrypted artifact in the
report. Offline verification and API or browser tests with fakes are not
substitutes for the drill.

After proving reconnection with the original trust, the drill simulates
a lost agent secret during partial completion. It re-enrolls the surviving
Node over SSH with an independently checked host key, then checks the
running Redis container and its newer data again.

`TestCleanNodeRecoveryDrill` checks two separate Deployments on the
replacement. The first runs after activation while still in Recovery Mode.
After full completion and a restart confirm that Recovery Mode has ended,
the drill commits and deploys a new revision. It checks for a different
Deployment ID and verifies the new HTTP response before and after another
service restart.

See the [operator runbook](administration.md#installation-backup-keys) for
disaster recovery and planned migration.

#### Historical acceptance record for #628

This run predates the separate post-recovery Deployment check. It verified
that the Deployment made during recovery survived the return to normal mode.

Both named tests passed on Linux amd64 with Debian 12 systemd Nodes,
Docker 29.10, Garage 2.6.0, Go 1.26.11, Node 24.22.2 and Chromium
161.0.8219.4 (Playwright 1.66.1). The run used two checkout-built Release
fixtures, `v0.0.1` and `v0.0.2`, not published binaries. The assets were
built first with `INSTALLTEST_RECOVERY_DRILL=1`,
`INSTALLTEST_BUILD_FIXTURES_DIR=<new-directory>` and
`go test -tags installtest -count=1 -run '^$' ./deploy/installtest/`.
The command above then ran with `INSTALLTEST_FIXTURES_DIR` pointing at
that directory.

- `TestCleanNodeRecoveryDrill` passed in about 95 s. After stopping the
  original Node, the drill retrieved a 345,730-byte encrypted S3 object
  using separate read access, verified it, and restored at a different IP.
  The original Admin signed in, the old session failed, and the original
  agent reconnected without changes to its trust material. Its running
  Redis container and post-backup value survived. The restored service did
  not contact S3 through recovery completion and normal restart.
- Chromium rejected mismatched manual DNS, then approved the corrected
  address. The new Deployment returned `drill response from a new Deployment`
  over HTTP. Partial completion and a blocked cache survived restart.
  After explicitly recreating and adopting the ephemeral cache, the
  Dashboard completed recovery; the Deployment and survivor still worked
  after normal restart. A new S3 copy was uploaded and retrieved explicitly.
- `TestRestoreInstallationBackupOnCleanNode` passed in 35 s. It rejected
  missing input files, corrupt or truncated artifacts, an untrusted signer,
  a wrong key, and a newer artifact on the older Release. Interrupted runs
  blocked ordinary installation, accepted an exact retry into Recovery
  Mode, and left active and retained destinations intact.

Not exercised: other distributions or architectures, a VM reboot,
production providers or managed DNS/Certificate issuance, and transfer of
App Volume or Database data. Neither test skipped on the named substrate.

### Drill App Volume recovery

Run on a disposable Linux Docker host with the
[clean-Node drill prerequisites](#drill-a-clean-node-recovery). Use the exact
revision under review, Go 1.26+, Node 24.22.2 and Playwright Chromium.
Do not reuse fixture assets built at another revision or without the
production Dashboard. This drill stops and restarts its own privileged
Debian 12 Nodes and mounts a temporary capacity-limited filesystem inside
the clean replacement. It uses its own Garage bucket and TLS endpoint
on the Docker bridge. No public credentials, DNS, registry or App data
are used; dependency and fixture image downloads need internet access.

```sh
git rev-parse HEAD
make web-deps
(cd web/app && npx playwright install --with-deps chromium)
INSTALLTEST_RECOVERY_DRILL=1 INSTALLTEST_DISTROS=debian-12 \
  go test -tags installtest -count=1 -v -timeout 30m ./deploy/installtest/ \
  -run '^TestAppVolumeRecoveryDrill$'
```

`TestAppVolumeRecoveryDrill` captures two real mounted Volumes on each App
Node and uses independent read access after shutting down both the
controller and added source. The older Installation Backup predates the
added App's capture. The production Dashboard selects the exact S3 object,
fences the source, restores to the clean replacement, and authorizes a
separate Deployment. The fixture checks the App's numeric non-root UID/GID,
file/directory modes, symbolic/hard links, and writes via routed HTTP. It
reviews mismatched and corrected manual DNS using a private resolver
fixture, checks other routes remain held, and rechecks the stale source
after its agent reconnects.

The drill also checks a forced stop, a failed upload and retry without
another App restart, capacity and occupied-target refusals, corrupted and
wrong-key input, and same-Node accidental loss, rollback and re-selection
after newer writes. It kills the controller during staging, forces the
second real Volume exchange to fail after the first succeeds, and restarts
before reconciliation and after a completed switch. It does not kill the
process during the exchange itself.
This is not a provider failover drill: it does not exercise public DNS or
Certificate issuance, live migration, VM reboot, or Database restore.
Save the exact tested commit, commands, environment and pass/skip outcomes
for the [#582 acceptance record](https://github.com/jimcru21/pantalan/issues/582).
Do not retain backup objects, credentials, cookies, or Recovery Keys with
the evidence. A failed or skipped run is not acceptance.

**Operator procedure:** [Recover App Volumes](administration.md#recover-app-volumes).

### Drill Node loss

Run on a disposable native Linux KVM host. Use Go 1.26+, read/write
access to `/dev/kvm`, an active `default` network on system libvirt,
`virsh`, `virt-install`, `qemu-img`, `cloud-localds`, a writable VM
directory that QEMU can access, Docker for Garage, and OpenSSL. The
guests need access to the release fixture and Garage's HTTPS listener
on the libvirt network, and network access for Debian cloud images,
packages and container images. Use the standard API-only installer
fixtures, not the browser recovery fixtures. Do not point the harness
at production Nodes, storage or DNS.

```sh
git rev-parse HEAD
git status --short
go test -tags installtest -c -o /dev/null ./deploy/installtest/
INSTALLTEST_NODE_LOSS=1 INSTALLTEST_VM_REQUIRED=1 INSTALLTEST_SUBSTRATE=vm \
  INSTALLTEST_DISTROS=debian-12 INSTALLTEST_VM_DIR=/var/lib/libvirt/images/pantalan-installtest \
  go test -tags installtest -count=1 -v -timeout 60m ./deploy/installtest/ -run '^TestVMNodeLossDrill$'
```

The drill creates five Debian 12 guests, at most three powered on at
once: the surviving controller, an original and replacement App Node,
and an original and replacement Build Node. It powers off only guests
it created and never restarts either fenced guest.

- **Management only:** Block the source App Node's outbound management
  link, not its workloads, for at least 10 seconds after it is confirmed
  unreachable. Probe public HTTPS every 500 ms with fresh connections
  and a 2-second timeout. Require at least three successful samples per
  stable phase, no failures or gaps over 3 seconds, and identical
  container IDs and start times. Separate PostgreSQL clients sample
  held and fresh connections about once per second; fresh connection
  setup is limited to 2 seconds and each query attempt to 4 seconds.
  Require the local backend and reads to persist, the remote held
  session to end and fresh queries to fail during the cut, and new
  cross-Node connections to work after reconnect. Missing samples,
  hung helpers and wrong data fail the drill. The first successful
  management operation is a protected Volume Backup; its intentional
  capture downtime is measured separately.
- **Fenced App Node:** Check that both selected Backups are readable
  with independent read-only credentials after powering off the
  source. Verify pre-mutation data after restoring the Database and
  Volumes, the Volume activation hold and explicit Deployment, both
  private clients, and trusted HTTPS with the original certificate
  leaf. HTTPS uses a host-local name-to-guest mapping and a trusted
  P-256 fixture Certificate, not public DNS or public CA issuance.
- **Build Node:** Keep the same HTTPS sampling and the recovered App's
  container identity through fencing, removal, fresh registration,
  build, registry pull and response verification. Require the new
  builder's name in both Log entries, a new Deployment and Docker
  image ID, and the changed response. Setup's test build and controller
  fallback do not count.

For [#587](https://github.com/jimcru21/pantalan/issues/587), keep a sanitized
record of the exact revision and working-tree status, date, architecture
and tool versions, fixture tags, commands and phase outcomes. Include
the measured interruption windows, sample counts and longest gaps,
SQL reconnect timing, protected Backup and restore checks, and build
attribution. Do not include raw logs, credentials, private keys or
artifacts. An explicit `TestVMNodeLossDrill` PASS with every phase run
and zero skips is required. Containers are not a substitute.

#### Node-loss verification record

On 2026-12-29 (UTC), the commands above ran from `edb36a30798d3deca1e140824cc0759e5002f973`
with uncommitted drill and installer-harness changes on Linux x86_64.
Host tools: Go 1.26.11, Docker client/server 29.10.2, virsh 10.0.0,
qemu-img 8.2.2, and OpenSSL 3.0.13. The normal API-only fixture tags
would be `v0.0.1` and `v0.0.2` with no published tags configured, but no
Release fixtures were built for this attempt.

- **PASS:** Compilation with `-tags installtest`.
- **FAIL before the named test started:** `TestMain` could not open
  `/dev/kvm` for read/write (`permission denied`). Preflight also found
  system libvirt socket access denied, `virt-install` and `cloud-localds`
  missing, and `/var/lib/libvirt/images` not writable by the test user.
- **Not run:** No guest or TLS storage fixture started. There were no
  measured samples, interruption windows, reconnect operation, restore
  checks or build attribution. No test ran or skipped; this is not
  acceptance evidence for #587.

After enabling KVM and libvirt access on the same host, both installer
fixture Releases (`v0.0.1`, `v0.0.2`) built and `TestVMNodeLossDrill` ran
on native amd64 Debian 12 guests. The clean
`2c4aa10529be7370f4a2b0de7e1438858afbf6ac` attempt failed at the first
Node-status request after cutting the link: the client's 10-second
deadline matched the server's 10-second wait for the Node agent.
The rerun used the same revision with an uncommitted drill-only change
to allow 15 seconds for API requests. The workload probe limits were
unchanged.

- **Management outage and reconnect passed.** HTTPS served the expected
  data with the original trusted leaf throughout: 150 good samples,
  zero failures, 509 ms longest gap over 74.938 s. The controller first
  reported the source unreachable 10.147 s after the cut; the confirmed
  outage lasted 36.369 s. The source reported reachable 15.205 s after
  removing the rule. The near client kept one backend for 73 held rows
  and made 72 successful fresh reads with no failures. The far client
  first failed a fresh read about 2 s into the cut, lost its original
  session after about 44 s, and had 31 fresh read failures. Fresh reads
  resumed about 16 s after rule removal, and a new session produced five
  rows. Container IDs and start times were unchanged.
- **Reconnect management operation passed.** The Volume Backup became
  Protected in 2.041 s. Its intentional capture caused two failed HTTPS
  samples, 499 ms apart; the next verified response followed 506 ms
  later. This interruption is separate from the management-only outage.
- **Fenced App Node recovery failed.** The source stayed off, HTTPS at
  the old target failed, both selected objects remained readable, and
  the replacement App Node enrolled. Creating the replacement
  PostgreSQL Database in the same Project returned HTTP 500. Neither
  data restore nor Build Node replacement ran. No test skipped; there
  is still no qualifying PASS for #587.

A diagnostic rerun reproduced the HTTP 500 and captured the controller's
error: `verify the private path to files: reach the Project bridge: http2: client connection lost`.
Database creation on the replacement tried to verify a private route to
the App still recorded as live on the fenced source. Another rerun
returned HTTP 503 at the same step. The diagnostic rerun's management
window again had no HTTPS failures (149 good samples, 510 ms maximum
gap). Neither rerun reached a restore or Build Node replacement.

#### Passing KVM run

On 2026-12-29 (UTC), `TestVMNodeLossDrill` passed in 570.29 s with no
skips. It ran the command above on the same Linux amd64 host, with both
groups active, `virt-install` 4.1.0 and `cloud-localds` from
`cloud-image-utils` 0.33-1. The base revision was
`2c4aa10529be7370f4a2b0de7e1438858afbf6ac`, with uncommitted drill timeout,
private relay, regression test and documentation changes. The API-only
Release fixtures were `v0.0.1` and `v0.0.2`. The guests ran `v0.0.1`;
the workload and storage fixtures used PostgreSQL 17 and Garage 2.6.0.

- **Management outage:** The controller reported the source unreachable
  10.141 s after the cut. The confirmed outage lasted 36.590 s; the Node
  reported reachable 15.214 s after rule removal. Over the 73.850 s
  HTTPS measurement window, 148 probes passed, none failed, and the
  longest gap was 507 ms. Container IDs and start times were unchanged.
  The near client kept one backend for 72 held rows and made 71 fresh
  reads without failure. The far client first failed a fresh read
  about 3 s after the cut, lost its original session about 45 s after
  the cut, and recorded 31 failed fresh reads. Fresh reads resumed about
  15 s after rule removal; a new session produced five rows.
- **Reconnect operation:** The Volume Backup became Protected in
  2.049 s. Intentional capture downtime caused two failed HTTPS samples
  501 ms apart; the next verified response followed 504 ms later.
- **App Node recovery:** The source stayed shut off. Both exact backup
  objects were still readable after fencing. Both clients read the
  pre-mutation PostgreSQL row by Internal name 1m39.342s after loss.
  The Volume set stayed held until explicit Deployment. Both clients,
  direct non-root file reads, and trusted HTTPS with the original leaf
  verified the restored data 1m45.927s after loss.
- **Build Node replacement:** Both builds and registry pulls were
  attributed to their respective Build Nodes. The replacement produced
  a different live Deployment and image and served `built-after-loss`
  by Internal name 1m47.391s after loss. The recovered App kept its
  container ID and start time. HTTPS had 219 successful probes, zero
  failures and a 507 ms longest gap over 1m49.392s.

**Operator procedure:** [Respond to Node loss](administration.md#respond-to-node-loss).

### Release

Move the `Unreleased` changes in `CHANGELOG.md` under the new version,
with the date and an upgrade note for anything that breaks, and merge
that first. Before tagging, choose the exact supported starting Releases
and name them in the Release notes, including any earlier intermediate
steps. Set the repository Actions variable `PANTALAN_UPGRADE_BASELINE` to
the maintainer-selected final stable v0.x Release, `v0.22.0`. Publish this
bootstrap Release before v1.0.0. Its only supported starting Release is
v0.21.0.

Generate and commit the policy for the bootstrap tag:

```sh
policy=$(deploy/release.sh prepare-policy v0.22.0 v0.22.0 v0.21.0) &&
  printf '%s\n' "$policy" > deploy/upgrade-path &&
  deploy/release.sh check-policy v0.22.0 v0.22.0
```

When preparing the v1.0.0 tag after the bootstrap is published, generate
and commit its replacement policy:

```sh
policy=$(deploy/release.sh prepare-policy v1.0.0 v0.22.0 v0.22.0) &&
  printf '%s\n' "$policy" > deploy/upgrade-path &&
  deploy/release.sh check-policy v1.0.0 v0.22.0
```

Only v0.21.0 → v0.22.0 is exempt from the Verification receipt. The
v0.22.0 → v1.0.0 hop requires a fresh receipt, and v0.21.0 → v1.0.0
is unsupported. For later Releases, pass the target tag, the same
baseline, and the exact list of supported source tags after it. An empty
list means fresh install and repair only. Release preparation publishes
`upgrade-path` for discovery and bakes the same policy into that Release's
installer.

Then push the `vX.Y.Z` tag. `.github/workflows/release.yml` refuses
pre-release tags and a missing or mismatched policy, then starts regular
CI and a clean asset build in parallel.
The installer's VM tier starts as soon as the build finishes and tests the
exact assets that will be published. v1.0.0 also requires the populated
Upgrade and recovery evidence below. Only after the applicable gates succeed
does the workflow attest the binaries' provenance, create a draft, upload
the assets and publish the Release with generated notes.
Before publishing v1.0.0, set the repository Actions variable
`PANTALAN_API_V1_REQUIRED` to `true`. If the job is waiting on this setting,
re-run the failed publish job after setting it. Leave it set after the first
v1 Release so missing Release metadata and tags cannot turn off the PR
comparison. The publish job rechecks the exact OpenAPI asset against the most
recently published stable v1 Release, even on a retry.

To build the same assets locally, from a clean checkout of the tag:

```sh
deploy/release.sh build v1.2.3 /tmp/pantalan-v1.2.3
```

### Qualify the populated v1.0 Upgrade

Follow the [Admin runbook](installation.md#prepare-and-validate-an-upgrade).
Use the published, stable bootstrap Release and the **unchanged** output of
the v1.0.0 candidate build. The release workflow takes the mandatory
`PANTALAN_UPGRADE_BASELINE` from maintainers, downloads that stable GitHub
Release and validates the complete asset set. It never picks the latest
v0.x Release for you. The designated bootstrap has to ship first: its own
publication does not depend on running the v1.0.0 qualification against it.

- Run on Debian 12, Debian 13, Ubuntu 24.04 and Ubuntu 26.04, on both
  `amd64` and `arm64`. Each row includes a real reboot verified by a new
  kernel boot ID, a populated Upgrade, offline SSH recovery, the failure
  matrix, a fenced clean-Node restore and the IPv6 firewall refusal. Ubuntu
  24.04 also checks that the installer leaves conflicting Snap Docker alone.
  The existing installer VM gate provides further SSH and packaging checks.
  Container tests, service restarts and rebuilt fixture Releases do not
  provide qualification evidence.
- Hosted `ubuntu-24.04` runs the amd64 rows with KVM. For arm64, register
  a dedicated, isolated native runner labelled `pantalan-qualification-kvm`
  (`self-hosted`, `Linux`, `ARM64`). GitHub-hosted arm64 without KVM is not
  equivalent. Provision QEMU aarch64, ARM UEFI/EDK2 firmware, `virsh`,
  `virt-install`, `qemu-img`, `cloud-localds`, `jq`, usable `/dev/kvm`,
  libvirt's active default NAT network, Node.js, and Playwright Chromium
  with its system libraries for the Dashboard confirmation. Provision a
  directory under `/var/lib/libvirt/images` writable by the runner and reachable by
  libvirt/QEMU. The VMs need outbound cloud-image, OS, Docker and asset
  access. Use an ephemeral trusted release runner, not one that also runs
  untrusted PRs. Native arm64 KVM hosts outside CI can reproduce the
  same procedure; a manual result does not override the publication gate.
- For a reproduction on either host, supply the already downloaded exact
  asset directories as absolute paths, pick one distro, and run from the
  repository root. Set `BASELINE` to `v0.22.0`, `DISTRO` to a matrix row,
  and `SOURCE_ASSETS` and `CANDIDATE_ASSETS` to
  the two directories. `INSTALLTEST_VM_DIR` must be usable by libvirt.

  ```sh
  INSTALLTEST_SUBSTRATE=vm INSTALLTEST_VM_REQUIRED=1 INSTALLTEST_DISTROS=\"$DISTRO\" \\
    INSTALLTEST_QUALIFICATION_BASELINE=\"$BASELINE\" \\
    INSTALLTEST_QUALIFICATION_BASELINE_DIR=\"$SOURCE_ASSETS\" \\
    INSTALLTEST_RELEASE_TAG=v1.0.0 INSTALLTEST_RELEASE_DIR=\"$CANDIDATE_ASSETS\" \\
    go test -tags installtest -count=1 -timeout=95m -run '^TestVMReleaseQualification$' -json ./deploy/installtest >drill.jsonl
  sh deploy/qualification.sh record \"$BASELINE\" \"$SOURCE_ASSETS\" v1.0.0 \\
    \"$CANDIDATE_ASSETS\" \"$DISTRO\" \"$(go env GOHOSTARCH)\" drill.jsonl \\
    >\"$DISTRO-$(go env GOHOSTARCH).json\"
  ```

- The drill checks an unsupported jump unchanged and drives the Dashboard,
  API, direct SSH, and automatic Upgrade paths with the exact installers.
  The scheduler uses a shorter tick against the drill's Release endpoint;
  it verifies a suspended daily check and a successful Upgrade after
  explicit resumption. The bootstrap's installer tier tests every
  declared published starting Release.
- The fault matrix uses an unavailable download endpoint, a killed installer
  during a stalled transfer followed by a VM reboot, corrupt download,
  real ENOSPC, a killed installer after atomic binary replacement but
  before Dashboard startup, a real SQLite migration failure, and a
  Dashboard bind failure after successful migration. The migration fault
  VM stages pending migration 0081 after the Local recovery point is
  captured, even if both Releases already know it. This does not claim
  there is a new schema migration between the published pair. It also
  checks mixed agents, missing and corrupt points, interrupted recovery,
  delayed rollback with newer writes, and retry suspension. The
  previously issued App Certificate fixture checks TLS continuity, not
  public issuance or renewal.
- Hand the same-run `qualification-<distro>-<arch>` JSON artifacts and
  workflow URL to [#590](https://github.com/jimcru21/pantalan/issues/590).
  They contain source/target tags, SHA-256 digests of both complete
  asset sets, platform and scenario outcomes, not secrets. Keep raw
  diagnostics and test credentials out of evidence. A failed, skipped,
  absent or incompatible row blocks v1.0.0 publication. Give the
  published baseline tag and its asset digests to
  [#589](https://github.com/jimcru21/pantalan/issues/589) for the API
  migration reference. The broader readiness checklist remains #590;
  human baseline selection and sign-off remain #586.

## Try it locally

The Dashboard port speaks HTTPS with a self-signed certificate (see
[Dashboard certificate](administration.md#dashboard-certificate)), so these local examples
pass `-k`. `TOKEN=dev` is `make run`'s token; with the Docker dev stack,
use the Admin Token it prints (also in `/data/dev-secrets.env`).

```sh
TOKEN=dev
API=https://localhost:8443/api/v1

# Create a Project to hold it; the response has its id
curl -sk $API/projects -H "Authorization: Bearer $TOKEN" -d '{"name":"demo"}'

# Register an app (repo needs a Dockerfile at its root)
curl -sk $API/apps \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"project_id":"<project-id>","name":"hello","repo_url":"https://github.com/<you>/<repo>.git","port":8080}'

# Serve it at a domain (the app proxy reads the Host header)
curl -sk $API/apps/<app-id>/domains -H "Authorization: Bearer $TOKEN" -d '{"hostname":"hello.localhost"}'

# Deploy it (body optional: {"ref":"<branch|tag|sha>"})
curl -sk -X POST $API/apps/<app-id>/deployments -H "Authorization: Bearer $TOKEN"

# Watch status and logs
curl -sk $API/apps/<app-id>/deployments -H "Authorization: Bearer $TOKEN"
curl -sk $API/apps/<app-id>/deployments/<deployment-id>/log -H "Authorization: Bearer $TOKEN"
curl -skN $API/apps/<app-id>/deployments/<deployment-id>/log/stream -H "Authorization: Bearer $TOKEN"
curl -skN $API/apps/<app-id>/log/stream -H "Authorization: Bearer $TOKEN"  # App Log

# Hit the app through the proxy
curl -s -H "Host: hello.localhost" localhost:8080
```

### Push to deploy

Point a GitHub webhook (content type `application/json`) at
`https://<node-ip>:8443/webhooks/github` and use `PANTALAN_WEBHOOK_SECRET`
as its secret. GitHub can't verify the self-signed certificate, so untick
**SSL verification** on the hook. That only stops GitHub checking who it's
talking to: every payload is still signed with the secret, and Pantalan
rejects any whose HMAC signature doesn't match. The traffic stays encrypted.

A repo read through a GitHub Connection needs no hook: the Connection's
GitHub App sends its pushes (marked `X-GitHub-Hook-Installation-Target-Type:
integration`), signed with the Connection's own webhook secret, and
Pantalan sets that App's hook to skip SSL verification when connecting.
Delete any hand-added hook on such a repo, or each push deploys twice.

## Layout

```
cmd/pantalan/            entrypoint; builds the adapters
compose.yaml, dev/        the Docker dev stack (docker compose up)
deploy/install.sh       the installer (a release asset)
deploy/release.sh       builds the release assets (used by release.yml)
deploy/installtest/     installer harness (build tag installtest)
internal/domain/        entities and rules
internal/pantalan/      wires services, handlers and workers from ports
internal/service/       use cases + port interfaces
internal/httpapi/       REST API, webhooks, middleware
internal/dashtls/       Dashboard certificate + HTTPS listener
internal/dashboard/     serves the embedded SPA: page gate, assets, headers
internal/store/sqlite/  SQLite repositories + migrations
internal/source/        git
internal/build/         dockerfile and railpack builders
internal/runtime/docker container lifecycle
internal/health/        readiness probe
internal/proxy/         reverse proxy
internal/letsencrypt/   Domains' Certificates from Let's Encrypt (autocert)
internal/queue/         deploy job queue
web/                    embeds web/dist into the binary (web/embed.go)
web/app/                the Dashboard SPA (React, Vite, TypeScript)
web/app/e2e/            Playwright smoke tests against the built binary (make smoke)
web/dist/               its build (make web), gitignored but for a placeholder
tygo.yaml               API types generated into web/app/src/api/generated (make types)
docs/                   architecture notes
```
