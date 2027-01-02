# Changelog

What changed in each release of Pantalan. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions
follow [Semantic Versioning](https://semver.org/): while Pantalan is v0.x,
a minor release may break the API.

## [Unreleased]

## [1.1.0] - 2027-01-02

### Upgrading from 1.0.0

- **v1.0.0 is the only supported direct Upgrade source.** From v0.22.0,
  upgrade to v1.0.0 first. Follow the [Upgrade runbook](docs/installation.md#prepare-and-validate-an-upgrade).
- This Upgrade still needs a fresh Verification receipt from an
  independent verifier: v1.0.0 accepts nothing else. Verification in the
  Dashboard is available once v1.1.0 is running.

### Added

- [Verify an Installation Backup in the Dashboard](docs/administration.md#verify-a-downloaded-copy-in-the-dashboard)
  before an Upgrade: choose the copy you downloaded and your Recovery Kit.
  The Recovery Key is sent to the Node for the check and is not stored. An
  independent verifier still works, and its receipts are the only evidence
  accepted while one is registered.

## [1.0.0] - 2026-12-30

### Upgrading from 0.22.0

- **v1 supports amd64 only.** Stay on v0.22.0 on arm64; arm64 support
  is deferred to v2.
- **v0.22.0 is the only supported direct Upgrade source.** Verify a
  recently captured off-Node Installation Backup and submit a fresh
  Verification receipt before upgrading. From v0.21.0, upgrade to
  v0.22.0 first. Follow the [Upgrade runbook](docs/installation.md#prepare-and-validate-an-upgrade)
  for preparation and SSH recovery.
- Review your automation against the [v1 API contract and migration guide](docs/automation-api.md).
  The compatibility policy covers the documented Admin Token API, not
  Dashboard-only endpoints.

### Added

- Publish the Automation API OpenAPI contract with the Release and check
  future changes for compatibility.
- Turn on authenticator-app two-factor sign-in in **Settings → Account**.
  It is off by default; existing authenticator enrollments stay enabled.
  Keep your Sign-in recovery codes off the Node. Admin Token automation
  and signed GitHub webhooks do not use Dashboard two-factor sign-in.

### Fixed

- A disconnected Project peer no longer blocks placing a workload on a
  reachable App Node. Existing assignments are unchanged; private requests
  to the disconnected peer still fail until it reconnects.

## [0.22.0] - 2026-12-29

### Upgrading from 0.21.0

- **v0.21.0 is the only supported direct Upgrade source.** Follow the
  [Upgrade runbook](docs/installation.md#prepare-and-validate-an-upgrade)
  and use the verified v0.22.0 installer. Finish builds, Backups and
  restores, then stop `pantalan.service` before running the installer
  over SSH from v0.21.0. Docker workloads keep their running or stopped
  state; the Dashboard and proxy can briefly be unavailable.
- Only **v0.21.0 → v0.22.0** can omit a Verification receipt. That
  exemption is not a backup: before the hop, use your existing backup
  procedure and check that you can retrieve and restore the copies
  independently of the Node. Keep installation state, Database Backups
  and App Volume Backups separately; Redis needs its own backup plan.
  Once on v0.22.0, [create and verify an Installation Backup](docs/administration.md#create-and-verify-an-installation-backup)
  retrieved from independent storage and keep the matching Recovery Kit
  and verifier private key off the Node. An Installation Backup does not
  contain Database contents or Volume files.
- v1.0.0 accepts only v0.22.0 and requires a fresh Verification receipt.
  A direct v0.21.0 → v1.0.0 Upgrade is unsupported. Exact-asset v1.0.0
  qualification remains open in [#659](https://github.com/jimcru21/pantalan/issues/659).

### Added

- Create signed, encrypted Installation Backups, download them or schedule
  daily S3 uploads, and verify retrieved copies on a trusted machine.
  [Restore on a clean Node](docs/administration.md#restore-on-a-clean-node)
  with the original fenced, then review and activate resources in
  Recovery Mode. This does not recreate lost workload data.
- [Back up and restore an App's complete Volume set](docs/administration.md#recover-app-volumes)
  with S3, manually or on a daily backup schedule. Capture needs a
  graceful App stop; it is not a live snapshot. Restore on the same Node
  with the prior files retained, or on a clean replacement after fencing
  the source. Verify the files before explicitly starting the App.
- [Restore PostgreSQL or MariaDB Backups from an exact S3 object](docs/administration.md#restore-a-database-backup-from-s3)
  using separate read credentials. Pantalan takes a safety Backup
  before replacing data.
- Configure an App's [Deployment health check](docs/administration.md#app-deployment-health-checks)
  path, timeout and grace period. A configured path requires a direct
  `2xx`; a failed replacement leaves the previous Deployment serving.
- Roll back a Git App to a successful Deployment's exact image without
  rebuilding. Pantalan protects five distinct Git-built images per App
  from automatic Local image cleanup. [Rollback](docs/administration.md#roll-back-a-git-app)
  uses current App settings and does not restore workload data; the
  exact image must still be available.

### Changed

- The Dashboard and API show the supported next Upgrade and blockers.
  Unmet prerequisites defer the Upgrade; an attempted failure or Local
  recovery suspends automatic Upgrades until an Admin explicitly resumes
  them after review.
- Before replacement, the installer captures a validated Local recovery
  point. The root-only `pantalan-recover` command works offline over SSH,
  even if Pantalan cannot start. It restores the matching Release,
  settings, identity and SQLite state, losing later installation changes
  and potentially reviving older credentials. It does not roll back
  workload data. Points contain plaintext credentials, share the Node's
  failure risk and have a 256 MiB SQLite image limit. See
  [Rolling back](docs/installation.md#rolling-back) for the fenced
  v0.21.0 recovery procedure and the clean-Node fallback.

### Fixed

- Interrupted Template Setups resume provisioning and first Deployments
  in the saved plan order.
- On App Node reconnect, Pantalan refreshes the address of the Deployment
  actually serving each route, including the source route during an App move.

## [0.21.0] - 2026-12-25

### Added

- In a Template Setup, choose a Cloudflare Zone and enter a subdomain
  or `@` for the Zone root when filling in an App Domain. You can still
  enter a full hostname, and review shows the full hostname before Setup.

### Changed

- The Dashboard groups Admin navigation and shows loading states that
  match the destination page. Settings is organized into **System**,
  **Network**, and **Account**, and warns before leaving unsaved changes.
- The App Overview keeps the header in place as data loads and makes
  active Deployment progress easier to see.

## [0.20.0] - 2026-12-25

### Added

- **Project → Add → Templates** can now deploy a Template into an existing
  Project. Review the Apps, Databases, Volumes, and Domains before
  confirming. Save any generated credentials when they are first shown;
  Pantalan does not show them again.
- **Template Setups** tracks created resources, blockers, and each App's
  first Deployment. Setups continue after you close the Dashboard and
  recover after a restart. Public DNS and Certificates are tracked
  separately from Deployment health.

### Upgrading from 0.19.1

- Back up Pantalan before upgrading. This release adds SQLite migrations;
  downgrading to 0.19.1 requires restoring a pre-upgrade backup.

## [0.19.1] - 2026-12-24

### Fixed

- **Templates → Refresh** can now load the official Catalog when GitHub
  signs its release with the newer attestation format.

## [0.19.0] - 2026-12-24

### Added

- **Project → Add → Templates** lets you browse the official Catalog
  and read Template guides without deploying anything. Admins can
  refresh the Catalog from the Dashboard. If a refresh fails, Pantalan
  keeps the last verified Catalog, if one is available.

### Upgrading from 0.18.0

- Take a backup before upgrading. This release adds a SQLite migration;
  downgrading to 0.18.0 requires restoring a pre-upgrade backup.

## [0.18.0] - 2026-12-24

### Upgrading from 0.17.1

- Before upgrading, enable Cloudflare proxying for any DNS records you
  manage manually for Domains using Cloudflare Origin CA. Direct requests
  to these Domains now return 403, even for redirects.

### Added

- **App → Logs → HTTP Access Log** shows recent proxy requests on the
  Serving App Node. Filter by text or response status. Capture is off by
  default and keeps requests only in memory. Paths can contain secrets
  even though query strings are omitted.

### Changed

- **App Log** shows recorded timestamps, wraps long messages and lets
  you filter by literal text.

## [0.17.1] - 2026-12-23

### Changed

- Page headers give status and details more room on narrow screens.
  Overview keeps Node health, name, and uptime visible, with system and
  load readings under **Node details**.
- **Deploy without cache** is under **Deploy options** for Git Apps.
  Ordinary **Deploy** remains available directly.

### Fixed

- Stopping or restarting a Database with Persistence off asks for
  confirmation before discarding its data.
- Keyboard focus follows the visible order of App and Database actions.
  The mobile tab strip stops fading once the last tab is in view.

## [0.17.0] - 2026-12-23

### Upgrading from 0.16.0

- If phpMyAdmin is already running, recreate the Project's phpMyAdmin
  container after upgrading, when no import is active, to apply the new
  timeout.

### Added

- **Settings → Cloudflare Connection → Refresh zones** discovers zones
  available to the saved API token without asking you to paste it again.
- **App Domains** accepts `@` as the root of a selected Cloudflare zone,
  so it can redirect to a serving Domain such as `www`.

### Fixed

- A Node can verify protection for Docker-published ports when Pantalan's
  shared SSH bans are active.
- phpMyAdmin imports can run for up to 20 minutes instead of 10. The Upload
  limit is unchanged.

## [0.16.0] - 2026-12-22

Limit public requests per App and manage service-specific IP bans from
the Dashboard.

### Added

- **App Settings → Rate limit** caps public requests per client IP without
  a Deployment. Apps can also opt in to temporary IP bans for repeated
  rate-limit rejections. Both settings are off by default.
- **Security → Bans** and each Node's **Bans** page show where bans started,
  where they're enforced, and when they expire. Admins can lift a ban from
  the Dashboard. New SSH bans are shared with managed SSH listeners only;
  App bans apply to the opted-in App's public Domains, including after a move.
- **Deploy without cache** reruns build steps for one Git App Deployment.
  The Deployment Log shows the build Node and cache mode for Git Apps,
  and phase timings for Git and Image Apps.
- **Nodes → Images** shows Local images and lets Admins remove unused copies.
  Automatic cleanup is off by default. Enable it to remove verified
  Pantalan-managed Local images observed unused for at least seven days
  and see each Node's last cleanup result.

### Changed

- Scrolling up pauses App, Deployment, and Database log views without
  stopping their streams. **Jump to latest** resumes following.
- The Notifications bell is in the page header. Clear individual
  Notifications there or clear all from the Notifications page.
- Security separates Firewall, SSH, and Bans into tabs. Firewall exceptions
  and SSH sign-in changes can be reviewed before they are applied.
- App Settings makes unsaved changes and invalid fields easier to spot
  and asks before leaving with unsaved edits.

### Fixed

- The Dashboard asks for confirmation before starting a Deployment when
  Volume files are pending deletion, and links to Volumes to undo removals.
- The env vars editor keeps changes made while an earlier save is in
  progress and marks those changes as unsaved.

## [0.15.0] - 2026-12-21

Choose an App Node for each App and Database independently. Workloads in
the same Project can still connect by Internal name across Nodes without
publishing Database ports.

### Upgrading from 0.14.1

- Projects no longer pick an App Node. Existing Apps and Databases keep
  their assignments and live Deployments; Upgrade does not move them.
- API clients should stop sending or reading `node_id` on Projects.
  Choose `node_id` when creating an App or Database if more than one App
  Node is eligible. Read that Node's capacity at
  `GET /api/v1/nodes/{id}/capacity` instead of the Project capacity route.
- `PUT /api/v1/apps/{id}` changes the App's Project without changing its
  Node and no longer returns `moved_to_public_ip`. To move an App
  without Volumes, use `POST /api/v1/apps/{id}/move` with `node_id`.
  A deployed App moves its live revision in a Deployment and a stopped
  App stays stopped. Check `pending_node_id` and `serving_node_id` on the
  App to distinguish its destination and the Node currently Serving it.

### Changed

- Choose an App Node when creating an App or Database. The Dashboard
  preselects it when only one App Node is eligible.
- Move an App without Volumes to another Node from the Dashboard. A
  deployed App keeps Serving on its original Node until the move
  succeeds. Databases and Apps with Volumes cannot move between Nodes.

## [0.14.1] - 2026-12-21

Store new Database Backups in an S3-compatible bucket without moving
existing Backups.

### Upgrading from 0.13.1

- Local storage stays the default. To switch, configure a private bucket in
  **Settings → Backup destination**, then take and retrieve a manual Backup
  before relying on scheduled Backups.
- Download S3 Backups from the bucket using the location shown in the
  Dashboard. Dashboard download and restore still work only for local
  Backups. Set bucket lifecycle rules for S3 retention.

### Added

- Choose UpCloud, Hetzner, or a custom S3-compatible destination for new
  manual, scheduled, and before-restore Database Backups.
- Pantalan validates each Backup locally and removes the staging file only
  after the upload is confirmed. If the upload fails and a validated file
  remains, the Backup row shows its path so you can recover it.

### Fixed

- Enabling SSH brute-force protection can verify brief OpenSSH connections
  even when the system journal does not retain the SSH service metadata.

## [0.13.1] - 2026-12-21

### Fixed

- A Node can verify protection for Docker-published ports while Pantalan's
  SSH brute-force protection is enabled. Other custom nftables rules
  remain unsupported.

## [0.13.0] - 2026-12-21

Manage SSH security and direct access to Docker-published ports from the
Dashboard. Node inventory gives Docker details their own page, and the
Overview links to issues you can act on.

### Upgrading from 0.12.0

- Upgrade from the Settings page's **Upgrades** panel. Added Nodes update
  their agents automatically when they connect.
- SSH brute-force protection and blocking direct access to Docker-published
  ports are opt-in. Before enabling Docker port protection, review any
  bindings that clients need to reach directly. A Firewall allow rule
  does not grant a published port exception. If Pantalan cannot verify
  the default blocks at startup, Docker waits rather than publishing
  unprotected ports.

### Added

- **Security** shows each Node's SSH listening ports and sign-in policy.
  You can restrict password sign-in or direct root login. Keep your
  current SSH session open and test a new one before confirming: the
  Node restores the previous settings if you don't confirm within five
  minutes or if it reboots first.
- Enable Pantalan's SSH brute-force protection per Node, view active IP
  bans, and lift individual bans. An SSH jail you already manage is
  read-only in the Dashboard.
- On supported Nodes, block direct access to Docker-published ports
  separately from the Firewall switch. Allow individual bindings as
  exceptions. An exception survives a restart of the same container,
  but does not apply to a replacement container.

### Changed

- Move Docker details from the Overview to Node inventory. Search and
  filter Containers and Images, browse 25 results per page, and sort
  Images by size.
- The Overview groups issues that need attention and links to the affected
  Apps, Domains, or Nodes.

## [0.12.0] - 2026-12-20

Manage each Node's Firewall from the Dashboard. The Dashboard also
downloads pages on demand and polls Apps without reading their full
Deployment histories.

### Upgrading from 0.11.0

- Upgrade from the Settings page's **Upgrades** panel. Pantalan snapshots
  its database to `pantalan.db.bak-<schema version>` before applying the
  new Deployment indexes and counting existing Deployments.
- Keep `/var/log/pantalan-install.log` through the first Upgrade. The
  installer uses it to recognize completed installs that predate the
  install marker and preserve the Admin's ufw and SSH choices.
- If the installer reports a blocked Required port, review the conflicting
  rule before retrying. It checks Required ports before retiring old allows.

### Added

- The Dashboard's new **Security** page shows the Firewall of the Node
  Pantalan is installed on: whether it is on, whether each Required port is
  open, and every ufw rule, yours included. `GET
  /api/v1/nodes/node/firewall` answers the same. The installer, an Upgrade
  included, sets up a root helper for it that only the `pantalan` user can
  reach, `pantalan-firewall.socket`; `--uninstall` removes it.
- An added Node's page, the Build Node's included, shows its Firewall the
  same way, read by its Node agent, and `GET /api/v1/nodes/{id}/firewall`
  answers it.
- Ports are opened and closed from the Firewall panel, on any Node: **Open
  port** takes a port or range, its protocol, and optionally a source and a
  note, and any rule that isn't a Required port's can be closed, hand-made
  ones included. A Required port with no rule is opened with one click. The
  API has `POST /api/v1/nodes/{id}/firewall/rules` and `DELETE
  /api/v1/nodes/{id}/firewall/rules/{rule}`.
- A port's rule, whoever made it, has **Edit**, which changes its port,
  protocol, source and note. The new rule is in place before the old one
  goes, so SSH can be limited to one address without ever being closed. The
  API has `PUT /api/v1/nodes/{id}/firewall/rules/{rule}`.
- The Firewall panel's switch turns a Node's Firewall on and off, on any
  Node. Turning it on lists what stays reachable, installs ufw if it is
  missing, and opens the Required ports and SSH before ufw goes on; an SSH
  rule of yours is left as it is. It is refused where it could break Docker
  or cut off IPv6. Turning it off keeps the rules. After an install with
  `--no-firewall`, turning it on sets `PANTALAN_FIREWALL` to `ufw`, so later
  runs of the installer keep Pantalan's rules. The API has `PUT
  /api/v1/nodes/{id}/firewall`.
- Where a Node's Firewall isn't the whole story, its page says so: it lists
  the containers whose ports Docker publishes on every address, which
  Docker forwards ahead of ufw, and warns when ufw's default lets in ports
  no rule is about, with the command that changes it.

### Changed

- Running the installer again, an Upgrade included, leaves the Firewall of
  the Node Pantalan is installed on as the Admin set it: a ufw that is off
  stays off, and an SSH rule that was removed or limited to a source isn't
  added back, including on the first Upgrade to this Release. The rules
  for the app proxy, Dashboard and admin tools still follow the settings.
  An Admin who moves SSH to another port opens that port themselves.
- The Dashboard downloads each page when opened. Sign-in no longer
  downloads charts or other pages, and a tab left open across an Upgrade
  offers a reload if it can no longer load a page.
- The Apps list and App pages poll without reading entire Deployment
  histories. The Dashboard asks Docker only for matching containers
  when reading an App's or Database's current Usage. The Node overview
  and its Containers tab share a recent Docker summary.
- The Nodes list and Usage collection read several Nodes and Databases
  at once, so slow responses are less likely to delay other results
  or cost them Usage points.

## [0.11.0] - 2026-12-18

Redis joins PostgreSQL and MariaDB as a Database engine, a Deployment can
be cancelled, and builds on a Build Node send only the layers that
changed. Upgrade from 0.10.0 with Upgrade on the Settings page's Upgrades
panel.

### Upgrading from 0.10.0

- Check that nothing else on this Node listens on `127.0.0.1:5000`
  (`sudo ss -ltnp 'sport = :5000'`), a registry of your own for example.
  Pantalan now listens there, with or without a Build Node, and doesn't
  start while the port is taken.
- The upgrade changes two tables. The database is snapshotted to
  `pantalan.db.bak-<schema version>` first.
- API clients that read `docker_upgraded_at` or `docker_upgrade_error`
  from `GET /api/v1/nodes/{id}` must read `refreshed_at` and
  `refresh_error`. A Deployment's status can now also be `cancelled`.
- A build that takes over an hour now fails its Deployment.

### Added

- Redis is a third Database engine, versions 8.4 to 8.12, with a Size, a
  generated password and a Connection URL like the others. The Admin
  picks its **Persistence** at creation, for good. On: its data survives
  restarts, and writes fail once the data fills the memory its Size gives
  it. Off: nothing is kept on disk, its data is gone whenever it stops,
  restarts, is resized or Crashes, and the least recently used data is
  dropped once the memory is full. A Redis Database has no Backups
  (every Backup route answers `409`), no admin tool, no username and no
  database name. `POST /api/v1/databases` takes `persistence`
  (`true` or `false`), required for Redis and refused for the other
  engines. Changing its password doesn't restart it, so with Persistence
  off it keeps its data. Its Usage shows its open connections and, as its
  data size, the memory its data takes.
- The Admin can cancel a Deployment while it is queued or building,
  from its Deployment Log or its page, or with
  `POST /api/v1/apps/{id}/deployments/{deployment-id}/cancel`. Its
  build stops, on the Build Node too, and it ends `cancelled`: no
  Notification, and the App's live Deployment goes on serving.
- The Build Node's page has **Refresh now**, which runs its Node refresh
  at once: Docker's packages, then BuildKit and the Build Node's
  registry back on Pantalan's versions.
- The env editor's "Apps in this Project" list shows each App's public
  URL next to its Internal name, with a Copy button, for a value the
  browser needs.

### Changed

- **Breaking:** the daily Docker upgrade of added Nodes is now the daily
  Node refresh, and `GET /api/v1/nodes/{id}` says `refreshed_at` and
  `refresh_error` in place of `docker_upgraded_at` and
  `docker_upgrade_error`.
- Each App's Railpack builds use package-manager and framework caches
  of their own, keyed by the App's ID, so no App's build reads what
  another App's build cached, across Projects included. An App keeps its
  cache when renamed; a deleted App's is cleared by BuildKit's own
  cleanup in time. The first Railpack build of each App after upgrading
  starts with an empty cache.
- A Dockerfile build sees all of the App's env vars as build secrets, as
  a Railpack build already does, never as build arguments (ADR 0018), so
  values a frontend bundles at build time (`NEXT_PUBLIC_*`, `VITE_*`)
  get into the image. Read one in a step with
  `RUN --mount=type=secret,id=NAME,env=NAME`. Every Dockerfile build also
  gets the `PANTALAN_ENV_HASH` build argument, a sha256 of the values:
  declare `ARG PANTALAN_ENV_HASH` before the steps that read them so they
  rebuild when a value changes. A Dockerfile that reads none builds as
  before. The same holds on the Build Node.
- A Deployment still building an hour after it started building fails,
  saying the build took longer than its time limit, and its worker goes
  on to the next Deployment; a build on the Build Node stops there too.
  Time queued doesn't count.
- Every build's Deployment Log says how long it took, on this Node as
  well as on the Build Node.
- A build on the Build Node pushes its image to a registry there, and
  this Node pulls it through the Node agent's link, so only the layers
  it lacks cross: unchanged base layers no longer do on every
  Deployment (ADR 0019). The Deployment Log says how long the pull took
  and what it moved. A failed push or pull fails the Deployment.
- With a Build Node, an App on an added App Node is pulled by that Node's
  own Docker from the Build Node's registry, through Pantalan, so only
  the layers it lacks cross its link and the image never lands on this
  Node, which used to send it all of it on every Deployment. A failed
  pull fails the Deployment. Without a Build Node, this Node still sends
  the image.

### Fixed

- A Deployment to an added App Node waits for its Node agent, up to 30
  seconds to connect and then up to 2 minutes to replace itself with
  Pantalan's version, instead of failing at once. So one queued across an
  Upgrade or a restart of Pantalan no longer fails while the Node agents
  connect again. It stays queued while it waits. If the Node agent
  couldn't replace itself, the Deployment fails saying so, where it used
  to run on the old Node agent.
- A Deployment to an added App Node and that Node's daily Node refresh
  wait for each other, so Docker is no longer upgraded there while a
  Deployment pulls or loads its image, starts or is health checked, which
  could fail it. A Deployment that waits says so in its Deployment Log,
  can be cancelled meanwhile, and the wait doesn't count towards the
  build time limit. One still building elsewhere holds no Node refresh up.
- The daily Node refresh of an added App Node waits for the Backups,
  restores, starts, Size changes and password changes of the Databases
  there, so Docker is no longer upgraded under them, which could fail a
  Backup or leave a MariaDB restore half loaded. New ones are refused with
  409, naming the Node, until the refresh has ended; a scheduled Backup is
  skipped and taken by the next check.
- An App that goes live while Pantalan can't read its list of Apps is
  routed to its new container, where its Domains used to stay on the one
  being removed.
- The tooltip of the Overview's sparklines and the Usage charts is one
  readable box, without the browser's own tooltip beside it.

## [0.10.0] - 2026-12-17

The Overview shows how much memory and CPU Pantalan itself uses, and a
Domain on Cloudflare Origin CA puts its Zone on Full (strict) without a
trip to Cloudflare's dashboard. Upgrade from 0.9.0 with Upgrade on the
Settings page's Upgrades panel.

### Upgrading from 0.9.0

- Nothing to do on this Node's database: the upgrade changes no tables.
- Replace the Cloudflare Connection's token on the Settings page with
  one that has Zone Settings Edit in place of Zone Settings Read. Until
  then the token shows the permission as missing, and a Domain on
  Cloudflare Origin CA warns about its Zone's SSL mode as before.
  Saving the new token puts every Zone holding such a Domain on Full
  (strict).

### Added

- The Overview's Memory tile shows how much memory Pantalan itself uses:
  the cgroup it runs in, so the programs it starts count too, less the
  file cache the kernel can take back. Its sparkline draws Pantalan's
  last 10 minutes as a quieter second line, and hovering it shows both
  values. `GET /api/v1/node` gives it as `host.pantalan`, or
  `host.pantalan_error` when the cgroup can't be read.
- The Overview's CPU tile shows how much CPU Pantalan itself uses, as a
  share of all of the Node's CPUs, from the same cgroup, with its own
  quieter line on the sparkline and both values on hover.
  `GET /api/v1/node` gives it as `host.pantalan.cpu_ratio` and
  `cpu_history`. A Deployment's build runs in Docker, so its heavy work
  shows in the Node's figures, not Pantalan's.

### Changed

- **Breaking:** the Cloudflare Connection's token asks for Zone Settings
  Edit in place of Zone Settings Read, ahead of Pantalan setting the SSL
  mode of a Cloudflare Origin CA Domain's Zone to Full (strict). The API
  names the permission `Zone Settings Edit`, and a token made with Zone
  Settings Read shows it as missing until it is replaced.
- A Domain added on Cloudflare Origin CA, or switched to it, puts its
  Zone's SSL mode on Full (strict) unless it is on it already, so it
  works without a trip to Cloudflare's dashboard (ADR 0017). The mode
  covers the whole Zone, and Pantalan never puts it back. Without Zone
  Settings Edit, or when the change fails, the Domain is still added
  and its row warns about the mode, as before.
- Saving or replacing the Cloudflare token puts every Zone holding a
  Domain on Cloudflare Origin CA on Full (strict) the same way, so
  Domains added before, or before the token had Zone Settings Edit, are
  fixed without touching each one.

## [0.9.0] - 2026-12-17

Change any DNS record of a Zone from the DNS page or the API, and a
visitor who leaves before an App answers no longer counts as an App
error. Upgrade from 0.8.0 with Upgrade on the Settings page's Upgrades
panel.

### Added

- The API changes any DNS record of a Zone the Cloudflare Connection
  sees: `GET` and `POST /api/v1/zones/{zone}/records`, and `PUT` and
  `DELETE /api/v1/zones/{zone}/records/{id}`, for A, AAAA, CNAME, MX,
  TXT, SRV and CAA records. Records live only in Cloudflare (ADR 0016).
  Changing or deleting the A record Pantalan keeps for a Domain sets that
  Domain's record by hand, and any other change at a Domain's hostname
  has its record kept again, so deleting a record in conflict lets
  Pantalan keep the Domain.
- The DNS page lists every Zone the Cloudflare Connection sees, busiest
  first, and opens each in a window that shows its DNS records, read
  from Cloudflare, and adds, edits and deletes them. The page leads
  with the Domains whose record needs attention, each with its reason
  and a Replace button, and lists the Domains set by hand with the IP
  their A record points at.

### Changed

- The DNS record badges read "DNS kept" and "DNS set by hand" instead
  of "DNS managed" and "DNS manual".

### Fixed

- Replacing the DNS records of a Domain whose record the Admin had kept
  by hand now hands it back to Pantalan for good; before, Pantalan
  stopped keeping it again at the next restart.
- A visitor who leaves before an App answers (a closed tab, a client
  timeout) no longer counts as an error in the App's Traffic or logs an
  `upstream error` warning: the request counts, with the time the
  visitor waited, answered 499 instead of 502.

## [0.8.0] - 2026-12-17

Each Project has an Upload limit for its phpMyAdmin, Pantalan has a logo,
and the proxy and the first Dashboard load are faster. Upgrade from 0.7.2
with Upgrade on the Settings page's Upgrades panel.

### Upgrading from 0.7.2

- Nothing to do on this Node: the upgrade adds a column, and every
  Project starts with an Upload limit of 512 MB. The database is
  snapshotted to `pantalan.db.bak-<schema version>` first.
- API clients must change: `PUT /api/v1/projects/{id}` requires both
  `name` and `upload_limit_mb`, so a rename sends the Project's
  current Upload limit along.

### Added

- **Upload limit.** Each Project has an Upload limit, the largest file
  its phpMyAdmin takes, such as a dump to import: 512 MB until you
  change it, from 2 to 10240 MB, from the Upload limit button on the
  Project's page while it has a MariaDB Database. Saving a new limit
  closes the Project's phpMyAdmin if it is open. See
  [Databases' admin tools](docs/administration.md#databases-admin-tools).
- **A logo.** Pantalan has one: a wooden passenger boat, puffing. It is
  the browser tab's icon and replaces the "P" in the sidebar and on the
  sign-in screen.

### Changed

- **Faster proxy under load.** The proxy keeps connections to Apps open
  and reuses them, instead of opening a new one for most requests when
  several come at once. A busy App answers more requests, sooner.
- **Faster first Dashboard load.** The Dashboard's scripts and styles
  are sent brotli-compressed to browsers that accept it: about 330 KB
  instead of 1.3 MB on the first load, and after an upgrade.

### Fixed

- The proxy no longer asks an App for gzip when a visitor didn't: the
  App gets the visitor's `Accept-Encoding` as sent, and its answer
  reaches the visitor as the App wrote it, `Content-Length` included.

## [0.7.2] - 2026-12-16

The DNS page lists only the DNS records Pantalan keeps in Cloudflare.
Upgrade from 0.7.1 with Upgrade on the Settings page's Upgrades panel.

### Fixed

- The DNS page no longer lists Domains set by hand: their records are not
  Pantalan's to keep, and with no Cloudflare Connection every row was one.
  They still show on their App's Domains tab, and the page's A record IPs
  and zones still count them.

## [0.7.1] - 2026-12-16

The App Log of an App with long log lines opens in under a second.
Upgrade from 0.7.0 with Upgrade on the Settings page's Upgrades panel.

### Fixed

- Opening an App whose log has long lines no longer takes about 6 s to
  show its App Log: a log stream now renders once an animation frame
  instead of once a line, so the last 200 lines show in one go.

## [0.7.0] - 2026-12-16

Pantalan keeps Domains' DNS records in Cloudflare, and can get their
Certificates from Cloudflare Origin CA, through a Cloudflare Connection.
A DNS page shows every Domain's DNS record, and the Settings page is
rebuilt. Upgrade from 0.6.0 with Upgrade on the Settings page's
Upgrades panel.

### Upgrading from 0.6.0

- Nothing to do on this Node: the upgrade adds a table and a column. The
  database is snapshotted to `pantalan.db.bak-<schema version>` first.
- An App that reads the visitor's IP from `X-Real-IP` must read
  `X-Forwarded-For` instead: the proxy no longer passes `X-Real-IP` on.
- [Rolling back](docs/installation.md#rolling-back) to 0.6.0 leaves the
  DNS records and Origin CA Certificates Pantalan made in Cloudflare as
  they are.

### Added

- **Cloudflare Connection.** Save a Cloudflare API token in Settings,
  checked on save, and Pantalan keeps each Domain's DNS A record at its
  App Node's Public IP in the zones the token sees: it creates the
  record, adopts one already pointing there, and asks before replacing
  records that point elsewhere (`replace_dns_record`, or a 409). A
  failed DNS write is retried and makes a Notification if it keeps
  failing. Moving an App to another App Node switches its records once
  it is live there. Saving the Connection picks up existing Domains, and
  Settings warns when a zone's SSL mode isn't Full (strict)
  (`/api/v1/cloudflare-connection`).
- **Cloudflare Origin CA.** A Domain can get its Certificate from
  Cloudflare Origin CA (`cloudflare-origin-ca`), renewed 30 days before
  it expires and revoked when no longer used. On an App Node the private
  key never leaves the App Node.
- **DNS page.** A new DNS page lists every Domain's DNS record, those in
  conflict or failing first, beside the Public IPs and Cloudflare zones
  they point at. An App's Domains tab groups its Domains by who keeps
  their DNS record, and with a Cloudflare Connection the hostname is
  typed as a subdomain of a picked zone.
- Behind Cloudflare, an App sees the visitor's IP in `X-Forwarded-For`,
  from `CF-Connecting-IP` on requests from Cloudflare's IP ranges.

### Changed

- **Settings page.** Each setting shows what is set now first, with
  Change and Remove; removing or turning one off always asks first, and
  a setting that can't be read says so instead of showing an empty form.
  Removing or changing the Dashboard Domain names the GitHub Connections
  whose pushes would stop arriving. The Notification Webhook moves to the
  Notifications page.
- Log views load and keep the last 256 KiB instead of 1 MiB.
- Connections to the proxy and the Dashboard idle for 2 minutes after
  their last request are closed. Downloads, event streams and WebSockets
  in progress aren't cut.

### Fixed

- The proxy no longer passes on `CF-Connecting-IP` or `True-Client-IP`
  sent by anyone but Cloudflare, so a visitor reaching the server's IP
  directly can no longer forge their IP to an App.
- An App Node that is connected but doesn't answer no longer stalls
  HTTPS and plain HTTP for every App on this Node and the Dashboard
  Domain, for up to 10 seconds at a time.
- A Domain whose App Node doesn't answer when asked which Certificate it
  holds now stays pending and is asked again, instead of getting a new
  Certificate requested, and with Cloudflare Origin CA signed, that it
  may not need.
- Editing an App's Domains, or restarting Pantalan, while the App moves
  to a Project on another App Node no longer loses its Domains' HTTPS:
  they stay served, over HTTPS too, on the App Node the App is live on
  until it is live on the new one.
- A moving App's DNS records no longer point at its new App Node before
  the App is live there, and one on Cloudflare Origin CA switches only
  once the new App Node holds its Certificate.

## [0.6.0] - 2026-12-15

Projects can run on more than one server, App Nodes, and the Dashboard
can have its own Dashboard Domain with a trusted Certificate. The Admin
changes their password from Settings. Upgrade from 0.5.0 with Upgrade
on the Settings page's Upgrades panel.

### Upgrading from 0.5.0

- Nothing to do on this Node: the upgrade adds columns, tables and
  triggers, and existing Projects stay on this Node. The database is
  snapshotted to `pantalan.db.bak-<schema version>` first.
- API clients must change: `POST /api/v1/nodes` requires `role`
  (`build` or `app`), `GET /api/v1/databases/capacity` takes
  `?project_id=`, and `GET /api/v1/sessions/current` answers 200 with
  `{username}` instead of 204.
- An App Node needs ports 80 and 443 free and open to the internet, and
  must reach this Node's Dashboard port, `8443`, as a Build Node does.
- Before [rolling back](docs/installation.md#rolling-back) to 0.5.0,
  [remove every App Node](docs/administration.md#removing-a-node): 0.5.0
  doesn't know them, and their Node agents would stay on the servers,
  retrying.

### Added

- **App Nodes.** Add more servers as App Nodes from the Nodes page, set
  up over SSH as a Build Node is, with their Public IP. A Project picks
  its App Node when it is created (ADR 0014), and its Apps, Databases
  and Domains run there: the App Node's own proxy serves its Domains on
  ports 80 and 443 with their Certificates, and its Docker gets
  `live-restore`. Logs, Usage, Traffic, Crashes and the Databases'
  admin tools work as on this Node; Backups are kept on this Node.
  While an App Node can't be reached, its Deployments fail at once and
  its running Apps keep running. Moving an App to a Project on another
  App Node redeploys it there, keeps the old one serving until the new
  one is live and warns to repoint DNS; an App with Volumes can't move.
  An App Node with Projects can't be removed.
- **Node names.** Every Node has a name, shown on the Nodes page, that
  the Admin can rename from the Node's page.
- **Dashboard Domain.** Set a hostname in Settings, and the proxy serves
  the Dashboard there over HTTPS with a Let's Encrypt Certificate; plain
  HTTP gets a 308 to HTTPS. `https://<node-ip>:8443` keeps working as
  before. A GitHub Connection sending pushes to the Dashboard Domain has
  GitHub verify TLS. See [Dashboard Domain](docs/administration.md#dashboard-domain)
  (`/api/v1/dashboard-domain`).
- **Password change.** A Password panel in Settings changes the Admin's
  password, given the current one, to one of 15 to 256 characters. It
  signs out every other session and keeps yours; a wrong current
  password counts as a failed sign-in
  (`PUT /api/v1/sessions/current/password`). See
  [Admin account](docs/administration.md#admin-account).
- A Crash of an App or Database makes a `crashed` Notification, at most
  once an hour; before, only running out of memory did.

### Changed

- Builds on a Build Node move data faster over links with a long round
  trip, wait up to 30 seconds for a reconnecting Node agent instead of
  failing at once, and log how long they took and how much crossed the
  link.

### Fixed

- Adding a Node no longer hangs forever on "Copying Pantalan's binary"
  when the network stops carrying large packets: after 60 seconds with
  nothing sent, setup fails, says to check the firewall or MTU, and
  removes what it added.
- A Certificate request cut off by a dropped link waits and tries again
  instead of failing.
- A failed automatic Upgrade's Notification is no longer lost when
  Pantalan stops before it is made.

## [0.5.0] - 2026-12-14

An App's settings are edited in place on its Settings tab. Upgrade from
0.4.1 with Upgrade on the Settings page's Upgrades panel.

### Changed

- **Edit an App's settings in place.** The App's Settings tab has one
  panel per group of settings, General (Name, Project), Source, Build,
  Port and Limits, in place of the read-only list and its Edit dialog.
  Each panel saves only its own settings and never deploys. The "Change"
  links before a first Deployment and "Raise its memory Limit" open the
  matching panel with the cursor in its first field. Fixing a failed
  Deployment from the Overview still opens a dialog whose Save deploys.

### Fixed

- A Deployment cut short by a restart of Pantalan now fails with
  "interrupted by restart" instead of docker's raw `exit status 130`;
  its Deployment Log keeps the raw error.
- A failed App's error on a Project's canvas stays inside its card, and
  says what went wrong in plain words when Pantalan knows the error.

## [0.4.1] - 2026-12-14

Connecting GitHub works from a Node's own Dashboard. Upgrade from 0.4.0
with Upgrade on the Settings page's Upgrades panel.

### Fixed

- Connecting GitHub no longer sends the Admin back to sign-in and fails
  with "expired or started elsewhere": the session cookie is now
  `SameSite=Lax`, so GitHub's redirects back to the Dashboard arrive
  signed in. Cross-site POSTs still go without it.

## [0.4.0] - 2026-12-14

Pantalan Upgrades itself: the Dashboard shows the running Release and a
newer one, and the Admin Upgrades from Settings, or turns on Automatic
Upgrades, with no SSH.

### Upgrading from 0.3.1

- Run the install command by hand once for this Release: it adds the
  `pantalan-upgrade.path` and `pantalan-upgrade.service` units an Upgrade
  from the Dashboard needs. Until then the Upgrades panel shows that
  command instead of the Upgrade button. Later Upgrades need no SSH.
- The upgrade only adds a table, and the database is snapshotted to
  `pantalan.db.bak-<schema version>` first.

### Added

- **The running Release in the Dashboard.** The sidebar's foot shows the
  Release Pantalan runs (`(devel)` for a development build), linking to
  Settings, which gains an Upgrades panel showing it. The API answers it,
  and whether this install can Upgrade, at `GET /api/v1/upgrade`.
- **A check for a newer Release.** Pantalan asks GitHub for its newest
  Release once a day, and when the Admin presses Check now on the
  Upgrades panel (`POST /api/v1/upgrade/check`). The sidebar shows
  "vX.Y.Z available", a dot when collapsed; the panel shows the newest
  Release, when Pantalan last checked and, when a check failed, why.
  `GET /api/v1/upgrade` answers the same.
- **Upgrades over the API.** `POST /api/v1/upgrade` Upgrades Pantalan to
  the newest Release found, with no SSH: the installer now sets up
  `pantalan-upgrade.path` and `pantalan-upgrade.service`, which run that
  Release's installer as root, exactly as a manual upgrade does.
  `GET /api/v1/upgrade` says whether one is running and how the last one
  ended. See [Upgrade without SSH](docs/installation.md#upgrade-without-ssh).
  An Upgrade first waits for the builds, Backups and restores running
  (`GET /api/v1/upgrade` says `waiting` and for what), and Deployments
  started meanwhile queue behind it, going on after the restart.
- **Upgrade from the Dashboard.** The Upgrades panel offers "Upgrade to
  vX.Y.Z", confirmed in a dialog linking that Release's changelog, and
  shows the last Upgrade: when, from and to which Release, and, when it
  failed, the step and the end of the installer's log, with Upgrade
  again. A banner on every page follows the Upgrade through the restart
  and reloads the Dashboard on the new Release, or says after 5 minutes
  that it didn't finish and how to read the installer's log. An install
  without the Upgrade units shows the one-time install command instead.
- **Automatic Upgrades.** An Automatic Upgrades switch on the Upgrades
  panel, off by default (`PUT /api/v1/upgrade/automatic`), has the daily
  check Upgrade Pantalan to the newest Release it finds. A failed
  automatic Upgrade makes an `upgrade_failed` Notification, sent to the
  Notification Webhook too; one the Admin started makes none. See
  [Automatic Upgrades](docs/administration.md#automatic-upgrades).

## [0.3.1] - 2026-12-14

Pantalan works exactly as in 0.3.0: only its installer tests changed, so
upgrading is optional.

### Fixed

- The installer tests no longer fail now and then on Debian 12: they sent
  a one-byte body with every `GET`, which Go's HTTP/2 server answers with
  a stream reset that Debian 12's curl 7.88 takes for an error.

## [0.3.0] - 2026-12-14

Builds can run on a second server, a Build Node, and every App, Database
and Node keeps 7 days of Usage, Traffic and Crashes to chart.

### Upgrading from 0.2.0

- Nothing to do: the upgrade only adds tables and columns, and the
  database is snapshotted to `pantalan.db.bak-<schema version>` first.
- A Build Node needs no new port on this Node: its Node agent connects
  out to the Dashboard port, `8443`, which the installer already opens
  in ufw. Open it in your cloud firewall to the Build Node too.
- Before [rolling back](docs/installation.md#rolling-back) to 0.2.0,
  [remove the Build Node](docs/administration.md#removing-a-node): 0.2.0
  doesn't know it, and its Node agent would stay on the server, retrying.

### Added

- **Build Nodes.** Add a second server as a Build Node from the new
  Nodes page (Add Build Node), and every build runs there instead of on
  this Node. Pantalan sets it up once over SSH, with its own key, a key
  saved on the new SSH keys page or one pasted for that setup only; then
  the Node agent, the `pantalan` binary run as `pantalan agent`,
  connects out over HTTPS. Each Node has a status, a page with its Usage,
  Notifications when it gets worse or its setup fails
  (`node_setup_failed`), Set up again, Remove, and a daily Docker
  upgrade. At most one Build Node, and no fallback: while it can't be
  reached, Deployments fail rather than build here. See
  [Add a Build Node](docs/installation.md#add-a-build-node)
  (`/api/v1/nodes`, `/api/v1/ssh-keys`).
- **Usage history.** A Usage tab on the App page, the Database page and
  the Node's tabs charts 1 hour, 24 hours or 7 days of CPU and memory
  against the Limit or Size, with Traffic (requests, 5xx, p95 response
  time) for an App, connections and data size for a Database, load and
  disks for a Node, and markers for each Deployment and Crash (a stop
  Pantalan didn't cause, out of memory included). Points are kept one a
  minute for 7 days in `pantalan.db` (ADR 0011)
  (`GET /apps/{id}/usage`, `/databases/{id}/usage`, `/node/usage`,
  `/nodes/{id}/usage`, each `?range=1h|24h|7d`).
- The App page explains its newest failed Deployment on the Overview tab:
  the error, whether the old one still serves, its log and Redeploy.
- Failures on the Overview's Needs attention say what went wrong in plain
  words, with the fix to make (Change the Image, Source or port), and a
  failed Certificate offers Retry now.
- Before an App's first Deployment, its page says what it will run with.

### Changed

- Stop asks first, naming the Domains that stop answering; so does
  Restart when the App has a Domain.
- Changes on the Domains tab wait for Save, which says what the change
  does; Cancel drops them.
- Env var values stay masked until Show values to edit.
- The Dashboard's look: each page has a header band with the state as a
  large badge, the App's memory and CPU in its header, Stop and Delete as
  danger buttons, Notifications in the sidebar instead of a top bar, and
  Node health as one strip above the Overview's App list.
- When Pantalan can't be reached, a page says so in one notice after
  about 3 seconds, keeps its last readings and says from when, shows
  states as Unknown and turns Deploy, Stop and Restart off. The sidebar
  says Connecting…, Live or Can't reach Pantalan. Pages hold their layout
  while they load.
- Memory and disk meters turn amber at 90% or more, not red; CPU meters
  stay green.

### Fixed

- Keyboard focus shows again on buttons: Tailwind v4 had drawn no
  outline. Links get the same solid ring.
- Text sizes combined with a colour (`text-meta` with
  `text-muted-foreground`, say) no longer lose the colour.
- A stopped App's header no longer says Live since.

## [0.2.0] - 2026-12-11

The Dashboard now runs the whole Node: Projects, Apps, Databases and their
Backups, Domains with HTTPS, and Notifications, with no API call needed.

### Upgrading from 0.1.0

- **Your Apps and Deployments are deleted.** Every App now belongs to a
  Project, and the upgrade drops the old Apps rather than invent a Project
  for them. The Admin, its password, the Admin Token and the sessions are
  kept. The old containers and Deployment Logs stay on the Node, but
  Pantalan no longer knows them: the containers keep running until you
  remove them (`docker ps --filter label=pantalan.app` lists them).
  Write down each App's settings and env vars before upgrading, then
  create the Apps again in a Project.
- The installer now needs Docker's buildx plugin and installs a pinned
  Railpack. It also opens port **8444**, the Databases' admin tools, in
  ufw; open it in your cloud firewall too.
- The database is snapshotted to `pantalan.db.bak-<schema version>` before
  it is migrated, so [Rolling back](docs/installation.md#rolling-back)
  works as before.

### Breaking changes

- `POST /login`, `POST /logout` and `/fragments/*` are gone: the
  Dashboard is a single-page app on `/api/v1`, which takes the session
  cookie from the Dashboard's own origin.
- `POST /api/v1/apps` needs a `project_id`.
- App responses have `domains`, a list, instead of `domain`, and an App
  needs no domain at all. Domains are added and removed with
  `/apps/{id}/domains`.
- App responses list only `env_names`. The values are read and written as
  dotenv text with `GET` and `PUT /apps/{id}/env`.
- App responses have `state` instead of `run_state`.

### Added

- **Dashboard.** A React single-page app replaces the htmx pages: an
  Overview of what needs attention, Projects laid out as a canvas of their
  Apps and Databases and the Links between them, an App page with
  Overview, Deployments, Logs, Env vars, Domains, Volumes and Settings
  tabs, a GitHub page,
  breadcrumbs, a light and dark theme, and a layout that works on a phone.
- **Projects.** Every App and Database belongs to one, on its own Docker
  network. Apps in a Project reach each other by Internal name, and an App
  with no domain is private to its Project.
- **Builds.** A Dockerfile at any path, with its own context and stage, or,
  with none, a Railpack build. The App's port is detected when left out,
  and every container gets it as `PORT`.
- **Docker images as a Source.** Deploy a public or private image, pinned
  to an exact digest, and roll back to an earlier one.
- **Private GitHub repos** through a GitHub Connection, a GitHub App made
  for this install. Its pushes deploy with no webhook to add by hand.
- **Domains and HTTPS.** Several Domains per App, each serving or
  redirecting, and each on or off. Let's Encrypt Certificates are
  requested and renewed on their own, with a staging authority to try
  first, retries that back off, and visitors sent to `https://` once a
  Certificate is served. A test domain at the Node's Public IP needs no
  DNS.
- **Volumes** that keep an App's files across Deployments.
- **App Limits** on CPU and memory, the App's usage on its Overview, and a
  notice when it is killed for running out of memory.
- **Stop, start and restart an App.** A stopped App stays stopped across
  restarts of Pantalan, and its App Log says so.
- **Databases.** PostgreSQL and MariaDB, in five Sizes with tuned
  settings, each with its Database Log, usage, storage, and a Connection
  URL the env editor adds to an App in one click. Stop, start, restart,
  change the password or the Size, and open pgAdmin or phpMyAdmin on port
  8444.
- **Backups.** Back up a Database now or daily at 02:00 keeping the last
  few, then download, delete or restore one. A restore first takes a
  "Before restore" Backup.
- **Notifications** when a Deployment, a scheduled Backup or a Certificate
  fails, a Database or App runs out of memory, or the Node's health gets
  worse: a bell in the Dashboard, updated live, and an optional
  Notification Webhook.
- Live Deployment Logs and App Logs, a Deployment's steps and elapsed time
  as it runs, and why a failed one failed at the top of its log.
- `PANTALAN_PUBLIC_IP` sets the Node's Public IP behind NAT or a load
  balancer.

### Fixed

- A Railpack build gets the App's value of every secret, and Pantalan's
  environment no longer overrides the App's.
- A Dockerfile or build context reached through a symlink outside the repo
  is refused.
- A move or rename of an App is saved only once Docker has moved it.
- A stalled release download in the installer gives up instead of hanging.

## [0.1.0] - 2026-11-08

The first release: a one-command installer for Debian and Ubuntu, the
Admin account and HTTPS Dashboard, Apps built from git and deployed with
zero downtime through the API, push to deploy from GitHub, and the Node's
health in the Dashboard.

[Unreleased]: https://github.com/jimcru21/pantalan/compare/v1.1.0...HEAD
[1.1.0]: https://github.com/jimcru21/pantalan/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/jimcru21/pantalan/compare/v0.22.0...v1.0.0
[0.22.0]: https://github.com/jimcru21/pantalan/compare/v0.21.0...v0.22.0
[0.21.0]: https://github.com/jimcru21/pantalan/compare/v0.20.0...v0.21.0
[0.20.0]: https://github.com/jimcru21/pantalan/compare/v0.19.1...v0.20.0
[0.19.1]: https://github.com/jimcru21/pantalan/compare/v0.19.0...v0.19.1
[0.19.0]: https://github.com/jimcru21/pantalan/compare/v0.18.0...v0.19.0
[0.18.0]: https://github.com/jimcru21/pantalan/compare/v0.17.1...v0.18.0
[0.17.1]: https://github.com/jimcru21/pantalan/compare/v0.17.0...v0.17.1
[0.17.0]: https://github.com/jimcru21/pantalan/compare/v0.16.0...v0.17.0
[0.16.0]: https://github.com/jimcru21/pantalan/compare/v0.15.0...v0.16.0
[0.15.0]: https://github.com/jimcru21/pantalan/compare/v0.14.1...v0.15.0
[0.14.1]: https://github.com/jimcru21/pantalan/compare/v0.13.1...v0.14.1
[0.13.1]: https://github.com/jimcru21/pantalan/compare/v0.13.0...v0.13.1
[0.13.0]: https://github.com/jimcru21/pantalan/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/jimcru21/pantalan/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/jimcru21/pantalan/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/jimcru21/pantalan/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/jimcru21/pantalan/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/jimcru21/pantalan/compare/v0.7.2...v0.8.0
[0.7.2]: https://github.com/jimcru21/pantalan/compare/v0.7.1...v0.7.2
[0.7.1]: https://github.com/jimcru21/pantalan/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/jimcru21/pantalan/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/jimcru21/pantalan/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/jimcru21/pantalan/compare/v0.4.1...v0.5.0
[0.4.1]: https://github.com/jimcru21/pantalan/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/jimcru21/pantalan/compare/v0.3.1...v0.4.0
[0.3.1]: https://github.com/jimcru21/pantalan/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/jimcru21/pantalan/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/jimcru21/pantalan/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/jimcru21/pantalan/releases/tag/v0.1.0
