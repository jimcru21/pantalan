# Changelog

What changed in each release of Pantalan. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions
follow [Semantic Versioning](https://semver.org/): while Pantalan is v0.x,
a minor release may break the API.

## [Unreleased]

### Added

- An SSH keys page, in the sidebar: save private keys under a name, and
  pick one when adding or setting up a Build Node
  (`GET`/`POST /api/v1/ssh-keys`, `DELETE /api/v1/ssh-keys/{id}`,
  `ssh_key_id` on `POST /api/v1/nodes`).

### Changed

- Add Build Node opens in a dialog on the Nodes page; `/nodes/new` is
  gone. The Nodes page shows CPU and memory meters, each Node's address,
  and what a Build Node is for while there is none.
- A Node being set up has its own status level, `setting_up` (it was
  `off`), and the Nodes page links it to its setup log.
- A Build Node setup that fails makes a Notification
  (`node_setup_failed`).
- The Nodes page keeps the last readings when the Nodes can't be read
  again and says since when; it offers Set up again on a Node that can't
  be reached, and stacks each Node on a phone.
- Memory and disk meters turn amber at 90% or more, not red; CPU meters
  stay green.
- The Nodes page prints why a Node is in Warning, gives each disk a
  meter, offers Set up again on any Build Node that isn't Healthy, shows
  how the last Build Node setup failed while there is none, and links to
  SSH keys. Its whole row opens a Node. While its readings are stale it
  says from when, at full contrast.

### Fixed

- Keyboard focus shows again on buttons: Tailwind v4 had drawn no
  outline. Links get the same solid ring.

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

[Unreleased]: https://github.com/jimcru21/pantalan/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/jimcru21/pantalan/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/jimcru21/pantalan/releases/tag/v0.1.0
