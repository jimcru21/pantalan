# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

The primary user is the **Admin** of a small team or agency: one person who runs the team's or its clients' apps on servers the team owns or rents. They administer Pantalan for others. They want those apps deployed, served over HTTPS and backed up, and they don't want to run a platform team to do it. They work in the Dashboard, and they script the same work through the REST API with the Admin Token.

Pantalan has exactly one Admin account today (see GLOSSARY.md). More users, roles and scoped API keys are on the roadmap (Phase 4) but not decided.

## Product Purpose

Pantalan is a self-hosted platform: "your own little Heroku". It builds apps from git, or takes a Docker image, and runs them as Docker containers on a Node the operator owns. It routes each Domain to its App, gets the Domain a Let's Encrypt Certificate, and redeploys when someone pushes. The name is Filipino for *pier*: git repos are the boats.

Success means an App can run on Pantalan for real work. It deploys without downtime, and its data is kept safe: Volumes, Database Backups, and Notifications when something fails while nobody is watching. The Admin should never need to SSH in for day-to-day running.

## Positioning

Pantalan is in the same family as Coolify and Dokploy, but deliberately small. Four claims hold together, and future work must keep all of them:

- **Small.** One Go binary next to Docker, one SQLite file and one systemd service. Nothing else to run or upgrade. The same command installs, upgrades and repairs it.
- **Safe by default.** Blue-green zero-downtime deploys behind a health check. HTTPS for the Dashboard, generated passwords, throttled sign-ins, a firewall it sets up itself, daily Database Backups and failure Notifications, all without setup.
- **Plain language.** A small, precise vocabulary (GLOSSARY.md), so the Admin always knows what state an App, Deployment or Database is in. Words listed under _Avoid_ in the glossary stay out of the product.
- **API parity.** Everything the Dashboard does is also in the REST API (`/api/v1`) for scripts.

## Operating Context

- Install: on a fresh Debian 12/13 or Ubuntu 24.04/26.04 server (amd64 or arm64), the Admin runs one `install.sh` over SSH. It prints the Dashboard URL, the certificate fingerprint and an Admin password that is shown only once.
- The Dashboard is served at `https://<server-ip>:8443` with a self-signed Dashboard certificate. The first visit shows a browser warning, and the Admin compares the fingerprint. The Databases' admin tools (pgAdmin, phpMyAdmin) are on 8444.
- The usual flow: Projects → New Project → New App (repo or Image, branch, port) → Domains → Deploy → watch the Deployment Log. Push to deploy runs through a GitHub webhook and a GitHub Connection.
- The Admin also works from the shell (`sudo pantalan admin reset-password`) and from scripts with curl and the Admin Token.
- Notifications reach the Admin in the Dashboard, or on a Notification Webhook (Discord, Slack or plain JSON).

## Capabilities and Constraints

- Confirmed (v0.2.0): Apps from git (Dockerfile at any path, or Railpack) or from a Docker image, public or private. Zero-downtime deploys, rollback, push to deploy, Domains with redirects and per-Domain Certificate authority, Projects as private networks, PostgreSQL/MariaDB Databases with Sizes, Backups and restore, Volumes, CPU and memory Limits, Notifications, Node health (CPU, memory, disk, containers, Docker events), App, Deployment and Database Logs, and a REST API.
- One Node only today. Several Nodes are on the roadmap (Phase 5).
- Terminology is set by GLOSSARY.md, and UI copy follows it (Node, App, Deployment, Domain, Certificate, Admin, Dashboard and the rest).
- The project is young (v0.x) with no users yet, so breaking changes are acceptable.
- Stack (existing): a React SPA embedded in the Go binary (ADR 0003), components on ui-sdk (ADR 0009), Tailwind CSS, TanStack Query, react-router and Recharts.
- Roadmap: docs/roadmap.md. It is a direction, not a commitment.

## Brand Commitments

- Name: **Pantalan**, Filipino for pier. The metaphor is git repos as boats that come in and get unloaded.
- Tagline in the README: "Your own little Heroku. Push to git, get a running app."
- Voice in the README and docs: direct, plain and friendly. Short sentences, second person, honest about limits ("Pantalan is young").
- Logo: **Tuk-tuk-tuk**, a wooden passenger boat whose exhaust puffs are loading dots. `docs/logo.svg` is the full drawing; `web/app/src/favicon.svg` is the simpler one for 32px and below (favicon, sidebar, sign-in screen).

## Evidence on Hand

- README.md, docs/ (installation, administration, architecture, roadmap, ADRs) and CHANGELOG.md.
- No testimonials, users, customers, benchmarks or press exist. Future work must not invent any.

## Planned Surfaces

- **Dashboard** (exists): the signed-in browser app.
- **Landing page** (planned): a public site that explains Pantalan and gets people to install it.
- **Docs site** (planned): published documentation beyond the README and the docs/ markdown.

## Product Principles

1. **Small beats complete.** A feature earns its place only if it keeps Pantalan one binary that one person can understand.
2. **Safe without asking.** The safe behaviour is the default, and the risky path is explicit.
3. **Say exactly what state things are in.** Use the glossary's words, and never hide a failure.
4. **The Dashboard and the API are equals.** Anything the Admin can click, they can also script.
5. **Honest about limits.** State what Pantalan does not do yet instead of implying it.
