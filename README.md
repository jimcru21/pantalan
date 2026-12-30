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
> Read the [changelog](CHANGELOG.md) before upgrading. Pantalan v1 supports
> amd64 only. On arm64, use the [v0.22.0 installer](https://github.com/jimcru21/pantalan/releases/download/v0.22.0/install.sh).

## 📋 Requirements

| | |
|---|---|
| **OS** | A fresh Debian 12, Debian 13, Ubuntu 24.04 LTS or Ubuntu 26.04 LTS |
| **CPU** | amd64 for v1; arm64 stays on v0.22.0 |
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

Go to `https://<your-server-ip>:8443`.

Your browser will warn you about the certificate. That's expected: the
 Dashboard uses a self-signed certificate. Check that the fingerprint your
 browser shows matches the one in the summary, then continue. After signing
 in, you can [set a Dashboard Domain](docs/administration.md#dashboard-domain)
 to use a hostname with a browser-trusted certificate.

### 3. Sign in

Use the Admin username and the password from the summary. You'll land on
the Overview: what needs your attention, your Projects and the server's
health. To add an authenticator, open **Settings → Account** and
[turn on two-factor sign-in](docs/administration.md#first-enrollment).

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

The same steps, for scripts. See the [Automation API guide](docs/automation-api.md)
and [OpenAPI contract](docs/openapi-v1.json) for the supported operations.

**1. Load your Admin Token** from your secret store into `TOKEN`. On an
installed Node it is stored as `PANTALAN_ADMIN_TOKEN` in
`/etc/pantalan/pantalan.env`. Keep it out of shell history and logs.

**2. Set the API address** to your trusted HTTPS endpoint. Use a
[Dashboard Domain](docs/administration.md#dashboard-domain) or configure the
client to trust the [Dashboard certificate](docs/administration.md#dashboard-certificate).

```sh
API='https://pantalan.example.com/api/v1' # replace with your Dashboard address
```

 **3. Create a Project, then the app in it.** Replace `<project-id>` with
 the ID returned by the first command and `your-app-id` with the ID
 returned by the second:

```sh
 curl -sS "$API/projects" -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"name": "demo"}'
 curl -sS "$API/apps" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{
    "project_id": "<project-id>",
    "name": "hello",
    "repo_url": "https://github.com/<you>/<repo>.git",
    "branch": "main",
    "port": 8080
  }'
 APP_ID='your-app-id'
 curl -sS "$API/apps/$APP_ID/domains" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"hostname": "hello.example.com"}'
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
 jq -Rs '{env: .}' .env | curl -sS -X PUT "$API/apps/$APP_ID/env" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d @-
```

**4. Deploy it:**

```sh
 curl -sS -X POST "$API/apps/$APP_ID/deployments" -H "Authorization: Bearer $TOKEN"
```

To deploy a specific branch, tag or commit, send `{"ref": "<branch|tag|sha>"}`
as the body.

 **5. Watch it go live.** Replace `your-deployment-id` with the ID from
 the deploy response:

```sh
 DEPLOYMENT_ID='your-deployment-id'
 curl -sS "$API/apps/$APP_ID/deployments/$DEPLOYMENT_ID" -H "Authorization: Bearer $TOKEN" # status
 curl -sS "$API/apps/$APP_ID/deployments/$DEPLOYMENT_ID/log" -H "Authorization: Bearer $TOKEN"
 curl -sSN "$API/apps/$APP_ID/deployments/$DEPLOYMENT_ID/log/stream" -H "Authorization: Bearer $TOKEN"
 curl -sSN "$API/apps/$APP_ID/log/stream" -H "Authorization: Bearer $TOKEN" # App Log, once live
```

See [track Deployments](docs/automation-api.md#track-deployments-and-database-backups)
and [follow streams](docs/automation-api.md#follow-streams) for status and
reconnect behavior.

 **6. Open it:** visit `https://hello.example.com` once its certificate is issued.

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
| [Automation API](docs/automation-api.md) | v1 behavior, compatibility, the [OpenAPI contract](docs/openapi-v1.json) and [migration from v0.22.0](docs/automation-api-migration.md) |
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
