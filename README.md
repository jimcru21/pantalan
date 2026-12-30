<div align="center">

<img src="docs/logo.svg" alt="" width="128" height="128">

# Pantalan

**Your own little Heroku. Push to git, get a running app.**

A self-hosted platform that builds your apps from git and runs them as Docker
containers on a server you own. One Go binary, one install command.

[![CI](https://github.com/jimcru21/pantalan/actions/workflows/ci.yml/badge.svg)](https://github.com/jimcru21/pantalan/actions/workflows/ci.yml)
[![Latest release](https://img.shields.io/github/v/release/jimcru21/pantalan)](https://github.com/jimcru21/pantalan/releases/latest)
[![Go](https://img.shields.io/github/go-mod/go-version/jimcru21/pantalan)](go.mod)

[Quick start](#-quick-start) •
[Deploy your first app](#-deploy-your-first-app) •
[Push to deploy](#-push-to-deploy) •
[Docs](#-documentation) •
[Contributing](#-contributing)

</div>

---

## 🤔 What is Pantalan?

*Pantalan* is Filipino for **pier**: the place where boats come in and get
unloaded. Your git repos are the boats.

You give Pantalan a git repository, with a `Dockerfile` or without. It
clones it, builds an image, starts the container, checks that it's
healthy, and routes your domain to it. Push a new commit and it does it
all again, **without downtime**: the old version keeps serving until the
new one is ready.

It's in the same family as [Coolify](https://coolify.io),
[Dokploy](https://dokploy.com) and Tugport, but deliberately small: one
 binary next to Docker, a SQLite file, and a systemd service. Start on one
 server and add App Nodes or a dedicated Build Node when you need them.

## ✨ Features

- 🚀 **Deploy from git or an image.** Any public repo, or a private GitHub
  repo through a GitHub Connection, built from its `Dockerfile` (at any
  path) or, with none, by Railpack. Or deploy a Docker image, public or
  private.
- 🔁 **Zero-downtime deploys.** Blue-green swap: the new container must pass
  a health check before it gets traffic.
- 🪝 **Push to deploy.** A GitHub webhook redeploys every app tracking the
  pushed branch.
 - 🌐 **Domains and HTTPS.** A built-in reverse proxy routes each domain to
   its app. Use Let's Encrypt for public HTTPS, or Cloudflare Origin CA
   for domains served through Cloudflare's proxy.
 - 🗂️ **Projects and Nodes.** Choose where each app and database runs.
   Workloads in the same Project reach each other by Internal name,
   even across App Nodes, without publishing database ports.
 - 🐘 **Databases.** PostgreSQL and MariaDB with daily backups, local
   restore, and pgAdmin or phpMyAdmin. Store new backups locally or in an
   [S3-compatible bucket](docs/administration.md#database-backup-destination).
   Redis runs with or without persistence and has no backups.
- 💾 **Volumes and limits.** Keep an app's files across deploys, and cap
  its CPU and memory.
- 🔔 **Notifications.** Hear when a deploy, backup or certificate fails,
  in the Dashboard or on a webhook.
- 📊 **Dashboard.** Run all of it from the browser, and see your server's
  CPU, memory, disk, containers and Docker events at a glance.
 - 📜 **Logs.** Follow deployments and container output live. Opt in to
   the HTTP Access Log to see recent requests handled by the proxy.
 - 🔌 **REST API.** Manage apps, deployments, databases and Nodes from scripts.
 - 🛡️ **Secure by default.** HTTPS Dashboard, generated passwords, throttled
   sign-ins, and a firewall that's configured for you. Apps can opt in to
   per-IP rate limits and temporary bans.
- 📦 **One-command install, upgrade and repair.** The same command does all
  three.

> [!NOTE]
 > Pantalan is still v0.x. Read the [changelog](CHANGELOG.md) before
 > upgrading for changes that may affect your setup or API scripts.

## 📋 Requirements

| | |
|---|---|
| **OS** | A fresh Debian 12, Debian 13, Ubuntu 24.04 LTS or Ubuntu 26.04 LTS |
| **CPU** | amd64 or arm64 |
| **Access** | A user who can `sudo` |
| **Ports** | 80, 443, 8443 and 8444 free (8443 is the Dashboard, and can be changed; 8444 is its Databases' admin tools) |

Docker, git and the firewall are set up by the installer. If Docker CE 28 or
newer is already installed, it's used as it is.

## 🚀 Quick start

### 1. Install

SSH into your server and run:

```sh
curl -fL --max-time 120 -o install.sh https://github.com/jimcru21/pantalan/releases/latest/download/install.sh
sudo sh install.sh
```

It asks for an Admin username, then does the rest. It takes a minute or
two. When it's done you'll see a summary like this:

```text
 Pantalan vX.Y.Z is running on this Node.

  Dashboard       https://203.0.113.10:8443
  Fingerprint     SHA256:AB:CD:...  (compare this with what your browser shows when it warns)
  Admin           alice
  Admin password  XXXXXXXXXXXXXXXXXXXXXXXXXX  (shown only now: sign in and keep it safe)
  Admin Token     in /etc/pantalan/pantalan.env (PANTALAN_ADMIN_TOKEN)
  Lost password   sudo pantalan admin reset-password
  Firewall        ...
```

> [!IMPORTANT]
> **Save the Admin password now.** It's shown only once. Lost it? Run
> `sudo pantalan admin reset-password` for a new one.

### 2. Open the Dashboard

On the installation Node, run `sudo pantalan admin enrollment-code` in a
private terminal. Then go to `https://<your-server-ip>:8443` and
[set up your authenticator](docs/administration.md#first-enrollment) using
the Admin password and the Enrollment code.

Your browser will warn you about the certificate. That's expected: the
 Dashboard uses a self-signed certificate. Check that the fingerprint your
 browser shows matches the one in the summary, then continue. After signing
 in, you can [set a Dashboard Domain](docs/administration.md#dashboard-domain)
 to use a hostname with a browser-trusted certificate.

### 3. Sign in

Use the Admin username and the password from the summary. You'll land on
the Overview: what needs your attention, your Projects and the server's
health.

🎉 **That's it, Pantalan is running.**

> [!TIP]
> Using a cloud provider (AWS, Hetzner, DigitalOcean, ...)? Its firewall or
> security group sits in front of your server: open ports **80**, **443**,
> **8443** and **8444** there too.

## 📦 Deploy your first app

You'll need:

 - a **Git repo** with a `Dockerfile` (at any path), a repo that
   Railpack can build, or a **Docker image**,
 - optionally the **port** your app listens on inside its container (left
   out, it is detected; every container gets it as `PORT`),
 - for a public web app, a **domain** whose DNS `A` record points at
   the App Node that will run it. An app with no domain is private:
   workloads in its Project can reach it by its Internal name.

In the Dashboard:

1. **Projects → New Project**, and give it a name.
 2. In the Project, open **New App**. Choose the source, the branch for a
    Git repo, and the port if you know it. If more than one App Node is
    available, choose one. Click **Create App**.
 3. For a public app, add your domain on the App's **Domains** tab.
 4. Click **Deploy**, and watch the Deployment Log as it builds.
 5. For a public app using Let's Encrypt, visit
    `https://hello.example.com` once its certificate is issued.

### Through the API

The same steps, for scripts. **1. Get your Admin Token** (on the server):

```sh
sudo grep PANTALAN_ADMIN_TOKEN /etc/pantalan/pantalan.env
```

**2. Set two shortcuts** (on the server, or anywhere that can reach it):

```sh
 TOKEN='your-admin-token'
 API='https://203.0.113.10:8443/api/v1' # replace with your Dashboard address
```

 **3. Create a Project, then the app in it.** Replace `<project-id>` with
 the ID returned by the first command and `your-app-id` with the ID
 returned by the second:

```sh
 curl -sk "$API/projects" -H "Authorization: Bearer $TOKEN" -d '{"name": "demo"}'
 curl -sk "$API/apps" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{
    "project_id": "<project-id>",
    "name": "hello",
    "repo_url": "https://github.com/<you>/<repo>.git",
    "branch": "main",
    "port": 8080
  }'
 APP_ID='your-app-id'
 curl -sk "$API/apps/$APP_ID/domains" \
  -H "Authorization: Bearer $TOKEN" -d '{"hostname": "hello.example.com"}'
```

 Every app belongs to a Project. App responses list its domains in
 `domains`, oldest first. Adding or removing a serving domain updates
 routing for the live Deployment at once. Optional fields: `branch` (defaults to
 `main`), `port` (left out or `0`, it is detected) and `env`, an object of
 environment variables such as `{"DATABASE_URL": "..."}`. Include `node_id`
 if more than one App Node is eligible. App responses list only the names
 of the env vars (`env_names`), never their values.

To change env vars later, send them as the text of a `.env` file:
`KEY=value` lines, with blank lines and `#` comment lines ignored. A bad
line is refused with its line number. They take effect on the next
Deployment:

```sh
 jq -Rs '{env: .}' .env | curl -sk -X PUT "$API/apps/$APP_ID/env" \
  -H "Authorization: Bearer $TOKEN" -d @-
```

**4. Deploy it:**

```sh
 curl -sk -X POST "$API/apps/$APP_ID/deployments" -H "Authorization: Bearer $TOKEN"
```

To deploy a specific branch, tag or commit, send `{"ref": "<branch|tag|sha>"}`
as the body.

 **5. Watch it go live.** Replace `your-deployment-id` with the ID from
 the deploy response:

```sh
 DEPLOYMENT_ID='your-deployment-id'
 curl -sk "$API/apps/$APP_ID/deployments" -H "Authorization: Bearer $TOKEN" # status
 curl -sk "$API/apps/$APP_ID/deployments/$DEPLOYMENT_ID/log" -H "Authorization: Bearer $TOKEN"
 curl -skN "$API/apps/$APP_ID/deployments/$DEPLOYMENT_ID/log/stream" -H "Authorization: Bearer $TOKEN"
 curl -skN "$API/apps/$APP_ID/log/stream" -H "Authorization: Bearer $TOKEN" # App Log, once live
```

A Deployment goes `queued` → `building` → `starting` → `live`. If the new
version fails its health check, it's marked `failed` and the old one keeps
serving. An app with no domain that serves it (none at all, or only
redirects) skips the HTTP health check: it goes live once its container has
kept running for a few seconds. One whose serving domains are all off is
still checked.

 **6. Open it:** visit `https://hello.example.com` once its certificate is issued.

> [!NOTE]
 > `-k` skips certificate verification. Use it only on a trusted network
 > with the self-signed Dashboard listener. For scripts, use a
 > [Dashboard Domain](docs/administration.md#dashboard-domain) and drop `-k`.

<details>
 <summary><b>Common API endpoints</b></summary>

All under `/api/v1`, with `Authorization: Bearer <Admin Token>`.

| Method | Path | What it does |
|---|---|---|
| `GET` `POST` | `/projects` | List Projects, or create one (`{"name": "demo"}`) |
| `GET` `PUT` `DELETE` | `/projects/{id}` | Get, rename or delete a Project (`409` while it still has Apps or Databases) |
| `GET` | `/apps` | List apps, each with its latest Deployment (`latest_deployment`, missing before the first); `?project_id=<id>` lists only that Project's |
 | `POST` | `/apps` | Create an app. Set `node_id` if more than one App Node is eligible |
| `GET` | `/apps/{id}` | Get one app |
| `PUT` | `/apps/{id}` | Change an app's settings (`name`, `repo_url`, `branch`, `build_type`, `port`; env vars, domains, ID and creation time stay). Takes effect on the next Deployment; it doesn't start one |
| `DELETE` | `/apps/{id}` | Delete an app: its container, images, routes, domains, Volumes and their files, Deployment Logs and Deployments go too (`204`; `409` while a Deployment of it is queued, building or starting) |
| `POST` | `/apps/{id}/domains` | Add a domain (`{"hostname": "shop.example.com"}`, a bare hostname, stored lowercase) and answer the app (`201`). It serves the live Deployment at once; `409` if any app has the hostname already, in any case. With `"redirect_to": "<hostname>"` it redirects there instead, with a `308` to `<hostname>` and the same path and query, over `https://` when that domain has a Certificate and `http://` otherwise; the target must be a domain of the same app that serves it (`400` otherwise) |
| `PATCH` | `/apps/{id}/domains/{hostname}` | Change a domain and answer the app: `redirect_to` re-points it, or makes it serve when `""`; `enabled` turns it on or off. A domain that's off answers `404` like an unknown host, but stays the app's, so no other app can add it. New domains are on. Takes effect at once. Making a domain that a redirect that's on points to a redirect, or turning it off, is refused with a `409` naming the redirects to change first |
| `POST` | `/apps/{id}/domains/{hostname}/certificate/retry` | Request a domain's failed certificate again now and answer the app. A failed request is retried on its own after 5 minutes, then each time twice as long, up to an hour, forever (`certificate.next_retry_at` says when); this and any change that should yield a certificate retry at once and start the delays over. Refused with a `409` for a domain that's off or on `none` |
| `DELETE` | `/apps/{id}/domains/{hostname}` | Remove a domain and answer the app. It stops serving at once, and another app may then add it. Removing a domain that a redirect that's on points to is refused with a `409` naming the redirects to change first |
| `GET` | `/apps/{id}/volumes` | An app's Volumes, oldest first, each with `storage_used` (bytes its files take; reading it takes about a second per Volume) and `removed` |
| `POST` | `/apps/{id}/volumes` | Add a Volume (`{"path": "/data"}`) and answer the app (`201`). The next Deployment mounts it; an empty one starts with the image's files there. The path must be absolute and clean, of letters, digits and `. _ - @ + ~`, outside `/proc`, `/sys` and `/dev` (`400` otherwise), and must not overlap another of the app's Volumes (`409`). Volumes are not backed up |
| `PATCH` | `/apps/{id}/volumes/{volume-id}` | Change a Volume and answer the app: `path` moves it, its files with it, on the next Deployment; `"removed": false` undoes a removal before the next Deployment deletes its files |
| `DELETE` | `/apps/{id}/volumes/{volume-id}` | Remove a Volume and answer the app. The next Deployment doesn't mount it, and its files are deleted once that Deployment is live; a failed Deployment deletes nothing |
| `GET` | `/apps/{id}/env` | An app's env vars, as dotenv text: `{"env": "KEY=value\n..."}`, sorted by name. The only response with env values |
| `PUT` | `/apps/{id}/env` | Replace an app's env vars (`{"env": "<dotenv text>"}`; blank and `#` lines ignored, a bad line refused with its line number). Takes effect on the next Deployment; it doesn't start one |
| `GET` | `/apps/{id}/deployments` | List an app's Deployments |
| `POST` | `/apps/{id}/deployments` | Deploy (optional `ref` and boolean `no_cache`). `no_cache: true` reruns build steps for this Git Deployment only, without clearing package caches or forcing base Image pulls; Image Apps reject it (`400`) |
| `GET` | `/apps/{id}/deployments/{deployment-id}` | One Deployment: its ref, commit, image, timing, status and error. Git Deployments can also report `image_id`, `image_retained`, `rollback_available` (eligible to try, not a live check) and `rollback_of` |
| `POST` | `/apps/{id}/deployments/{deployment-id}/redeploy` | Rebuild that Deployment's Git commit or pull its Image digest (`409` if it never resolved a revision) |
| `POST` | `/apps/{id}/deployments/{deployment-id}/rollback` | Queue a [Deployment rollback](docs/administration.md#roll-back-a-git-app) to a successful Git-built image (`202`; `409` if the target is ineligible) |
| `POST` | `/apps/{id}/deployments/{deployment-id}/cancel` | Cancel a queued or building Deployment, answering with it once it has ended `cancelled` (`409` once it is starting or has ended) |
| `GET` | `/apps/{id}/deployments/{deployment-id}/log` | A Deployment's whole Deployment Log, as plain text |
| `GET` | `/apps/{id}/deployments/{deployment-id}/log/stream` | The Deployment Log as Server-Sent Events: the last 256 KiB, then live until the Deployment is live, failed or cancelled (`done`, data: the status; `deleted` if its App is deleted meanwhile). Each event's `id` is a byte offset; send it back as `Last-Event-ID` to resume |
| `GET` | `/apps/{id}/log/stream` | The App Log (the live container's stdout and stderr) as Server-Sent Events: the last 200 lines, then live. Ends with `done`: `replaced` once a new Deployment replaces the container, `stopped` once the Admin stopped the App, or at once `no-live-deployment`. Send the last event's `id` back as `Last-Event-ID` to go on after it |
| `GET` | `/apps/{id}/stats` | The live container's memory and CPU |
 | `GET` `PUT` | `/apps/{id}/http-access-log` | Read recent proxy requests and capture status, or turn capture on or off with `{"enabled": true}` or `{"enabled": false}`. Capture is off by default |
 | `POST` | `/apps/{id}/move` | Move an App without Volumes to another App Node (`{"node_id": "..."}`). A deployed App keeps serving on its original Node until the move succeeds |
| `GET` | `/apps/{id}/usage?range=1h\|24h\|7d` | The App's Usage history: CPU (averaged), memory (highest), and Traffic: requests and 5xx (summed) and p95 ms (highest), in 60, 288 or 336 groups, oldest first, `null` where there is no point; `no_limit`, the Deployments that went live and the Crashes (exit code, or out of memory) in the range |
| `POST` | `/apps/{id}/stop`, `/start`, `/restart` | Stop the live container (it stays stopped across restarts of Pantalan), start it again, or restart it with no new Deployment |
| `DELETE` | `/apps/{id}/out-of-memory` | Dismiss the App's out-of-memory notice |
| `GET` | `/deployments/{id}/logs` | The Deployment Log by the Deployment's ID alone (older address, kept for scripts): byte for byte as written, colour codes and `\r` included |
| `GET` `POST` | `/databases` | List Databases (`?project_id=`), or create a PostgreSQL, MariaDB or Redis one at a Size. Set `node_id` to an eligible App Node, or omit it when only one is eligible. The assignment cannot change. Redis takes `persistence` (fixed at creation) and no `username` or `database_name`. |
| `GET` `DELETE` | `/databases/{id}` | Get or delete a Database; `/connection`, `/storage`, `/stats`, `/usage?range=` and `/log/stream` under it read its Connection URL, disk use, usage now, Usage history (as an App's, with open connections (highest) and data size (last) per group, and its Size's `max_connections`) and Database Log |
| `POST` | `/databases/{id}/stop`, `/start`, `/restart`, `/password` | Run it, or change its password |
| `PUT` | `/databases/{id}/size`, `/backup-schedule` | Change its Size, or its daily Backup and how many to keep (not a Redis one's: it has no Backups) |
| `GET` `POST` | `/databases/{id}/backups` | List Backups, or back up now; under `/backups/{backup-id}`: `GET /download`, `DELETE`, `POST /restore`. A Redis Database has none: `409` |
| `GET` | `/databases/{id}/admin-tool` | Redirect to the Project's pgAdmin or phpMyAdmin (Redis has no admin tool: `409`) on the admin tools' port, which lets in only a signed-in Dashboard session |
| `GET` `POST` | `/github-connections` | List or make GitHub Connections; `/{id}/repositories` and `/{id}/repositories/{owner}/{repo}/branches` list what one reaches |
| `GET` | `/notifications` | Notifications, newest first; `/unseen` counts them, `POST /seen` marks them seen, `POST /clear` removes the Notifications named in `{"ids":[...]}`, `/stream` follows them live, `/webhook` reads or sets the Notification Webhook |
| `GET` | `/node` | The Node's health, with Pantalan's own CPU and memory (`host.pantalan`, its cgroup's, or `host.pantalan_error`); `/node/docker` and `/node/events` go deeper |
| `GET` | `/node/containers` | All containers as an array, or with `?page=` a page, newest first. With paging, `q` searches names, images and IDs; `state=running\|not-running\|trouble` filters by state |
| `GET` | `/node/images` | All images as an array, or with `?page=` a page, newest first. With paging, `q` searches repository:tags and IDs; `state=unused` shows only unused images, and `sort=size` puts the largest first |
| `GET` | `/node/usage?range=1h\|24h\|7d` | The Node's Usage history, grouped as an App's: CPU (share of all CPUs) and load (averaged), memory and each disk the Node health panel shows (highest) |
 | `GET` `POST` | `/nodes` | List Nodes or start setting up an App or Build Node (`role`: `app` or `build`, plus `host`, `ssh_port`, `ssh_user`, `agent_address`; `202`, before setup ends). `/nodes/new` gives Pantalan's SSH public key and suggested address |
| `GET` `DELETE` | `/nodes/{id}` | Get or remove a Node; `POST /setup` sets it up again, `/setup/stream` follows its setup log, `/usage?range=` reads its Usage history. `GET /firewall` reads its Firewall, `PUT /firewall` turns it on or off, `POST /firewall/rules` opens a port, and `PUT` and `DELETE /firewall/rules/{rule}` edit and close one |
| `GET` `POST` | `/ssh-keys` | List saved SSH keys, or save one under a name; `DELETE /ssh-keys/{id}` deletes it |
| `GET` `POST` | `/installation-backup-verification` | Read current verification status or submit a [signed Verification receipt](docs/administration.md#submit-a-verification-receipt) |
| `PUT` | `/installation-backup-verification/verifier` | Register, replace or revoke the independent verifier's public key; see the [request format](docs/administration.md#submit-a-verification-receipt) |

Container and image pages answer `{"items": [...], "total": 42, "page": 1, "page_size": 25}`.
Search ignores case, and sort ties use ascending ID. Page numbers start at 1;
numbers past the end return the last page, or page 1 when nothing matches.

Errors answer `{"error": "..."}`. When the error is about one field of the
body (a `400`, or a `409` for a hostname another app has), it also names it:
`{"error": "port must be between 1 and 65535, or 0 to detect it", "field": "port"}`.

`GET /healthz` needs no credentials and answers `200` when the service is up.

</details>

## 🪝 Push to deploy

Make every `git push` redeploy your app automatically.

**Repos read through a GitHub Connection need nothing:** the Connection's
GitHub App already sends their pushes, with its own secret, so a Node that
only deploys through Connections sets no `PANTALAN_WEBHOOK_SECRET`. If you
added a webhook to such a repo by hand, delete it, or every push deploys
twice. Moved the Dashboard from an IP address to a domain? Click **Send
pushes to this address** on the Connection's row on the GitHub page.

For any other repo, add a webhook by hand:

**1. Pick a webhook secret** and add it to the server's settings:

```sh
echo "PANTALAN_WEBHOOK_SECRET=$(openssl rand -hex 32)" | sudo tee -a /etc/pantalan/pantalan.env
sudo systemctl restart pantalan
sudo grep PANTALAN_WEBHOOK_SECRET /etc/pantalan/pantalan.env   # copy this value
```

**2. Add the webhook on GitHub**, in your repo's **Settings → Webhooks →
Add webhook**:

| Field | Value |
|---|---|
| Payload URL | `https://<dashboard-domain>/webhooks/github`, or `https://<your-server-ip>:8443/webhooks/github` if you use the IP listener |
| Content type | `application/json` |
| Secret | the value of `PANTALAN_WEBHOOK_SECRET` |
 | SSL verification | **Enable** with a [Dashboard Domain](docs/administration.md#dashboard-domain) and its trusted certificate; **Disable** only on the self-signed IP listener |
| Events | Just the `push` event |

Now pushing to the app's branch starts a Deployment of that commit. The
app's `repo_url` must be the repo's `https://github.com/....git` clone URL
for the push to find it.

> [!NOTE]
> Disabling SSL verification only stops GitHub checking *who* it's talking
> to. The traffic is still encrypted, and Pantalan rejects any payload
> whose signature doesn't match your secret.

## 🧰 Everyday commands

 Run shell commands on the server.

| Task | Command |
|---|---|
| Upgrade to the next supported Release | **Settings → Upgrades**, or download the next supported Release's `install.sh` and run `sudo sh install.sh` |
| Repair a broken install | `sudo sh install.sh` |
| New Admin password | `sudo pantalan admin reset-password` |
| Enrollment code | `sudo pantalan admin enrollment-code` |
| Reset lost authenticator | `sudo pantalan admin reset-mfa` |
| Show the Admin's username | `sudo pantalan admin show` |
| Check the Dashboard certificate | `sudo pantalan tls fingerprint` |
| Installed version | `pantalan version` |
| Service status | `sudo systemctl status pantalan` |
| Service logs | `sudo journalctl -u pantalan -f` |
| Restart after editing settings | `sudo systemctl restart pantalan` |
| Uninstall (keeps your data) | `sudo sh install.sh --uninstall` |
| Remove everything | `sudo sh install.sh --purge` |

 Re-running the installer preserves your data and settings, but restarts
 the service. See the [installation guide](docs/installation.md) for
 upgrades, rollbacks and what uninstall keeps.

## 🔧 Configuration

Settings live in `/etc/pantalan/pantalan.env`. After changing one, run
`sudo systemctl restart pantalan`.

| Variable | Default | What it does |
|---|---|---|
| `PANTALAN_ADMIN_TOKEN` | *(generated)* | Bearer token for the API |
| `PANTALAN_DASHBOARD_ADDR` | `:8443` | Dashboard, API, webhooks (HTTPS) |
| `PANTALAN_ADMIN_TOOLS_ADDR` | `:8444` | The Databases' admin tools (pgAdmin, phpMyAdmin), HTTPS, for the signed-in Admin |
| `PANTALAN_PROXY_ADDR` | `:80` | Where apps are served |
| `PANTALAN_PROXY_TLS_ADDR` | `:443` | Where apps are served over HTTPS, for Domains with a Certificate; if it can't be bound, apps are served over HTTP only |
| `PANTALAN_DATA_DIR` | `/var/lib/pantalan` | Database, builds, logs, certificate |
| `PANTALAN_WEBHOOK_SECRET` | *(empty: hand-added webhooks off)* | Secret of webhooks added to repos by hand; GitHub Connections don't use it |
| `PANTALAN_WORKERS` | `2` | How many Deployments run at once |
| `PANTALAN_PUBLIC_IP` | *(empty)* | The Node's Public IP, an IPv4 address, for test domains and the DNS hint; without it, the first public IPv4 on the Node's interfaces, else the answer of `https://api.ipify.org`; set it behind NAT, a load balancer or with several public IPs |
| `PANTALAN_FIREWALL` | `ufw` | Installer only: `off` leaves the firewall alone |

> [!TIP]
> To move the Dashboard to another port, run the installer with
> `--dashboard-port N` instead of editing the file, so the firewall rule
> moves too.

## 📚 Documentation

| Guide | For |
|---|---|
| [Installation](docs/installation.md) | Install flags, what the installer changes, firewall, upgrade, rollback, uninstall, verifying releases |
| [Administration](docs/administration.md) | The Admin account, sign-in rules, the Dashboard certificate, all settings |
| [Development](docs/development.md) | Running Pantalan locally, testing the installer, releasing, code layout |
| [Architecture](docs/architecture.md) | How Pantalan is built and how a Deployment works |
| [Changelog](CHANGELOG.md) | What changed in each release, and how to upgrade |
| [Roadmap](docs/roadmap.md) | What may come next |
| [Glossary](GLOSSARY.md) | What we mean by Node, App, Deployment, Admin, ... |
| [Decisions](docs/adr) | Why things are the way they are |

## 🔒 Security

 - The Dashboard is **HTTPS only**. On the IP listener, compare its
   self-signed certificate fingerprint (`sudo pantalan tls fingerprint`)
   with what your browser shows before signing in.
- The **Admin password** is generated at install. A **Password change** in
  Settings replaces it with one you choose (needs the current password,
  signs out every other session); a **Password reset** on the server
  (`sudo pantalan admin reset-password`) prints a new generated one and
  signs out every session. Repeated failed sign-ins are slowed down, up to
  15 minutes between attempts.
- The **Admin Token** works only for the API, never for the Dashboard. Keep
  it secret: anyone with it can deploy containers on your server.
  [Rotate it from the installation Node](docs/administration.md#rotate-the-admin-token).
 - Pantalan binds App containers' host ports to `127.0.0.1`. Public
   requests reach them through the proxy, not those container ports.
- Anything in the `docker` group is effectively root on the server. Only
  run code you trust.

More in [Administration](docs/administration.md).

## 🤝 Contributing

The quickest way to hack on Pantalan only needs Docker:

```sh
git clone https://github.com/jimcru21/pantalan.git
cd pantalan
docker compose up
```

It prints the dev Admin's password and Admin Token, serves the Dashboard on
https://localhost:5173 with hot reload, and rebuilds the server within
seconds whenever you save a Go file. Apps you deploy are served at
http://localhost:8080.

Before opening a pull request:

```sh
make check   # go vet, race tests and gofmt, plus the SPA's type check, linters and tests (needs Node)
```

Commit titles follow [Conventional Commits](https://www.conventionalcommits.org/)
(`feat(proxy): route requests by Host header`). See
[Development](docs/development.md) for everything else, and
[open an issue](https://github.com/jimcru21/pantalan/issues) for bugs and
ideas.

## 🙏 Inspiration

Pantalan stands on the shoulders of [Coolify](https://coolify.io),
[Dokploy](https://dokploy.com) and Tugport, which showed how pleasant
self-hosting can be.
