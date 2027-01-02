# Administration

The Admin account, the Dashboard's certificate, and every setting the
service reads. For scripts, see the [Automation API](automation-api.md)
and its [OpenAPI contract](openapi-v1.json).

## Admin account

The Admin signs in to the Dashboard with a password. The installer generates
the first password and prints it once. Two-factor sign-in starts off.

### First enrollment

In **Settings → Account → Authenticator and recovery codes**, choose
**Turn on two-factor sign-in**. Enter your current password, scan the QR code
or enter the setup key, verify a code, and save the ten Sign-in recovery
codes before confirming. Other sessions are signed out. To turn it off,
confirm with both your current password and an authenticator code. This
revokes recovery codes and signs out other sessions.

### Enrollment from the Node

If the Dashboard asks for an Enrollment code or you choose to require
enrollment from the installation Node, use a private, unrecorded terminal over trusted
SSH or the Node's console. Run `sudo pantalan admin enrollment-code`. The
single-use code expires after 15 minutes; requesting another invalidates
the previous code and any unfinished enrollment. Issuing the code signs
out existing sessions and requires enrollment before signing in again.
It cannot replace an active authenticator.
If you moved Pantalan's data directory, pass it explicitly, for example
`sudo env PANTALAN_DATA_DIR=/srv/pantalan pantalan admin enrollment-code`.

At `https://<node-ip>:8443`, enter the Admin username and password, then
the Enrollment code. Add Pantalan to your authenticator app, enter its
verification code, and save the ten Sign-in recovery codes separately
before confirming. Setup doesn't sign you in: start a new sign-in using
the password and an authenticator code.

### Lost password or authenticator

Run these commands on the installation Node, not on an added Node:

| If you lost… | Run | Result |
|---|---|---|
| Password only | `sudo pantalan admin reset-password` | Prints a new password, revokes all Dashboard sessions and unfinished authorizations, and leaves the authenticator and its recovery codes intact. |
| Authenticator only | `sudo pantalan admin reset-mfa` | Prints an Enrollment code and revokes the old authenticator, its Node encryption key, its recovery codes, all Dashboard sessions and unfinished authorizations. Your password is unchanged. |
| Both | Run `sudo pantalan admin reset-password` first, then `sudo pantalan admin reset-mfa`. | Use the new password and Enrollment code to set up a new authenticator. Reversing the commands invalidates the printed Enrollment code; request another with `sudo pantalan admin enrollment-code`. |

These commands require no browser and work while the service runs,
including in Recovery Mode after it starts. With your password and a saved
unused Sign-in recovery code, you can also replace a lost authenticator
from the sign-in page without Node access.

Use `reset-mfa` if the authenticator's Node key is exposed, missing or
unreadable, including on a restored Node. It retires the old key before
showing an Enrollment code; enrolling again creates a fresh one. If the
command reports it could not retire the key, fix the indicated filesystem
problem and rerun `reset-mfa` before enrolling.

For a **Password change** in Dashboard Account settings, give the current
password and, if two-factor sign-in is on, a fresh authenticator code.
Choose a new password (15–256 characters). The change signs out all other
Dashboard sessions and keeps yours.

A session lasts while you use it: it ends after an hour without a
request, and 24 hours after sign-in in any case. Up to 20 browsers can be
signed in at once; signing in a 21st ends the oldest session. After five
failed sign-ins, each further attempt has to wait, starting at a second and
doubling up to 15 minutes; the login page says how long, and
`reset-password` clears it. The Admin Token does not sign you in to the
Dashboard. See [Automation API authentication](automation-api.md#authenticate-a-request)
for where to use it.
`sudo pantalan admin show` only reads the username (exit `3` if there is
no Admin). `sudo pantalan admin create --username NAME` prints the first
password and refuses to replace an existing Admin.
`admin create --username NAME --check` only validates the name and never
touches the database. Usernames are 1 to 32 characters of `a-z`, `0-9`, `.`,
`_` and `-`, starting with a letter, and are lowercased. The Admin can't be
renamed.

## Rotate the Admin Token

On the installation Node, use a private, unrecorded terminal over trusted
SSH or the Node's console. Dashboard access is not needed:

```sh
sudo pantalan admin rotate-token
```

The command replaces `PANTALAN_ADMIN_TOKEN` in
`/etc/pantalan/pantalan.env` (`root:pantalan`, mode `0640`) and prints the
replacement once. Save it directly to your secret manager. Do not copy
it into shell history, logs, or tickets. The running service uses it
immediately and keeps using it after a restart. Dashboard sessions, the
Admin's password and MFA, and webhook secrets are unchanged.

There is no overlap: new API requests using the old token get `401` as
soon as the replacement is published. Update the bearer credential in
each authorized API client's secret store, then check a read-only request
such as `GET /api/v1/apps` over trusted HTTPS. This command is for the
installed service. Services configured only through their startup
environment still need an environment change and restart.

If the command fails before replacing the settings, fix the reported
problem and retry. If the service cannot read the replacement, restore
`root:pantalan` ownership and group read access on the settings file and
ensure the service can traverse its parent directories.
For a lock conflict, wait for the installer, recovery
or Firewall operation to finish. For a settings or disk error, check the
ownership, permissions and contents of `pantalan.env` and available disk
space without sharing the file. If the command is interrupted, cannot
confirm persistence, or cannot print the replacement, the old token may
already be invalid. Fix the problem and rotate again from a private
terminal before updating clients. Do not restore an exposed token to
resume automation.

### Admin security Notifications

The Dashboard records successful Password changes and resets, authenticator
enrollments, replacements and resets, turning off two-factor sign-in,
Sign-in recovery code use and regeneration, and Admin Token rotations.
Using a Sign-in recovery code makes its own Notification even if you don't
complete the replacement.
Failed attempts don't make these Notifications. The messages never
include credentials, submitted codes, or authorization links.

Changes made at the command line while Pantalan is stopped appear when
the service starts. If a Notification Webhook is set, Pantalan retries
failed Admin security deliveries across restarts without undoing the
change. Clearing a Notification in the Dashboard doesn't cancel delivery.
Turning off or replacing the webhook cancels outstanding deliveries to
the previous destination.

## Dashboard certificate

The Dashboard, `/api/v1`, `/webhooks/github` and `/healthz` share one HTTPS
listener on `PANTALAN_DASHBOARD_ADDR`. TLS is always on. A plain `http://`
request to that port is redirected to the same URL over `https://`.

When `$PANTALAN_DATA_DIR/tls/cert.pem` or `key.pem` is missing, the service
creates a self-signed certificate at startup. It covers `127.0.0.1`, `::1`,
every global IP on the Node's interfaces at that moment, and the Node's
hostname, and is valid for 825 days. The service checks it at startup and
daily, and with fewer than 30 days left replaces it without a restart and
logs the new fingerprint. It is not regenerated when the Node's IPs change.

Your browser will warn that it doesn't know the certificate. Before you click
through, check that the fingerprint it shows is the Node's. On the server:

```sh
sudo pantalan tls fingerprint
# SHA256:AB:CD:...
```

The same value is in the service log at startup (`journalctl -u pantalan`).
From another machine you can read the fingerprint the port actually serves:

```sh
openssl s_client -connect <node-ip>:8443 </dev/null 2>/dev/null \
  | openssl x509 -noout -fingerprint -sha256
```

If the two differ, something between you and the Node is presenting its own
certificate: don't sign in.

Renewal keeps the certificate's key, which is what an added Node's Node
agent trusts. Regenerating makes a new key: set every added Node up again
afterwards.

To rotate the certificate (after a key leak, or to cover a new IP):

```sh
sudo pantalan tls regenerate   # prints the new fingerprint
sudo systemctl restart pantalan
```

The app proxy is unaffected: it stays on port 80, and a request there for an
unknown host (including the Node's bare IP) gets a 404, never a redirect to
the Dashboard.

## Dashboard Domain

To reach the Dashboard at a hostname of your own with a certificate
browsers trust, set a Dashboard Domain in **Settings**:

1. Point the hostname's DNS A record at the Public IP of the Node Pantalan
   is installed on (the panel shows it). Ports 80 and 443 must be open.
2. Enter the hostname under **Dashboard Domain** and save. It applies at
   once, with no restart.

The app proxy then serves the Dashboard, `/api/v1`, `/webhooks/github` and
`/healthz` at `https://<hostname>`, with the same sign-in and Admin Token.
Its Certificate always comes from Let's Encrypt; the panel shows its status
and expiry, and a failed one is retried as a Domain's is (Retry now, or on
its own after 5 minutes, doubling up to an hour), with a Notification at
most once an hour. Plain `http://<hostname>` only ever gets a 308 to
`https://`, even before the Certificate is issued; until then the HTTPS
handshake fails. There is one Dashboard Domain at most, and it can't be a
hostname an App has as a Domain, nor the other way round.

The Dashboard listener is unchanged: the Dashboard stays at
`https://<node-ip>:8443` with the Dashboard certificate, and added Nodes'
Node agents keep connecting there. The admin tools on `:8444` serve the
Dashboard Domain's Certificate when opened from it.

A GitHub Connection whose webhook URL is on the Dashboard Domain, once its
Certificate is issued, has GitHub verify TLS. Pantalan never moves a
Connection's webhook URL: after creating one at the Node's address, open
**GitHub Connections** on the Dashboard Domain and choose **Send pushes
here**.

Changing or removing the Dashboard Domain stops serving the old hostname at
once and deletes its Certificate files. If you are browsing on it, the
Dashboard asks first. The panel lists the GitHub Connections still sending
pushes to a hostname that is no longer the Dashboard Domain: move each with
**Send pushes here**.

## App deployment health checks

Open **Health check** when creating or editing an App. The same optional
fields are accepted by `POST /api/v1/apps` and `PUT /api/v1/apps/{id}`:

| Field | Default | Accepted values |
| --- | --- | --- |
| `http_health_path` | `""` | Empty, or up to 1,024 characters starting with a single `/` and using only ASCII letters, digits, or `. _ ~ / -`. |
| `http_health_timeout_seconds` | `60` | Whole seconds from 1 to 600. |
| `http_health_grace_seconds` | `0` | Whole seconds from 0 to 300. |

App reads may omit default values. On update, each omitted field keeps its
saved value, including any readiness path supplied by a Template. Send the
default explicitly to reset a field. Saving doesn't start a Deployment or
change a live or waiting Deployment. New Deployments, including rollbacks,
use the settings saved when they are queued.

A nonempty path, including `/`, must return a direct `2xx` to an HTTP GET
on the App Node starting the replacement. Pantalan doesn't follow redirects
for that check.
With no path, an App with a serving Domain (even one that's off) uses the
ordinary HTTP check, which follows redirects and accepts a final status below
`500`. With neither, Pantalan only checks that the container stays running for
five seconds. The HTTP timing settings have no effect in that case.

HTTP probing starts immediately. The grace period adds to the timeout, but
a healthy response ends the check without waiting for either to expire.
Pantalan checks once a second and limits each request to five seconds or
the remaining time, whichever is shorter. If Pantalan observes the replacement
exit or restart, the check fails even during grace. A failed replacement
doesn't displace the previous live Deployment.

## Roll back a Git App

Open a successful Deployment in the App's **Deployments** tab and choose
**Roll back to this image**. Pantalan creates a new Deployment linked to
the selected one. It runs the exact built image on the App's assigned App
Node without fetching Git or rebuilding. It uses the App's current
runtime settings, Env Vars, Volumes, Domains, and health check, and
doesn't change the App's configured Source. **Redeploy this commit** is
separate: it rebuilds from that Deployment's Git Source and can produce
a different image. Image App redeploys still pull the recorded digest.

**Rollback doesn't restore Volume or Database contents.** If the older
code expects a different schema or different files, review that before
rolling back.

History shows whether an image is [retained for rollback](#local-images)
or its availability isn't guaranteed. This is a cleanup policy, not a
live check of Docker or the registry. An unretained image can still be
used if Pantalan can verify it. Deployments made before this feature
can only be rolled back if Pantalan can establish the original image's
immutable identity.

Pantalan checks the Local image first, then tries the Build Node's
registry if it can recover the same image there. The registry still
expires images 24 hours after push; retention does not extend that
window. App Node moves do not transfer retained images or use the old
App Node for rollback. If the image is missing or different, or the
replacement fails startup or health checks, the rollback fails and the
previous Deployment keeps serving. See the failed Deployment's Log for
the reason.

## Public App rate limits

Rate limiting is off by default. In the Dashboard, open the App's
**Settings → Rate limit**, select **Enable rate limiting**, and save.
Clear the checkbox and save to turn it off. Changes don't need a Deployment.

To enable it through the API, include `"rate_limit": {}` in
`POST /api/v1/apps` or `PUT /api/v1/apps/{id}`. The object can set
`requests_per_second` (default **20**) and `burst` (default **60**)
independently; both must be positive integers. App reads return the effective
values when enabled. On update, omit `rate_limit` to keep the policy or send
`"rate_limit": null` to turn it off.

Each client IP has one budget across an App's serving Domains, on the App
Node serving it. Pantalan uses the connection's IP unless a Cloudflare peer
supplies a valid `CF-Connecting-IP`. Once the budget is used, requests get
`429` with `Retry-After` instead of reaching the App. Redirects, the Dashboard,
and private requests by Internal name aren't limited.

**Enable App IP bans** is a separate, off-by-default setting under
**Settings → Rate limit**. Set `"ip_bans": true` to opt in through the API.
Thirty individually tracked rejections in one minute ban that IP from the
App's public serving Domains for ten minutes. The triggering request and
later requests during the ban receive `429` with the remaining wait in
`Retry-After`. A request without a trustworthy client IP or throttled by
the shared overflow budget can't start a ban. When IP ban tracking reaches
capacity, Bans shows a warning; existing bans and rate limiting continue.
Turning off IP bans clears them without changing the rate limit. Turning
off rate limiting clears them too. An opted-in App's destination must
confirm its bans before it can take over, without restarting their expiry.

Each App tracks up to 4,096 client IPs; extra clients share an overflow budget
until an idle entry is reclaimed. Budgets start fresh when the policy changes,
the App moves to a new serving App Node, or its proxy restarts. Rejected
requests don't count as App Traffic. Their count is logged once per minute
per affected App on the serving App Node (`journalctl -u pantalan` on the
installation Node, `journalctl -u pantalan-agent` on an added Node).

## Nodes

The Nodes page lists every server Pantalan manages: the one it is installed
on (the App Node) and the Build Node you add (one, in this version).
[Add a Build Node](installation.md#add-a-build-node) says what setup does to
that server step by step. In short:

- **SSH, once.** Pantalan signs in as root or as a user who can `sudo`
  without a password, with one of three kinds of key:
  - **Pantalan's key**, made once per install and kept in `pantalan.db`.
    It uses SSH for setup only, so you can delete its key from the server's
    `authorized_keys` once the Node is ready.
  - **A key saved on the SSH keys page**, under a name, kept in
    `pantalan.db` until you delete it there.
  - **A private key you paste**, one the server already trusts and with no
    passphrase. It passes through the Dashboard once, for that setup, and is
    never kept: not stored, not logged, not returned by the API. A stolen
    `pantalan.db` holds no copy of it.
- **What it changes.** It installs Docker CE when the server has no Docker
  (and refuses any Docker other than Docker CE 28 or newer, removing
  nothing), copies `/usr/local/bin/pantalan`, writes
  `/etc/pantalan/agent.conf` (root only: it holds the Node's secret) and
  installs `pantalan-agent.service`, run as root. It changes no firewall
  rule and adds no user.
- **Which address and port.** The Node agent connects out to this Node's
  Dashboard port (`PANTALAN_DASHBOARD_ADDR`, `8443` by default) at the
  address given when adding it, the Public IP unless you change it. The
  added server must reach that address and port; it needs no open port of
  its own.
- **A failed setup** shows the step and the reason in its log, leaves no
  Node, removes the Node agent's files it added where it can and never
  removes Docker. It makes a Notification, which links to the setup log,
  as does a setup cut off by a stop of Pantalan.
- **Status and Notifications.** An added Node's status follows the same
  rule as this Node's, on what its Node agent reads of it, with one more,
  worst, status: can't be reached, while its Node agent isn't connected,
  whether or not anything is building. When any Node's status gets worse,
  Pantalan makes a Notification naming the Node and sends it to the one
  Notification Webhook; getting better makes none. An added Node's Node
  agent has 2 minutes to connect again before its Node counts as can't be
  reached, so a restart of Pantalan or of the Node agent notifies no one.
  For an added Node, the same failure notifies at most once an hour, and
  can't be reached notifies again each hour while it lasts, so **a Build
  Node that is switched off notifies once an hour until it is removed.**
  This Node notifies each time its status gets worse.

### Respond to Node loss

**Unreachable is not fenced.** It says Pantalan lost contact with the Node
agent, not that the host, containers or writes stopped. Pantalan does not
automatically fail over or migrate these workloads.

#### If only the management link is down

1. Check public traffic and the host independently of the Dashboard.
   Containers and same-Node private traffic can keep running. The App
   Node's proxy can keep serving routes it holds in memory; restarting
   its agent while disconnected loses those routes until it reconnects.
   Do not restart the agent or Docker merely because the Dashboard says
   unreachable.
2. Restore the Node agent's outbound path to Pantalan. Cross-Node private
   traffic depends on the [relay](adr/0023-apps-and-databases-choose-their-app-node.md):
   existing streams can break and new connections can fail while it is
   down. Check fresh Internal-name requests after reconnect, and confirm
   clients reopen broken sessions. Same-Node access does not prove the
   relay works.
3. Check that the Node becomes reachable and run a real management
   operation, not just a status read. For example, take a Volume Backup
   in an approved maintenance window, check that it becomes **Protected**,
   and verify that the App resumes. Do not recover onto another Node
   based on a management disconnect alone.

#### If the App Node is permanently lost

1. Fence the original host out of traffic, writes and shared services.
   Verify the fence independently, for example through the provider's
   power or network controls. Keep it in place through cutover. If
   Pantalan's own Node was lost, follow
   [Installation recovery](#restore-on-a-clean-node) first.
2. Add a clean replacement App Node. Restore each Database to a new,
   compatible Database there using
   [Restore a Database Backup from S3](#restore-a-database-backup-from-s3).
   Use a new name if the old one is still registered; don't delete the
   source Database to free its name. Verify the restored data, update
   dependent Apps with the new Internal name and credentials from
   **Connection**, and redeploy those Apps.
3. [Recover App Volumes](#recover-app-volumes) on the original App record.
   Choose the exact protected object, identify the fenced source and
   select the replacement. Verify the restore and explicitly authorize
   a Deployment; restoring the files does not authorize serving.
4. Validate the running App, known file contents and queries from its
   clients. App Domain Certificates are Node-local; reissue any missing
   Certificates on the replacement. Coordinate any DNS changes needed
   for issuance, switch the Domain to the replacement, and verify
   trusted HTTPS at the new target before declaring recovery. Do not
   return the old host to traffic or writes.

#### If the Build Node is permanently lost

Remove the lost registration, then add a fresh Build Node; **Set up
again** is for repairing the same Node. Between registrations, Git builds
fall back to the Node Pantalan is installed on. Verify a new Git
Deployment's build and registry pull in its Deployment Log and check its
response. Check that already-serving Apps stayed online without redeploying
them.

A lost Build Node registry does not mean the App Node lost its Local
image. As described in [#585](https://github.com/jimcru21/pantalan/issues/585),
[rollback](#roll-back-a-git-app) can still use a verified exact image on
the currently assigned App Node. A new, empty registry cannot recover
an image that was held only on the lost Build Node. Without an exact
copy, rollback fails without rebuilding or displacing live service.
**Redeploy this commit** explicitly rebuilds and may produce a different
image. Neither action rewinds Volume or Database data.

### Builds on the Build Node

Once the Build Node is ready, every build of every App runs on it,
including commit redeploys. Until then, or without a Build Node, builds
run on the Node Pantalan is installed on. An App whose Source is an Image
is pulled on this Node as before. Pantalan still fetches the repository
and runs `railpack prepare` here, so a GitHub Connection's token never
leaves this Node; the checkout and the build's secrets (the App's env
vars) cross the Node agent's link. Before the builder's output, the
Deployment Log names the Node that builds and says whether cached build
layers are allowed or bypassed. For a build on the Build Node it then
says how much crossed the link, followed by
`==> pulling the image from the Build Node <its hostname>'s registry`
and how long that pull took and how much it moved.

- **Only the layers the App Node lacks cross.** The build pushes its
  image to a registry (zot) on the Build Node, listening on its loopback
  only, and this Node pulls it from there through the Node agent's link,
  so unchanged base layers cross once (ADR 0019). The registry deletes
  each image a day after its push.
- **An App on another App Node** is pulled by that Node's own Docker, and
  its image never lands on this Node. For the length of the pull its Node
  agent listens on a port of that Node's loopback and passes each request
  on to Pantalan at the address it already connects to, so no port needs
  opening; Pantalan lets it read that App's image and nothing else. The
  Deployment Log's lines then end `on the App Node <name>`. The pull waits
  for that Node's Node agent as a build does for the Build Node's. A
  failed pull fails the Deployment, and the live one keeps serving.
  Without a Build Node, this Node builds the image and sends all of it to
  the other App Node on every Deployment.
- **When the Build Node can't be reached**, a Deployment fails with
  `the Build Node <name> can't be reached: its Node agent isn't connected`
  in its Deployment Log and the usual Notification, and nothing is built
  here. Remove the Build Node to build here again.
- **When another App Node can't be reached**, a Deployment to it first
  waits up to 30 seconds for its Node agent to connect, as one does for the
  Build Node's, so one queued while Pantalan restarts goes on by itself. It
  stays queued meanwhile, and you can cancel it. Then it fails with
  `the App Node <name> can't be reached: its Node agent isn't connected`;
  nothing is built, and the live Deployment keeps serving. Stopping or
  restarting an App there, and its Databases, fail at once.
- **Its build cache** is kept by BuildKit in a container on the Build Node
  (`buildx_buildkit_pantalan-build-node0`) and pruned by BuildKit's own
  limits, which scale with the server's disk; Pantalan prunes nothing
  there.
- **Concurrency** is unchanged: up to `PANTALAN_WORKERS` builds at once.
  A build still running an hour after it started fails its Deployment
  and stops on the Build Node, as on this Node; time it waited for the
  Build Node to be brought up to date doesn't count.
  A build Pantalan stops, by stopping or restarting, stops on the Build
  Node too, and its Deployment is marked failed at startup as before.

### Setting a Node up again

Use **Set up again**, on an added Node's page, when its Node agent is
broken (the Node can't be reached and restarting the server didn't help)
or when the address it connects to has stopped working, say because this
Node's IP changed. It repairs the Node without removing and adding it, so
the Node keeps its place in the list and its Usage. With the Admin Token:
`POST /api/v1/nodes/<id>/setup`, with the same body as adding one.

The form starts from how the Node was last set up: its host, SSH port and
user, and the address its Node agent connects to; change any of them.
Sign in with Pantalan's key, which you may have to put back in the user's
`authorized_keys`, or paste a key of your own, never kept, as when adding
a Node. Pantalan then runs the same steps with the same live log, and
gives the Node a **new secret**: once the Node is ready, the old secret is
refused.

**A failed setup again leaves the Node as it was**: its old secret and
addresses, and on the server the Node agent's old settings, which setup
puts back. It removes nothing, and never Docker.

### The Node agent's version

A Node agent always runs Pantalan's version, so after you upgrade
Pantalan you never upgrade a Node by hand. When a Node agent connects it
reports its version; if that isn't Pantalan's, Pantalan sends it its own
binary over the link. The Node agent checks the binary arrived whole (its
SHA-256), swaps it in for `/usr/local/bin/pantalan` and restarts into
it. A binary that fails the check is deleted and the old Node agent
keeps running. A Node agent of Pantalan's version is left alone.

Until the versions match, no build goes to the Build Node and no
Deployment to an added App Node. A Deployment waits while the Node agent
replaces itself (its Deployment Log says
`==> waiting for the Build Node <name>'s Node agent to replace itself`, or
the App Node's), for up to 2 minutes. If the replacement fails, or the
Node agent doesn't come back running Pantalan's version in time, the
Deployment fails as for a Node that can't be reached, naming the reason.
The Node's status says so too: unknown while its Node agent replaces itself, and
can't be reached, with the reason, once that failed. **A Node agent
that fails to replace itself is repaired with Set up again**, which
copies Pantalan's binary over SSH.

### Node refresh of added Nodes

Once a day, on a timer of its own so that waiting for builds,
Deployments and Databases never holds up the rest of the daily
maintenance, Pantalan runs a **Node refresh** of each added Node whose
Node agent is connected, so you never sign in to patch it. It upgrades
Docker's packages, and on the Build Node it then replaces BuildKit and the
registry when either runs another version than the one Pantalan pins
(keeping BuildKit's build cache and the registry's storage). For Docker's
packages the Node agent runs, as root:

```sh
apt-get update && apt-get install --only-upgrade --allow-change-held-packages docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
```

- **Builds come first.** A Node refresh waits until the builds running on
  the Node have ended, and a build that arrives meanwhile waits for it
  (its Deployment Log says `==> waiting for the Build Node to be brought
  up to date`), then runs.
- **So do Deployments to an added App Node.** A Node refresh there waits
  for the Deployments pulling or loading their image, starting or being
  health checked on it, but not for one still building elsewhere. A
  Deployment that reaches the App Node meanwhile waits for the Node refresh
  (its Deployment Log says `==> waiting for the App Node <name> to be
  brought up to date`), then goes on, even when the refresh failed. The
  wait doesn't count towards the build time limit, and you can cancel the
  Deployment during it.
- **It waits for Databases on an added App Node too**: for a Backup or a
  restore running there, a Database being created, started, restarted or
  given another Size until it is running or failed, and a password change.
  New ones aren't held but refused (409), from when the Node refresh
  starts to wait until it ends, naming the Node and saying its Docker is
  being brought up to date: try again once that has ended. So behind a
  long Backup or restore they can be refused for an hour and the upgrade
  after it. A refused action changes nothing. A scheduled Backup due then
  is skipped, said in Pantalan's log, and taken by the first check after
  it (one a minute). Stopping and deleting a Database, changing the Size
  of a stopped one, and what changes nothing (starting one that runs or is
  starting, or setting the Size it has) are never refused for a Node
  refresh.
- **Refresh now.** The Build Node's page has a **Refresh now** button
  (`POST /api/v1/nodes/{id}/refresh`) that runs a Node refresh of it at
  once, waiting for builds the same way; the page shows it running, then
  its outcome. It is refused, saying why, while the Build Node isn't
  ready or its Node agent isn't connected; App Nodes don't have it.
- **It upgrades a Docker you installed yourself too**, Docker CE you had
  before adding the Node included, and one you pinned with `apt-mark
  hold`. Only those packages are upgraded, and only the ones installed;
  the server's other packages are left alone. There is no setting to turn
  it off.
- **The Node's page** shows the Docker version, when its last Node
  refresh ran and, when that failed, why. A failed Node refresh makes no
  Notification of its own, whether it ran on its own or you started it;
  the next day's tries again.
- **This Node is never refreshed by Pantalan**: upgrade its Docker as you
  always have.

### Local images

In **Nodes**, choose **Images** on a Node to see what its Docker engine
holds. Each Local image is listed by its ID with all its tags (or
**Untagged**), image size, and whether a container or Deployment still
needs it. Stopped containers and containers Pantalan didn't create count.
If a container mounts an image without specifying its full image ID,
Docker may not tell Pantalan which image it mounted. Pantalan blocks
deletion of other images on that Node rather than guess.
Image size isn't the space deletion would free: images can share layers.
This view doesn't include the Build Node's registry or BuildKit cache.

Choose **Delete** on an eligible Local image to confirm its Node, image
ID and all tags. Deletion affects only that Node and doesn't require
Pantalan to have created the image. If the inventory changed, reload it
and confirm again. If the Node is busy, try again when its work finishes.
Docker may refuse deletion, including when an image has several tags.
Pantalan doesn't force deletion or prune other images.
Deleting a retained Local image also requires confirming that rollback
may no longer be possible. API callers include `"allow_rollback_loss": true`
along with the confirmed tags.

**Automatic Local image cleanup** in **Nodes** is off until you turn it
on. This one switch covers every Node. Each day Pantalan checks for
verified Pantalan-managed Local images without unmanaged tags. An image
can be removed only after Pantalan first saw it unused at least seven
days ago. Seeing it in use, including a Deployment starting between daily
checks, starts the wait over. Restarting Pantalan preserves the wait;
turning cleanup off and on starts it over. A tag alone never proves that
Pantalan manages an image.

Pantalan protects the five most recently successful distinct Git-built
images per App on its current App Node, including the live Git-built
image. A successful rollback moves that image back to the front of the
list; failed and cancelled Deployments do not count. When retention
expires, the seven-day unused-image grace period starts over. Retention
doesn't protect against manual deletion or cleanup outside Pantalan.

**Last image cleanup** shows the result and time for each Node. A busy
or unreachable Node is skipped until the next daily check. A failure on
a reachable Node makes a Notification. If Docker refuses one image with
a conflict, Pantalan still tries the other eligible images on that Node.
Cleanup doesn't touch the Build Node's registry, build cache, containers,
networks or volumes.

### Removing a Node


Remove an added Node from its page (Remove), or with the Admin Token:
`DELETE /api/v1/nodes/<id>`. The Node Pantalan is installed on can't be
removed, nor a Node while it is being set up.

- **Builds** go back to this Node from the next Deployment. A build
  already running on the removed Build Node isn't moved: it ends on its
  own, and the Node agent waits for it before it goes.
- **The Node agent** stops and removes its service, its binary, its
  file and an App Node's Certificates and keys (`pantalan-agent.service`,
  `/usr/local/bin/pantalan`, `/etc/pantalan/agent.conf`,
  `/var/lib/pantalan-agent`). **Docker stays**, with its images and the
  build cache, as do Pantalan's key in `authorized_keys` if you left it
  and the server's [Firewall](#firewall), just as it is. Pending SSH sign-in
  changes are reverted before the Node agent's binary is removed. If
  rollback fails, the binary is kept for recovery; resolve the failure
  and finish removal on that Node.
- **The Node's secret** is refused from then on, so a leftover Node agent
  can't connect again, and **its Usage is deleted** with it.
- **A Node that can't be reached** is removed all the same, but its Node
  agent stays on the server, retrying and refused. Remove it by hand, as
  root on that server:

  ```sh
  sudo sh -ec '
    if [ -e /etc/systemd/system/pantalan-agent.service ]; then
      systemctl disable --now pantalan-agent.service
    fi
    if [ -e /var/lib/pantalan-ssh/change.json ] && [ -e /usr/local/bin/pantalan ]; then
      /usr/local/bin/pantalan ssh-recover remove
    fi
    rm -f /etc/systemd/system/pantalan-agent.service /etc/pantalan/agent.conf /usr/local/bin/pantalan
    rm -rf /var/lib/pantalan-agent
    rmdir /etc/pantalan 2>/dev/null || :
    systemctl daemon-reload
  '
  ```

Once it is removed you can add a Build Node again, the same server or
another.

## Upgrades

Before an Upgrade, follow the [preparation and validation runbook](installation.md#prepare-and-validate-an-upgrade).

**Settings → Upgrades** shows the **Release** Pantalan runs. When a newer
Release is available, **Update available** in the sidebar links to that
panel. The API reports the running Release at `GET /api/v1/upgrade`.
A development build shows `(devel)` and can't be Upgraded.

When a supported next Release exists, the Upgrades panel lists it and
any later steps in order. **Upgrade to vX.Y.Z** is available once the
[Dashboard verification](#verify-a-downloaded-copy-in-the-dashboard) or [Verification receipt](#submit-a-verification-receipt) is current, unless
the step is supported entry into the designated bootstrap Release, which
does not require a receipt. If you lose your Recovery Kit, replace it,
then capture and verify a new Installation Backup. A manual copy retrieved
from independent storage qualifies; S3 is not required. Keep separate
Database Backups and Volume Backups for workload data. The Upgrades
panel explains when newer Releases exist but none can be reached. It asks
you to confirm the next step and links that Release's changelog:
read it, and any "Upgrading from" steps, before you go on. The Upgrade
runs that Release's installer as root, exactly as a manual upgrade does
(see [Upgrade without SSH](installation.md#upgrade-without-ssh)). It first
waits for the builds, Backups and restores running, and Deployments you
start meanwhile queue behind it; a banner on every page says what it waits
for, such as "Waiting for 2 builds to end before upgrading". While it
runs, a banner on every page says "Upgrading to vX.Y.Z… the Dashboard
restarts"; the Dashboard reloads on its own once Pantalan answers with the
new Release. If it hasn't after 5 minutes, the banner says the Upgrade
didn't finish and gives the command to read the installer's log over SSH.

The panel then shows the last Upgrade: when it ended, from and to which
Release, and whether it worked. A failed one shows the installer step it
failed at and the end of the installer's log, and offers **Upgrade
again**: the installer resumes where it stopped. Nothing is rolled back for
you; to go back, see [Rolling back](installation.md#rolling-back).

An install made before the Upgrade units existed still checks for and
shows the supported path, but offers the next Release's install command
instead of the button: run it once over SSH, and later Upgrades need none.

While an Upgrade runs, a new Backup or restore is refused, since the
restart would cut it short; a scheduled Backup due then is skipped, said
in Pantalan's log, and taken at the next check. If the root runner never
ends the Upgrade (`pantalan-upgrade.path` isn't running, or systemd
stopped the runner at its 30-minute timeout), Pantalan drops the request
after 30 minutes and records the Upgrade as failed, so Deployments,
Backups and Upgrades go on.

Once a day Pantalan checks GitHub's published Releases for supported
Upgrade steps. **Check now** (or `POST /api/v1/upgrade/check`) checks
immediately. A supported next Release adds **Update available** to the
sidebar. A failed check shows the reason and when it tried, preserves the
previous result, and makes no Notification. The result is kept in memory
until Pantalan restarts.

### Automatic Upgrades

The **Automatic Upgrades** switch on the Upgrades panel (off by default;
`PUT /api/v1/upgrade/automatic` with `{"automatic": true}`, read as
`automatic` in `GET /api/v1/upgrade`) has the daily check Upgrade
Pantalan one step along the same supported path as the button. It waits for
running builds, Backups and restores, and runs that Release's installer
as root. Read each Release's changelog for "Upgrading from" steps anyway:
an automatic Upgrade doesn't stop for them. For unattended Upgrades,
arrange off-Node storage, retrieval and independent verification of
fresh Installation Backups, and [automate receipt submission](#submit-a-verification-receipt).
Keep the Recovery Key and verifier private key off the installation Node.
An unmet prerequisite makes an `upgrade_deferred` Notification once
while the condition persists. Automatic Upgrades stay enabled, check
again each day and proceed once eligible.

A failed Upgrade suspends automatic Upgrades, even if you started it
yourself over SSH or in the Dashboard. When Pantalan can run, it
notifies you of the suspension and its reason. The next daily check
does not retry until you [explicitly resume automatic Upgrades](installation.md#rolling-back).
If the Dashboard is down, see [Rolling back](installation.md#rolling-back)
and the installer log, `/var/log/pantalan-install.log`.

## SSH sign-in settings

Open **Security** to inspect SSH on the Node Pantalan is installed on, or
open an added App Node or Build Node's page to inspect that Node. The
listening ports are read-only and show where OpenSSH is listening now,
including socket activation. They don't say which connections the
[Firewall](#firewall) lets through.

Before choosing **Disable password sign-in**, make sure you can sign in
without a password. Pantalan refuses the change if it cannot verify that
passwords are blocked, or if it would break a configured sign-in method
such as keyboard-interactive MFA. **Remove Pantalan’s password restriction**
returns control to the Node's own SSH configuration without removing a
direct root login restriction.

Keep your current SSH session open. Review the change, then choose
**Start temporary change**. Test a new connection with your usual SSH
client and confirm in the Dashboard within five minutes. **Security**
links to the pending change; the panel shows the time left and deadline.
If the test fails, choose **Revert now**. The Node restores the previous
settings if you don't confirm or if it reboots first. If the result of an
action is unclear, choose **Check status now** before trying it again.

Password sign-in and direct root login describe OpenSSH policy, not
whether a particular account can sign in. **Key only** isn't the same as
disabled. Conditional rules or another sign-in method can make the answer
vary. **Could not verify** means Pantalan couldn't confirm the setting, for
example when the files changed after the running service started.
If Pantalan couldn't read the Node's SSH status, choose **Check status now**
to read it again.

## SSH brute-force protection

On **Security** or an added Node's page, choose **Enable protection** to
install Fail2Ban if needed and start Pantalan's SSH jail on that Node.
Five matching failures from the same IP in ten minutes trigger a
ten-minute ban. Pantalan checks OpenSSH's journal and the ban rules for
the active SSH listeners before reporting **On**. If coverage is unclear,
choose **Check protection now** to read the current status without
changing it.
If the listeners change, disable and re-enable protection to cover the
new ports.

An SSH jail you already manage is read-only in the Dashboard. **Disable
protection** stops only Pantalan's jail and clears its bans; it leaves
other jails, Fail2Ban packages and the Node's Firewall alone. Disable
protection first if you intend to switch to your own SSH jail.

The Admin Token can read `GET /api/v1/nodes/{id}/ssh/protection`. The
`POST` actions under that path, `/enable` and `/disable`, require a
signed-in Dashboard session. They return the Node's reported state and
any problem verifying the operation. **Unavailable** is not **Off**:
check again when the Node reconnects before trying a change again.

## Bans

**Security → Bans** also shows App IP bans, with the App, IP, reason,
originating Node, expiry, and enforcement status. Unbanning an App IP
affects only that App, including when you start from a Node's Bans tab.
For an App ban use `DELETE /api/v1/bans/apps/{app}/{ip}` with a signed-in
Dashboard session. A pending removal hasn't been confirmed by the Node.

**Security → Bans** shows Pantalan-managed SSH bans across Nodes. A Node's
**Bans** tab shows just that Node. The bans are local: an SSH ban here
doesn't block the Dashboard, Apps, or SSH on other Nodes. Pantalan shows
the originating Node and why it banned the IP, not an estimated expiry.
An unavailable list is not an empty list. A list can be readable even
when Pantalan couldn't verify enforcement on all SSH listeners.

Choose **Unban** and confirm to lift only that IP's SSH ban on the named
Node. An SSH ban for the same IP on another Node stays in place. Pantalan
doesn't list or lift bans in operator-managed jails.

The Admin Token can read `GET /api/v1/bans` for all Nodes or
`GET /api/v1/nodes/{id}/bans` for one Node. Both return Node reports;
an omitted `bans` field means no list was read, not zero bans.
`POST /api/v1/nodes/{id}/ssh/protection/unban/{ip}` requires a signed-in
Dashboard session.

## Firewall

The Dashboard's **Security** page shows the Firewall of the Node Pantalan
is installed on, as ufw has it now, and an added Node's page shows that
Node's; the API answers the same at `GET /api/v1/nodes/{id}/firewall`, the
first Node's ID being `node`. It reads ufw when you open the page and when
you come back to its browser tab, so a rule you changed over SSH shows then.

- **On or off.** Its rules show while it is off too, but block nothing
  until it is on.
- **The Required ports**: the App Node's proxy ports (80 and 443 by default),
  plus the Dashboard's and the admin tools' on the Node Pantalan is
  installed on. A Build Node has none. **Not all sources** means the
  Firewall doesn't guarantee access from every source over TCP. **Rules
  inactive** means the Firewall is off. Neither is an external connection
  test.
- **Every rule**, whoever made it. One that allows a port, or a range,
  shows its port, protocol, source and note (ufw's comment); any other,
  such as a deny or an app profile, shows as ufw prints it. A rule for both
  IPv4 and IPv6 is one row. The rules that open a Required port or let SSH
  in are marked.

You can change it there too, on any Node:

- **Open port** opens a port, or a range such as `6000:6010`, for TCP, UDP
  or both, to anyone or only to the IP address or CIDR you give as its
  source. A note says why; `pantalan` and `pantalan-ssh` are taken, as the
  installer knows its own rules by them. ufw needs a rule for each protocol
  of a range, so one for both becomes two rows.
- **Edit** changes a port's rule, whoever made it: its port, protocol,
  source and note. The new rule is added before the old one is removed, so
  limiting SSH to your address never closes it in between. If ufw can't
  remove the old one, both stay and the message says so. SSH then lets in
  only that address: if it changes and Pantalan is down too, only your
  server provider's console is left. The edited rule takes the old one's
  place among the others, as ufw goes by the first rule about a port; when a
  deny before it would keep the port closed, the edit is refused and names
  that rule. One that gets an IPv6 source, or had one, or goes from one
  source to anyone, comes after the others instead. A rule with the note
  `pantalan` or `pantalan-ssh` becomes yours once you save it, and loses
  that note. Any other kind of rule, such as a deny, can't be edited.
- **Close** deletes a port's rule, and **Remove** any other rule, hand-made
  ones included. Before you close SSH's, make sure you have another way in:
  if Pantalan is down too, only your server provider's console is left. The
  port may stay open through another rule, or by what the next paragraphs
  describe.
- **A Required port's allow rule can't be removed or narrowed**, including
  an allow limited to a source, interface or destination. **Allow TCP from
  anyone** adds a public TCP allow with the note `pantalan`; **Add explicit
  allow** does the same when only ufw's default makes the port open (the
  API's `by_rule` is false).
  ufw uses the first matching rule. If Pantalan names a blocking rule,
  remove it from the Firewall and try again. Pantalan won't replace an
  existing deny or move a new allow ahead of it.

Changes are made one at a time, and the page reads the rules again after
each. The API does the same with `POST /api/v1/nodes/{id}/firewall/rules`, and
`PUT` and `DELETE /api/v1/nodes/{id}/firewall/rules/{rule}`. Ports you opened stay open
when Pantalan is uninstalled.

Two things can make a port reachable whatever the rules say, and the page
shows both, whether the Firewall is on or off:

- **A default that lets ports in.** When ufw's default for incoming traffic
  is neither deny nor reject, every port no rule is about is open, so
  closing one does nothing. The page warns, and the API's `default_allows`
  is true. Pantalan doesn't change the default: check first that a rule opens
  SSH and each Required port, as they would be blocked too. **Add explicit
  allow** previews a TCP rule from any source; **Add TCP allow rule** applies
  it. Then run `sudo ufw default deny incoming` on the Node.
- **Ports Docker publishes.** Docker can forward them ahead of ufw, whether
  they are published on every address or a specific non-loopback address.
  The page lists both (`published_containers` in the API), including the
  binding address and container port. It omits loopback-only ports such as
  those Pantalan's Apps use. If the Node's Docker can't be read, the page
  says so (`containers_error`) and still shows the Firewall rules.

### Block direct access to Docker-published ports

In a Node's **Security** tab, turn on **Block direct access to
Docker-published ports**. It is off by default, including after an Upgrade,
and works separately from the Firewall switch. **Active** means Pantalan
verified enforcement. **Unsupported** names a configuration it cannot cover;
**Failed** means it couldn't apply or verify protection. Do not rely on the
saved switch position to tell whether a port is blocked.

This supports rootful, systemd-managed Docker using the iptables backend
and NAT-mode bridge networks. It needs IPv4 and IPv6 `DOCKER-USER` chains,
cgroup v2, and the Linux nftables socket matcher. Docker's native nftables
backend, direct routing and custom firewall managers are not supported.

When protection is enabled, Docker checks that the default blocks are in
place before it starts. If that check fails, Docker waits for the problem
to be resolved rather than publishing ports without protection.

To allow one binding, choose **Allow direct access** next to it, review
the binding, then choose **Grant binding exception**. A **Published port
exception** applies only to that container instance, published address
and port, protocol, and container port. An unchanged restart keeps the
exception; a replacement container needs approval again. A Firewall rule
allowing the host port does not grant an exception.
If Docker's live-restore keeps the container running but loses its published
listener, Pantalan keeps the exception and applies it when the same container
publishes that binding again.

The API reads status as `docker_protection` in the Node's Firewall response.
`PUT /api/v1/nodes/{id}/firewall/docker-protection` accepts `{"enabled":true}`
or `{"enabled":false}`. To change one exception, send `allow` and an
`exception` containing `container_id` and the exact `binding` as listed in
`published_containers`.

When firewalld or an nftables ruleset of your own manages the Node's
firewall, the page names it and lists non-loopback Docker bindings, but won't
change the Firewall. Without the installer's root helper
([The Firewall's root helper](installation.md#the-firewalls-root-helper)),
as in the dev stack, it says the Firewall isn't available.

On an added Node the Node agent, which runs as root, reads and changes ufw
itself. Neither setting the Node up nor removing it changes its Firewall,
so it may be off or not installed until you turn it on. While its Node
agent isn't connected its page says the Node can't be reached, and the API
answers 503.

### Turning it on and off

The panel's switch turns the Firewall on and off, on any Node, after asking.

**Turning it on** lists what stays reachable first. Then, in this order,
Pantalan installs ufw if it is missing, opens each Required port no rule
opens (note `pantalan`), opens SSH to anyone (note `pantalan-ssh`), and
turns ufw on. If a step fails, ufw stays off, the rules made so far stay, and
the panel says why.

- SSH's ports are the ones sshd and `ssh.socket` listen on and the ones
  sshd's configuration names. **A rule of yours that already covers TCP SSH
  is left alone**, including a rule that allows your address on all ports.
  With no SSH server on the Node nothing is opened for one.
- Installing ufw can take some minutes: it waits up to 10 for whatever else
  uses apt, such as a Node refresh. You can leave the page, which shows that
  it is in progress when you come back. Until it has ended, other changes to
  that Node's Firewall are refused.
- It is refused, with the reason, where it could break the Node: with
  `MANAGE_BUILTINS=yes` in `/etc/default/ufw`, with `IPV6=no` there on a
  Node with a global IPv6 address, with Docker's nftables firewall backend, and
  where something other than ufw manages the firewall. Activation is also
  refused if an earlier rule blocks any of the traffic to a Required port.

**Turning it off** makes every port something listens on reachable. The rules
are kept, and apply again once it is back on. An Upgrade leaves it off.

In the API it is `PUT /api/v1/nodes/{id}/firewall` with `{"on": true}` or
`{"on": false}`. The request waits for the switch to finish and answers
204 on success. If the connection drops, work that began still finishes.
`GET` shows `turning_on` while activation is in progress and `turn_on_error`
if it failed. `cant_turn_on` explains a refusal based on the Node's
configuration, and `ssh_to_open` lists which SSH ports it would open.
The Dashboard reads again after a change and when the tab regains focus,
without polling. Neither switch direction makes a Notification.

## Installation Backup keys

An Installation Backup lets you recover after losing the Node Pantalan runs
on or move the installation to a replacement Node. It is not an Upgrade
rollback, a clone, or a backup of workload data. **Only one copy of the
installation may be active.** How much data you recover depends on the
copies you can retrieve and the workloads that survived. There is no
guaranteed recovery time or promise of zero data loss.

1. For S3 copies, set up a private [Backup destination](#database-backup-destination)
   first so the Recovery Kit can record its location. For manual copies
   stored elsewhere, record the off-Node location in your recovery notes.
2. In **Settings → System → Installation Backup keys**, choose **Generate
   Recovery Kit** and download it before leaving the page. Store it offline,
   apart from Pantalan and the Backup destination. The kit contains the
   one-time private Recovery Key, installation ID, trusted signing
   fingerprint, recipient fingerprint, and retrieval and recovery
   instructions. Pantalan keeps only the public encryption recipient, not
   the private Recovery Key.
3. Separately keep access to the storage provider: a provider account or
   read credentials, and any MFA or account recovery needed when the
   original Node is gone. Keep the Admin username and password separately
   too. Neither the provider nor Admin credentials are in the kit. Confirm
   safekeeping only after checking you have the kit and the private key for
   the current recipient fingerprint.

If you already manage an age X25519 key, supply only its public recipient:

```sh
sudo pantalan installation-backup-keys set-recipient '<age1-public-recipient>'
```

Save the output as the JSON Recovery Kit and keep it offline with your
existing private key. Use `sudo pantalan installation-backup-keys confirm <revision>`
with the revision from that output. `sudo pantalan installation-backup-keys status`
shows the active revision and fingerprints. To replace an external
recipient, pass the current revision after the new public recipient.

Use **Replace Recovery Kit** if the kit is lost or the key is exposed and
the installation still works. Confirm the new kit and take and verify a
fresh off-Node copy. Rotation affects only future copies; keep each old
kit and key for as long as you rely on copies with its recipient
fingerprint. If a Recovery Key was exposed, treat any copy that may have
been obtained with it as a credential exposure; changing the recipient
does not protect that copy. If the installation and the private key needed
for a copy are both lost, that copy is unrecoverable. The signing identity
is independent of the encryption recipient and of Dashboard TLS.

See [Respond to backup exposure](#respond-to-backup-exposure) if the kit,
a backup copy, or a Node may have been accessed without authorization.

### Create and verify an Installation Backup

In **Settings → System → Installation Backups**, choose **Create local copy**
and download it, or **Upload to S3**. Capture doesn't require stopping
Pantalan. Finish any manual configuration or identity changes before
capturing, and don't plan your cutover during an Upgrade. For a CLI local
copy, choose a new path in a private directory writable by `pantalan`,
the service user. The CLI will not overwrite a file at that path.

```sh
sudo install -d -m 0700 -o pantalan -g pantalan /var/lib/pantalan/installation-backups
sudo pantalan installation-backup create /var/lib/pantalan/installation-backups/node.pantalan-backup
# Or upload to the configured S3 destination:
sudo pantalan installation-backup create --s3
```

For installations with service settings outside `/etc/pantalan/pantalan.env`,
use `create --from-env` with the service's environment, including its Admin
Token. Do not pass secrets as command-line arguments.

The signed, encrypted artifact contains consistent SQLite state and
history, including Projects, App and Database definitions, and Node
registrations; portable service settings; and the Dashboard TLS identity,
Certificates, keys, and ACME account material held on the installation
Node, including its Origin CA material. This also carries Admin
credentials and the Admin Token, Node secrets, App secrets, Database
passwords, and GitHub, Cloudflare and S3 credentials. Protect the artifact
as sensitive data. It does **not** contain Volume files, Database contents,
local Database Backup files, Docker containers or images, caches, standalone
logs, host security settings, or Certificate keys held only by added Nodes.
Historical records do not make those files available.

**Retrieve the exact copy from off the Node.** If you created a local copy,
transfer it to independent storage; a file left on the installation Node
won't survive its loss. For S3, record the bucket, endpoint, signing region
and object key from **Installation Backup history** outside Pantalan. Use
the saved coordinates and your independent provider access, not credentials
you would have to recover from the artifact itself. Use the provider console
or a path-style S3 client as in [Retrieve a completed S3 Backup manually](#database-backup-destination).
Retrieve the kit independently and select the key by the copy's recipient
fingerprint. Do not trust a signing fingerprint supplied by the artifact,
its storage location, or the same party that handed you an untrusted copy.

Verify the retrieved copy on a trusted machine with the originating
Release, or a newer Release that supports the artifact and can migrate its
SQLite state. Use [verified Release files](installation.md#verify-a-release).
Use the downloaded Dashboard kit, or the saved JSON kit and private key
file for an external recipient:

```sh
pantalan installation-backup verify node.pantalan-backup pantalan-recovery.txt
pantalan installation-backup verify node.pantalan-backup recovery-kit.json age-key.txt
```

The verifier checks the signature against the kit's trusted signing
fingerprint and installation ID, authenticates decryption with the
matching Recovery Key, and checks completeness, format, SQLite integrity
and migration compatibility, settings, and identity and Certificate/key
consistency. Expired Certificates are reported separately and must be
reviewed during recovery. Verification does not install anything or
extract plaintext. If it fails, stop: check the kit, re-fetch the object
or choose another retained copy, and check Release compatibility. Do not
bypass verification. A successful verification does not test a recovery
or prove that any workload data is recoverable.

### Verify a downloaded copy in the Dashboard
This needs no command line:

1. In **Settings → System → Installation Backups**, choose **Create local
   copy**, then **Download this backup**. For an S3 copy, download the object
   from your provider's console.
2. In **Installation Backup verification**, choose that file and the
   `pantalan-recovery-….txt` Recovery Kit you saved, then **Verify backup**.
   Keep the page open while it uploads.

Pantalan runs the same full verification as the command line. A pass allows
Upgrades until 24 hours after the backup was created; then create and verify
a new one. Keep the downloaded copy and the kit off the Node.

This sends the kit's Recovery Key to the Node over HTTPS. Pantalan holds it in
memory for the check and does not store or log it. Because the Node checks its
own backup, a compromised Node could report a false pass. If that matters to
you, or you supplied your own public key, use an independent verifier as
described [below](#submit-a-verification-receipt). While one is registered,
this Dashboard check is refused.

### Submit a Verification receipt

A Verification receipt records successful full verification of one
retrieved off-Node copy. It is not an upload confirmation. It does not
prove the copy is still available, that restoration succeeds, or that
separate Database Backups and Volume Backups exist.

1. On a trusted machine **other than the installation Node**, create a
   dedicated Ed25519 verifier key, separate from the Recovery Key and
   the installation signing key. Keep the private file protected:

   ```sh
   umask 077
   openssl genpkey -algorithm ED25519 -out verifier-private.pem
   openssl pkey -in verifier-private.pem -pubout -out verifier-public.pem
   ```

2. In **Settings → System → Installation Backup verification**, register
   `verifier-public.pem`. The displayed fingerprint is the SHA-256 digest
   of the 32-byte Ed25519 public key. Compare it with the output of
   `openssl pkey -pubin -in verifier-public.pem -outform DER | tail -c 32 | openssl dgst -sha256`
   on the trusted machine. SSH administrators can instead transfer
   **only the public key** and run:

   ```sh
   sudo pantalan installation-backup set-verifier verifier-public.pem
   ```

3. Retrieve the exact manual or S3 copy from independent storage as
   described [above](#create-and-verify-an-installation-backup). On the
   trusted machine, run full verification with the private verifier key
   and the independent Recovery Kit. For an external recipient, append
   its `age-key.txt` as with ordinary verification.

   ```sh
   pantalan installation-backup verify --verifier-key verifier-private.pem \
     node.pantalan-backup pantalan-recovery.txt > receipt.json
   ```

   A failed verification writes no receipt. Do not copy the Recovery Kit,
   Recovery Key or verifier private key to Pantalan. Keep both machines'
   clocks accurate.

4. Import **only** `receipt.json` in **Installation Backup verification**,
   or copy the receipt to the installation Node and use SSH:

   ```sh
   sudo pantalan installation-backup import-receipt receipt.json
   sudo pantalan installation-backup receipt-status
   ```

   A receipt binds the artifact's SHA-256 digest, installation ID,
   originating Release, Recovery Kit recipient, signed capture time and
   verification time. Pantalan checks both times against its own clock:
   neither may be in the future, neither can be more than 24 hours old,
   and capture cannot be later than verification. Reverification or
   re-import cannot renew an old capture. Capture and verify a new backup
   if the current one is too old or predates the installed Release or
   current Recovery Kit.

To retire or replace a verifier, use **Revoke verifier** or register a
replacement public key in the same section. SSH administrators can use
`pantalan installation-backup revoke-verifier` or `set-verifier` again.
Revocation and replacement clear the imported receipt; they do not
rotate the Recovery Kit or change encrypted copies. Generate a new
verifier key if the old private key is lost or compromised. After recovery
from older installation state, review the restored verifier trust along
with restored credentials.

#### Automate verifier registration and receipt submission

Use the [OpenAPI contract](openapi-v1.json) for the HTTP request and
response formats. First, read `GET /api/v1/installation-backup-verification`
with the Admin Token. Use its `verifier_revision` as `previous_revision` in
`PUT /api/v1/installation-backup-verification/verifier`. For example, on an
installation with no previous verifier changes:

```json
{"previous_revision":0,"public_key":"-----BEGIN PUBLIC KEY-----\n<Ed25519 public key>\n-----END PUBLIC KEY-----\n"}
```

Send a single Ed25519 `PUBLIC KEY` PEM, not the installation signing key.
An explicitly empty `public_key` revokes trust; an omitted or null value
does not revoke it. An unchanged key with the current revision preserves
the existing receipt. A replacement or revocation clears it. The successful
response is `200` with the resulting status.

Use the same off-Node retrieval and verification procedure as above.
The verifier emits a version `1` receipt: a JSON `payload` and a standard
base64 Ed25519 `signature`. The payload includes the `sha256:` artifact
digest, installation ID, originating Release, Recovery Kit recipient
fingerprint, and the capture and verification timestamps. The signature
covers the ASCII prefix `pantalan:installation-backup-verification:v1`,
one NUL byte, and the compact payload JSON with UTC timestamps, serialized
in this order: `version`, `artifact_digest`, `installation_id`, `release`,
`recipient_fingerprint`, `captured_at`, `verified_at`. The signature is
not over the submitted JSON file's formatting.

Use the complete JSON emitted by `pantalan installation-backup verify --verifier-key`.
Do not edit its claims or send the Recovery Kit, Recovery Key or verifier
private key. Only the public key and signed receipt need to reach Pantalan.

Give the submission client access to that signed JSON only. With the Admin
Token and a trusted HTTPS connection, use:

```sh
curl --fail-with-body --request POST \
  --header "Authorization: Bearer $PANTALAN_ADMIN_TOKEN" \
  --header 'Content-Type: application/json' --data-binary @receipt.json \
  "$PANTALAN_URL/api/v1/installation-backup-verification"
```

A successful submission returns `200` with the status. `GET` reads status
without accepting new evidence. Status includes `valid` and `verifier_revision`,
plus `verifier_fingerprint` when a key is registered and `receipt` (claims
only, no signature) when a receipt is stored. Read `valid` rather than
assuming a stored `receipt` or `200` proves current verification. Pantalan
re-evaluates the receipt against current trust and time on every read.

When `valid` is `false`, `reason` is one of these values. `message` is
operator guidance, not a value to parse.

| `reason` | What it means |
| --- | --- |
| `verifier_not_registered` | There is no independent trusted verifier, and no copy was verified in the Dashboard. |
| `receipt_missing` | No receipt is stored. |
| `invalid_receipt` | The receipt uses an unsupported version or has malformed claims such as its digest or timestamps. |
| `untrusted_signature` | The signature does not verify with the current verifier. |
| `installation_mismatch` | The receipt is for a different installation. |
| `release_mismatch` | The receipt is for a different Release. |
| `recipient_mismatch` | The receipt does not match the current Recovery Kit recipient. |
| `capture_after_verification` | The capture time is later than the verification time. |
| `receipt_from_future` | At least one of the times is ahead of the installation Node's clock. |
| `receipt_expired` | At least one of the times is more than 24 hours old. |

An invalid receipt submission returns `400` with `field: "receipt"` and
does not replace the current receipt. An invalid verifier request returns
`400` with `field: "public_key"`. These errors have human-readable `error`
text, not the status `reason`. A stale verifier revision, or a concurrent
change to the verifier or Recovery Kit while setting trust or importing a
receipt, can return `409`. Read fresh status and confirm the current trust
and Recovery Kit before retrying. Do not retry by weakening verification.

### Restore on a clean Node

1. **Prepare the replacement and fence the original.** Keep the
   replacement's Dashboard reachable only by the Admin and intended Node
   agents during recovery. Retain the replacement host's SSH, Firewall
   and other host protections; provide only the required ports and
   provider access. For a drill use a disposable source, replacement and
   added Nodes, with independent storage, credentials, DNS and other
   provider endpoints. Never attach a drill to production agents,
   traffic or provider accounts.
2. **For a planned migration, set the cutover point before fencing.**
   Inventory the assigned Nodes, affected endpoints and expected
   revisions. Pause configuration changes, Deployments and writes as
   needed to capture the final installation state and independent,
   consistent data copies for workloads that will not survive. Record
   the data recovery point for each workload. Retrieve and verify the
   final Installation Backup off-Node. Fence the original by shutting
   it down or isolating it from traffic, agents and shared services.
   For disaster recovery, confirm the lost Node cannot return to service
   or regain access. Keep it fenced even after the replacement is live.
3. **Run the restore installer.** Use a clean [supported Node](installation.md#install)
   without Pantalan installation state. Download `install.sh` from the
   chosen Release and verify it before running it as root. The installer
   otherwise uses its own Release; pin a compatible Release that supports
   two-factor sign-in in Recovery Mode with `--version vX.Y.Z` if needed.

   ```sh
   sudo sh install.sh --restore node.pantalan-backup --recovery-kit pantalan-recovery.txt
   ```

   With an external recipient, pass `--recovery-kit recovery-kit.json
   --recovery-key age-key.txt` instead. Keep the inputs in a private
   location. Pass paths, not key values. The installer does not copy the
   Recovery Key into the installation; return it to offline custody
   after the restore. Use the direct Dashboard address and port from
   the restored service settings. The old Public IP override does not
   carry over. The installer does not create a temporary Admin or apply
   the original Node's SSH or Firewall settings.
4. **If interrupted, retry the same restore.** Fix the reported problem
   and rerun with the exact same artifact, kit, key if needed, and
   Release. Check `sudo systemctl status pantalan.service` and
   `sudo journalctl -u pantalan.service` if service startup failed.
   A restore interrupted before completion is retryable; partial state
   must not start normally. Do not remove the Recovery Mode marker or
   run a normal install to resume. Restore refuses an existing
   installation, including configuration or data retained by uninstall.
   There is no force option. If the restore already finished and
   Pantalan is in Recovery Mode, continue with the checklist rather
   than restoring over it.

### Review access, Nodes and endpoints

1. **Open the Recovery checklist.** Use the replacement Node's direct
   HTTPS Dashboard address (`https://<replacement-ip>:8443` by default),
   not the old Dashboard Domain. Before entering credentials, match
   the served Certificate to `sudo pantalan tls fingerprint` obtained
   over trusted SSH or console access to the replacement, following
   [Dashboard certificate](#dashboard-certificate). A changed IP may
   not be covered by the saved self-signed Certificate. A hostname
   warning is not a reason to ignore a fingerprint mismatch.
   Sign in with the Admin password from the time of capture. If the Dashboard
   requires enrollment, run `sudo pantalan admin enrollment-code` on the
   replacement Node and [enroll a new authenticator](#enrollment-from-the-node).
   Restored authenticators, Sign-in recovery codes, sessions and pending
   authorizations are discarded.
   The banner links to the checklist; progress persists across restarts.
   Recovery Mode does not replay unfinished work, replace surviving
   workloads, publish saved routes, or start global automation.
2. **Review and contain restored access.** Passwords, Tokens, keys and
   permissions revoked or changed after capture can reappear in the
   restored state. Compare restored access with current authorized
   access before marking it reviewed. Change a stale or exposed Admin
   password in **Account settings**. If the restored Admin Token is
   stale or exposed, [rotate it on the replacement Node](#rotate-the-admin-token)
   and update authorized API clients to use the new token and endpoint.
   Review the saved App secrets, Database passwords and Node
   registrations against the credentials actually in use. A newer
   surviving Database may still require its newer password. Never reset
   a survivor to match the backup merely to make adoption succeed.
   Use the [backup exposure checklist](#respond-to-backup-exposure) to
   track stale or exposed credentials through revocation and verification.
3. **Reconnect surviving added Nodes.** An agent can reconnect with its
   existing secret and Dashboard public key pin if both still match.
   On each surviving Node with a changed Dashboard address, update
   only `server=` in `/etc/pantalan/agent.conf` to the replacement's
   Dashboard host and port, then run `sudo systemctl restart pantalan-agent.service`
   on that Node. Keep `secret=` and `dashboard-key=` unchanged. Refresh
   inspection. A lost or mismatched Node secret or an intentionally
   rotated Dashboard key requires re-enrollment, not a bypass of the
   pin. Leave any unverified Node blocked and keep its registration and
   workloads in place. After activation, use **Re-enroll** on the
   disconnected Node in the recovery checklist. Verify the SSH host key
   fingerprint independently at the surviving Node's console (for example,
   `ssh-keygen -lf /etc/ssh/ssh_host_ecdsa_key.pub` for ECDSA). Use the
   negotiated host key, not the public key used to sign in.
   Supply that fingerprint, SSH credentials for the registered host and
   the replacement Dashboard's reachable `host:port`. This replaces agent
   trust and restarts the agent without reinstalling workloads. Restarting
   the agent interrupts proxy traffic until you review and publish routes.
   Refresh inspection and review the reconnected Node before adopting
   anything. Ordinary [Set up again](#setting-a-node-up-again) remains
   blocked. Do not remove a Node or relocate workloads to bypass review.
4. **Review connections at their providers.** Restored GitHub,
   Cloudflare and S3 credentials can be reused only if still trusted,
   authorized and valid at the provider. Revoke exposed access at the
   provider and replace it with current least-privilege access; review
   scopes, allowed IPs, endpoints and the Notification Webhook's
   receiver. Do not re-enable a revoked grant to satisfy the checklist.
   After activation, use **Settings → Cloudflare Connection → Replace token**
   to check and save a replacement for a restored Connection. Check the
   account, Zones and permissions before saving. This does not update DNS
   or SSL settings. Return to the checklist and review each Domain again.
   Other connection edits remain blocked until normal operation resumes.
   Keep affected resources held until safe to use. A GitHub Connection does not move its
   webhook URL for you: check whether its Dashboard Domain or IP,
   port, and TLS trust still work. If the URL changes, use **Send pushes
   here** after normal operation resumes; update hand-added hooks at
   the provider. See [Dashboard Domain](#dashboard-domain).
5. **Authorize only reviewed resources.** Select **Mark access reviewed**
   and **Acknowledge original Node is fenced** after doing those
   checks. Pantalan does not verify fencing for you. Confirm the
   replacement's reachable **Public IPv4**. If detection is wrong,
   set `PANTALAN_PUBLIC_IP` on the replacement and restart it in
   Recovery Mode before confirming. **Activate resolved resources**
   permits explicit recovery actions; it does not release unreviewed
   storage, move workloads, or authorize DNS updates. Review
   **Verified**, **Action required**, and **Acknowledged · still
   blocked** separately. An unavailable Node is not proof of data loss.

### Recover workload data before deployment and DNS cutover

Restore storage on each workload's assigned Node **before** starting
that workload with recovered data. Resolve Databases and other
dependencies before the Apps that use them. Do not restore an older
copy onto a working survivor; inspect its current data and identity
first. Keep writers and public traffic away from incomplete restores.
If a Node, workload or dataset cannot be verified, acknowledge it and
leave it blocked. Pantalan neither fails over nor takes over or cleans
up unrecognized containers and storage.

| Workload | What to verify and authorize |
|---|---|
| Surviving App | Check the running container matches the saved Deployment and its Volumes contain the intended data. Use **Adopt observed App**. If the workload differs from the saved identity, or saved and assigned Nodes differ, inspect both Nodes and leave it blocked until reconciled. A newer survivor is not permission to replace it. |
| Missing App without Volumes | **Authorize stateless Deployment**, then start a manual Deployment after activation. |
| Missing App with Volumes | Follow [Recover App Volumes](#recover-app-volumes). If you knowingly abandon missing data, **Review empty Volumes** authorizes only the listed missing Volume IDs for the next Deployment. It does not restore anything. |
| Surviving Database | Check the live data and credentials independently. Use **Adopt observed Database** only for the matching running container with the expected storage. |
| Missing persistent Database | Restore independently to compatible storage on the assigned App Node. Confirm the actual contents, engine compatibility and credentials, refresh inspection, then choose **Start with restored data** after activation and adopt the resulting running container. The action starts from the existing storage; it does not import a Backup. **Start with empty storage** is explicit consent to start without the missing data, not a step in restoring it. Do not deploy dependent Apps until their data and connectivity are verified. |
| Redis | There are no Pantalan Database Backups or S3 restores for Redis. With **Persistence** on, recover the compatible append-only data separately and use the persistent Database gate. With Persistence off, there is no saved data to restore; use **Recreate ephemeral Database** only if starting empty is acceptable, then verify and adopt it. |

### Recover App Volumes

A Volume Backup covers **all** Volumes of one App, together. It does not
include the App's code or image, Env vars, Deployment configuration,
or Database contents. Keep separate Installation Backups, source and
registry access, and Database Backups. A Volume Restore needs the original
installation identity and App and Volume IDs and paths; recreating an App
by name is not enough. A backup from a newer App revision can still match
the IDs, but only deploy a revision that understands the captured data.

1. **Prepare protection.** Configure an S3-compatible **Backup destination**
   over HTTPS with trusted TLS. Scope its credentials to the backup bucket
   and required prefix: upload and multipart operations for protection,
   read/metadata access for verification and restore, and deletion only
   where explicitly wanted. Keep independent retrieval access, preferably
   read-only, outside Pantalan. Set a bucket lifecycle that retains enough
   confirmed generations and current/noncurrent versions for your recovery
   window, and expires abandoned multipart uploads. Neither an entry in
   history nor a schedule proves the object still exists. Keep the endpoint,
   bucket, signing region, exact key and version ID (when supplied) off-Node.
2. **Keep the Recovery Kit separately.** Use the installation ID and trusted
   signing fingerprint from a kit obtained before the incident, not from the
   object. Keep the matching private Recovery Key independently of the
   installation, bucket and access credentials. Rotating the key affects
   future captures only: retain older keys until their copies expire and
   verify a fresh copy using the new key. A lost matching key cannot be
   recovered from the object or from Pantalan.
3. **Capture and verify.** In **App → Backups**, start a Volume Backup and
   consent to the stop, or opt in to the daily schedule for a maintenance
   window. Quiesce workers and stop writers Pantalan does not manage,
   including other containers, host processes and shared-storage clients.
   Pantalan stops the managed App gracefully, rejects a forced stop, and
   tries to resume the prior running state after local capture, before
   transfer/upload. This is only consistent if the App flushes and closes
   its data on shutdown. It is not a live snapshot, nor a coordinated
   transaction across Apps or Databases. Budget downtime for graceful
   shutdown, local capture and restart, not just archive size. Check the
   App resumed and the backup is **Protected**; an unprotected capture
   with staging can retry upload without another stop. If capture did not
   finish, verify the App's state and resolve the fault before recapturing.
4. **Fence before reassigning.** For accidental file loss, keep the same
   App Node if it is trustworthy. For Node loss, isolate the original from
   traffic, writes and shared services (shut down or fence at the provider).
   An offline agent is not a fence. Keep it isolated even if the agent later
   reconnects; Pantalan does not erase the old containers or Volumes. Pick
   a clean replacement App Node with no data under this App's Volume names.
   Allow space on the controller for the verified archive and on the target
   for the unpacked set, filesystem overhead and inodes. On the same Node,
   both the active and retained sets occupy space until you discard one.
5. **Preview, restore, then authorize.** If the installation was also lost,
   first restore the Installation Backup and activate reviewed resources
   in **Recovery Mode**, without authorizing the missing App or starting it
   empty. Restore dependencies first. In **App → Backups**, select a protected
   history item or **Restore from exact S3 object** when history is missing
   or predates the backup. Supply the Recovery Kit identity and matching
   Recovery Key; use one-operation S3 read credentials if needed. When
   moving to a replacement, select it and confirm the source fence separately.
   Preview verifies the complete matching set without stopping the App.
   Review the target, paths, capture time, revision and capacity, then type
   the App name and restore. The App remains stopped with no serving route.
   After an interruption, reconcile the recorded operation before retrying.
   If its added App Node is permanently lost, isolate it from traffic and
   writes, then use **Abandon restore on lost Node**. This does not delete
   remote files, unfence the Node, or authorize startup. Do not delete or
   rename Docker Volumes to force reconciliation.
6. **Verify before sending traffic.** Check actual contents, ownership and
   modes (including directories), links and compatibility with the chosen
   revision. Explicitly start or deploy the App with the selected data. In
   Recovery Mode, first **Review manual Deployment authorization** and
   **Authorize restored App data**, then separately **Deploy**. This also
   applies if the original container is still stopped on the same App Node.
   For an added App Node, review and publish its verified routes in the
   Recovery checklist before sending public traffic. Check logs,
   App-user reads and writes, dependencies and the intended HTTP response
   on the target while client traffic is still fenced. Check the old route
   cannot serve. Reassignment does not update DNS: separately review
   DNS/Certificates, make only the reviewed changes, then confirm clients
   resolve and reach the replacement. Leave unverified resources blocked.
7. **Keep rollback until verified.** A same-Node restore retains the
   pre-restore files, even if they contain newer writes. **Roll back Volumes**
   stops the App and selects that set without deleting writes to the
   displaced restored set. Start explicitly again after verification.
   **Select restored data again** reverses the selection. **Discard retained
   data** permanently removes the inactive set; confirm no required writes
   remain there. Resolve the retained set before another restore, even onto
   a replacement. A clean replacement has no prior set to roll back to:
   clear its completed record only after verification, and keep the original
   fence in place.

See [the reproducible drill](development.md#drill-app-volume-recovery) for
coverage and the acceptance evidence for [#582](https://github.com/jimcru21/pantalan/issues/582).

### Recover Database contents

**PostgreSQL and MariaDB:** Installation Backup history is not a copy of
the Database contents. Local Backup files on a lost Node do not come back.
On a fresh installation outside Recovery Mode, use
[Restore a Database Backup from S3](#restore-a-database-backup-from-s3);
you do not need the old Backup record or destination settings.

During [installation recovery for #581](https://github.com/jimcru21/pantalan/issues/581),
Dashboard Database restores remain blocked in Recovery Mode. Retrieve the
separately kept dump and restore it with the engine's tools to compatible,
isolated Database storage. Validate the data before choosing **Start with
restored data**. Preserve a verified copy of any populated target before
replacement; do not import over surviving data as part of checklist recovery.

**Redis:** Pantalan does not take Redis Database Backups or restore Redis
from S3. With **Persistence** on, recover compatible append-only files
separately and verify them before adopting the Database. With **Persistence**
off, there is no saved data to restore; a recreated Database starts empty.

### Review DNS, Certificates and completion

1. On a surviving added App Node, **Review route publication** only
   after verifying every App on that Node and reviewing unrecognized
   workloads and storage. **Publish verified routes** replaces that
   Node's entire route table; until then its existing routes are left
   alone. A surviving App on an added Node keeps serving; it cannot
   be replaced by a Deployment in Recovery Mode.
2. After activation and verification of the serving App and Node, use
   **Review DNS and Certificate** for each Domain, including the
   Dashboard Domain. Check the target Public IPv4 for its serving Node
   and the current records. Approve matching DNS without a change, or
   explicitly approve the exact proposed managed A-record change.
   Pantalan refuses a stale review or conflicting records. Fix manual
   DNS and conflicts at the provider, wait for the intended address
   to resolve, and refresh the review. Don't point production DNS at a
   drill.
3. After DNS is reconciled, choose **Use existing Certificate** if it
   is valid or **Reissue Certificate** if missing or expired. Issuance
   must succeed before the Domain can use it. Certificate keys stay
   on their owning Node; keys on a lost added Node cannot be recovered
   from the Installation Backup. If a key has been exposed, do not
   approve it for use; revoke or replace it with the issuer. If you
   rotate the separate Dashboard listener key, agents pinned to the
   old key need re-enrollment. Verify TLS at the final client endpoint,
   including any Cloudflare origin or Dashboard Domain involved.
4. **Check completion.** Acknowledge remaining discrepancies only if
   you intend to leave those resources blocked. With partial completion,
   resolved resources can serve, and daily Database Backups can resume
   only for adopted Databases whose observed identities still match.
   Unresolved resources stay blocked across restarts and global
   automation stays suspended. Later, reconnect Nodes, recover data or
   correct DNS, refresh inspection and resolve each hold. Check
   completion again. After full completion run
   `sudo systemctl restart pantalan.service` on the replacement to
   resume normal operation.
5. **Verify service after the restart.** Check Dashboard sign-in,
   `/healthz`, authorized API access, Node connectivity and workload
   placement. Query representative Database data and check Apps
   can read their expected Volume files. Run an authorized manual
   Deployment and verify its actual HTTP response at the intended
   hostname, not just its Deployment status. Recheck the response
   and data after restart. Confirm the production DNS and Certificates,
   authorized GitHub delivery and Notification Webhook, then take a
   fresh off-Node Installation Backup and verify retrieval. Do not
   assume a saved schedule, provider credential or backup record proves
   that future uploads will work.

For API operation, `GET /api/v1/recovery` reads the checklist and
`POST /api/v1/recovery/actions` accepts `action` and, where needed, a
resource `id`. The access and activation actions are `review-access`,
`fence-original`, `confirm-public-ip` (with `public_ip`), `activate`, and
`complete`. Use `acknowledge-node`, `acknowledge-app`,
`acknowledge-database` or `acknowledge-domain` to hold a discrepancy.
Workload actions are `adopt-app` and `adopt-database` (with the observed
container ID as `token`), `deploy-stateless`, `restore-app-data`,
`accept-empty-volumes` (with the sorted comma-separated missing Volume IDs
as `token`), `restore-database-data`, `accept-empty-database`, and
`recreate-ephemeral`. For an added App Node use `publish-node-routes`.
For Domains use `GET /api/v1/recovery/domains/{hostname}` and pass the exact
review `token` to `apply-dns`; then use `use-certificate` or
`reissue-certificate` where required. The same storage and consent gates
apply as in the Dashboard.

### Schedule off-Node protection

Confirm safekeeping for the current kit and configure the **Backup
destination**, then enable **Daily Installation Backup to S3** in **Installation Backups**.
Local copies are manual only. The S3 schedule is independent of Database
Backup schedules. An attempt is due at 02:00 UTC; at startup or after
enabling the schedule, Pantalan catches up the latest due daily slot.

Review the schedule state, including **On, but blocked**, and the latest
scheduled attempt. Fix any reported prerequisite or upload error.
Pantalan warns if there has been no successful scheduled upload in the
last 24 hours, even if a manual copy was recently uploaded. Failed
scheduled attempts notify the Admin and the configured Notification
Webhook. Check the **Last successful off-Node copy** for its age,
Release and recipient fingerprint. A failed upload or local download
does not count as a recorded off-Node copy. A recorded upload does not
prove the object still exists or that you can retrieve it with the
matching kit.

Delete Dashboard local copies explicitly when no longer needed; manage
CLI local files yourself. Use the bucket lifecycle to retain enough remote
copies under `installation-backups/`, independently of Database Backup
retention. Pantalan does not delete remote copies. Regularly retrieve and
verify a copy with your independently held provider access and key, and
rehearse a clean-Node recovery in isolation before relying on it.

## Database Backup destination

By default, Pantalan keeps Database Backups on the Node where it is
installed. In **Settings → Backup destination**, set up one S3-compatible
destination for new manual, scheduled, and before-restore Backups. Removing
the destination switches new Backups back to local storage. Neither change
moves existing Backups; completed local Backups still support Dashboard
download and restore.

1. Create a private bucket. Give Pantalan its own credentials, scoped to
   upload objects and abort multipart uploads in that bucket. Use separate
   read credentials for retrieval if your provider supports that split.
2. Choose a provider and enter the bucket name, HTTPS endpoint (without the
   bucket name or a path), signing region, and both keys.
   - **UpCloud Object Storage:** copy the S3 endpoint from the instance's
     Overview. Use `us-east-1` if no signing region is specified.
     See [UpCloud's S3 client guide](https://upcloud.com/docs/guides/connecting-to-an-object-storage-instance).
   - **Hetzner Object Storage:** use the bucket's location code as the signing
     region and use its matching endpoint, e.g. `fsn1` and
     `https://fsn1.your-objectstorage.com`.
     See [Hetzner's S3 client guide](https://docs.hetzner.com/storage/object-storage/getting-started/using-s3-api-tools/).
   - **Custom:** use your provider's HTTPS endpoint and signing region. The
     endpoint must accept path-style S3 requests and have a TLS certificate
     trusted by the Node.
3. Take a manual Backup and confirm you can retrieve it before relying on
   scheduled Backups. Saving the settings does not test the credentials.

An S3 Backup needs enough free disk space on the Node where Pantalan is
installed for the full staged file, even when the Database runs on an added
App Node. Pantalan validates the file before uploading and removes it only
after a confirmed upload. If the upload is not confirmed, the failed Backup
row shows the local file's path when a validated file is recoverable. Copy it
from the Node before choosing **Discard file** to delete it and its record.
If cleanup fails after a successful upload, the Backup still shows as
done, with a separate warning and the leftover file's path.

**Retrieve a completed S3 Backup manually.** Use the bucket and object key on
its Backup row and download that exact object in the provider console. With
the AWS CLI, configure a profile with read access and path-style addressing,
then use:

```sh
aws --profile backup-read --endpoint-url "$ENDPOINT" --region "$REGION" \
  s3 cp "s3://$BUCKET/$OBJECT_KEY" ./
```

Use the original endpoint and signing region shown on the Backup row, not
the current settings if they changed. Older S3 Backups show only the bucket
and object key; look up the original endpoint and region with your provider.
PostgreSQL Backups are custom format (`.dump`, readable with
`pg_restore --list`); MariaDB Backups are gzipped SQL (`.sql.gz`, check
with `gzip -t`). Use the provider console or an S3 client to download an
object for manual recovery; use the Dashboard workflow below to restore
it to a Database managed by Pantalan.

Set bucket lifecycle rules to expire old S3 objects and, where supported,
abort incomplete multipart uploads. Configure encryption on the bucket if
needed. Deleting a Backup record does not delete the object. Pantalan's
scheduled retention count only controls local Backups.

In the API, use `GET`, `PUT`, or `DELETE /api/v1/backup-destination`.
`PUT` takes `provider` (`upcloud`, `hetzner`, or `custom`), `endpoint`,
`bucket`, `region`, `access_key`, and `secret_key`. Responses contain the
destination metadata (or `null`), never the keys.

### Restore a Database Backup from S3

1. Create and start a PostgreSQL or MariaDB Database on the intended App
   Node, on either the surviving installation or a fresh one. Use the
   source engine and version. For MariaDB, the target's **Database name**
   must match the one in the dump, not just the Dashboard display name.
   SQL objects that refer to separately
   created roles, definers, or extensions may need those prerequisites
   on the target; a Database Backup does not recreate users. PostgreSQL
   objects are restored under the target Database user without the
   source's ownership or grants.
2. Get the exact HTTPS endpoint, signing region, bucket, and object key
   from the original Backup row, your backup inventory, or the provider.
   If you need a specific object version, also get its version ID.
   Use one-operation credentials with `s3:GetObject` on that object
   (`s3:GetObjectVersion` when selecting a version), plus any decrypt
   permission your provider requires. You do not need the original
   upload credentials or a saved Backup destination. Only restore
   Pantalan-produced dumps you trust: restoring a dump executes SQL.
3. Open the Database's **Backups** tab, choose **Restore from S3**, enter
   the object details and read credentials, and confirm the target name.
   Pantalan downloads the complete object to its Node and stages it
   temporarily, so leave enough disk space there. It validates the dump
   (MariaDB also needs temporary space on its App Node for a trial import)
   and takes a **Before restore** Backup using the current destination
   before replacing data. If that Backup fails, the replacement does
   not start. If MariaDB fails during the final import, use the safety
   Backup to recover the prior data.
4. Wait for **Restoring** to clear and check for a restore error. Connect
   to the target using its current connection details and query a known
   table, for example `SELECT COUNT(*) FROM orders;`. Compare records
   with what you expect from the Backup before reconnecting Apps.

If Pantalan loses contact with the App Node during replacement, do not
retry or delete the **Before restore** Backup. Pantalan blocks conflicting
operations until it can confirm what happened. Reconnect the App Node.
For MariaDB, a successful client exit after a disconnect does not prove
the whole dump arrived.
If the outcome still cannot be confirmed, pause Apps that write to the
Database and restart its Docker container on that App Node. Once Pantalan
confirms the old container process has ended, inspect the Database and
restore the **Before restore** Backup if needed.

If PostgreSQL reports that it replaced the data but could not remove the
previous database, verify the restored data first. The warning names the
old database to remove with PostgreSQL tools when you no longer need it.

This workflow restores Database contents, not a Pantalan installation.
See [Recover Database contents](#recover-database-contents) for the
Recovery Mode procedure and the separate Redis recovery path.

 ## Respond to backup exposure

 Use this checklist when a backup, Recovery Key or Node may have been
 accessed without authorization. Contain access first, then replace only
 the credentials the affected material could expose or restore.

 ### Contain and identify affected copies

 1. **Stop further access.** From a trusted machine, remove public links and
    unintended bucket grants, disable suspected storage credentials and deny
    downloads from affected paths. Pause uploads to an untrusted destination.
    For a compromised Node, fence it at the provider or network: isolate
    traffic, agent connections and access to shared services and storage.
    Treat credentials usable from that Node as exposed, even if no backup
    download appears in the logs. Don't rotate secrets on a Node you don't trust.
 2. **Preserve evidence and establish scope.** Record the exposure window,
    capture times, object keys and versions, recipient fingerprints, who
    could access them and available provider and Node audit logs. Include
    staging files, downloads, replicas and noncurrent versions. Preserve
    needed evidence privately; don't paste secrets or copies into tickets.
    Check contents against the capture date and prior credential inventory,
    not just today's configuration.

 | Copy | What to investigate |
 |---|---|
 | [Installation Backup](#create-and-verify-an-installation-backup) | Signed and encrypted. If decrypted, assume exposure of the saved SQLite state, portable settings and identity files: Admin password hash, Admin Token, Node credentials, installation signing key, local TLS and ACME/Origin CA material, workload credentials and configured provider secrets. It does not contain workload data or private keys held only on added Nodes. |
 | [Local recovery point](installation.md#rolling-back) | Root-only, not Recovery Key-encrypted. Includes the saved Release, settings, SQLite state and identity. Review the same credential classes as for a decrypted Installation Backup, using what this point actually captured. It does not include workload data or the separate authenticator encryption key. |
 | SQLite migration snapshot | An unencrypted `pantalan.db.bak-*` copy of the pre-migration database. Check stored Admin, Node, workload and provider material and the signing key if present at capture. This file alone does not include the Admin Token from service settings, TLS key files or the separate authenticator encryption key. It is not a full restore input. |
 | [Database Backup](#database-backup-destination) | A PostgreSQL or MariaDB dump, not encrypted by Pantalan. Check the affected Database's rows and SQL for private data, password hashes, tokens or embedded credentials. Do not assume it contains Pantalan settings or Database login passwords. |
 | [Volume Backup](#recover-app-volumes) | Signed and encrypted. If decrypted, check the affected App's captured files for credentials, keys, session stores and private data written there. It does not capture App Env vars or installation settings separately. |

 3. **Decide which exposure applies.**
    - **Only an encrypted artifact was disclosed:** restrict access, check
      for replacement or deletion, and verify an independently trusted copy.
      With the matching Recovery Key still private and no plaintext access,
      disclosure alone is not evidence that the embedded credentials leaked.
     - **A Recovery Key was exposed:** use the kit's recipient fingerprint to
       identify matching Installation Backups and Volume Backups. Treat any
       matching copy that could also have been obtained as decrypted. Replace
       and confirm the recipient using [Installation Backup keys](#installation-backup-keys).
      The old private key still decrypts copies made to the old public key.
      Rotating the recipient, expiring an object or deleting a record cannot
      revoke copies someone already has.
    - **Plaintext was exposed:** rotate or revoke the affected live
      credentials, including any reused elsewhere. Treat leaked data as
      disclosed even if no credentials were in it; rotation cannot recall it.
    - **A Node was compromised:** recover on a trusted Node. Inspect what
      the compromised Node could read or control, including live data,
      service settings, files, running workloads, SSH access and credentials
      used there. An added Node is not automatically equivalent to the
      installation Node. A disconnected agent is not proof of fencing.

 ### Revoke and replace affected credentials

 | If material was exposed or revived by restore | Action |
 |---|---|
 | Admin password or Dashboard sessions | Use [Password reset](#lost-password-or-authenticator) on a trusted installation Node. `sudo pantalan admin reset-password` issues a new password and revokes all Dashboard sessions; a Password change leaves the current session active. |
 | Authenticator, its encryption key with enrollment data, or Sign-in recovery codes | Follow the [`reset-mfa` procedure](#lost-password-or-authenticator) on the trusted installation Node to retire the exposed key and revoke the factor, codes and sessions. If both factors are at risk, reset the password first. Enroll again to create a fresh key. Don't reuse codes from the incident. |
 | Admin Token | [Rotate the Admin Token](#rotate-the-admin-token) with `sudo pantalan admin rotate-token` and update each authorized API client, including CI and receipt submission. This does not revoke Dashboard sessions or webhook secrets. |
 | Node agent secrets or Node SSH credentials | Keep untrusted Nodes fenced. For a trusted added Node use [Set up again](#setting-a-node-up-again), or **Re-enroll** during [recovery](#review-access-nodes-and-endpoints) after activation, to replace agent credentials without removing the Node. Revoke exposed SSH keys from `authorized_keys` or at the provider and independently verify the host key before re-enrolling. Rebuild compromised Nodes before trusting them. |
 | Dashboard listener key, Domain or Dashboard Domain Certificate keys, ACME or Origin CA material | Follow [Dashboard certificate](#dashboard-certificate) to regenerate the listener key, restart, verify the new fingerprint and re-enroll agents pinned to the old key. For other Certificates, revoke exposed certificates with the issuing provider and reissue with fresh keys on the owning Node before serving traffic. Replace exposed ACME account keys or accounts with the issuer, and replace exposed Cloudflare Origin CA credentials at Cloudflare. See [review DNS and Certificates](#review-dns-certificates-and-completion). |
 | Installation signing key or independent verifier key | A stolen signing key can sign substitute artifacts; it does not decrypt older copies. Stop accepting new artifacts on the old fingerprint alone. For old recovery material, use only exact copies independently trusted before exposure. **Replace Recovery Kit** changes the recipient, not the signer. There is no in-place installation signing-key rotation command; a restore preserves that identity. To retire it, plan a migration to a fresh installation with a new signing identity, not a restore of the old identity. Establish trust in its new fingerprint independently. For a compromised receipt verifier, [revoke and replace the verifier](#submit-a-verification-receipt) and verify again from a trusted machine. |
 | App secrets, user sessions or Database credentials | Revoke or rotate at the issuing service or Database engine, and invalidate affected App or Database sessions separately as needed. For a running Pantalan Database, **Connection → Change password** changes its application user's password, not separate engine users or MariaDB's root password. For those, use an engine-specific recovery procedure that keeps Pantalan's stored configuration consistent, or migrate to a clean Database with fresh credentials. Update dependent Apps' Env vars or Connection URLs and deploy them again. |
 | Registry or GitHub credentials | Revoke registry tokens or passwords at the registry, update each affected App's Image credentials and verify an authorized pull. For a GitHub Connection, revoke exposed GitHub App keys and grants at GitHub. Replace a compromised Connection through **GitHub Connections** and remove the old GitHub App at GitHub when retiring it; removing it in Pantalan alone does not remove it at GitHub. Limit repository access and check pushes reach the approved endpoint. |
 | Incoming or outgoing webhooks | For GitHub Connection hooks, retire the compromised GitHub App and replace the Connection as above. For hand-added hooks, set a new signing secret at GitHub and replace the existing `PANTALAN_WEBHOOK_SECRET` in service settings, then restart Pantalan; see [Push to deploy](../README.md#-push-to-deploy). Revoke an exposed Notification Webhook URL or token at the receiver and save a replacement in Pantalan. |
 | Cloudflare or backup storage access | Revoke exposed tokens or keys at the provider. Use **Cloudflare Connection → Replace token** to save a token limited to the required Zones and permissions, then review changed DNS and TLS settings. Update [Backup destination](#database-backup-destination) with new scoped credentials, and separately rotate any exposed read credentials or provider account access. Check bucket policies, object versions and provider audit logs. |

 ### Verify containment and establish a new recovery point

 1. **Recover without relying on the Dashboard.** Use the [Admin CLI
    procedures](#lost-password-or-authenticator) over trusted SSH or
    console. If the service or Node is lost, use [offline Local
    recovery](installation.md#rolling-back) on a trustworthy installation
    Node, or [restore on a clean Node](#restore-on-a-clean-node) with the
    original fenced. Restore requires fresh authenticator enrollment;
    old Dashboard sessions and Sign-in recovery codes do not come back.
    Before marking access reviewed, compare saved credentials, provider
    grants, Node trust and client settings against current authorization.
    Replace credentials that are stale or exposed. Keep affected resources
    blocked until safe; don't weaken a surviving workload or re-enable
    a revoked provider grant to match the copy.
 2. **Check denial and success.** From a trusted client, verify old
    Dashboard sessions and credentials are refused and fresh two-factor
    sign-in works. Check the old Admin Token returns `401` on a read-only
    API request and updated automation succeeds. Check rejected old
    grants or keys at each affected provider and engine, authorized Node
    connections and new TLS fingerprints. Exercise an authorized
    Deployment and the affected webhook and backup paths. Record results
    without secret values.
 3. **Retrieve and verify a fresh off-Node copy.** After rotation, [create,
    retrieve and verify a new Installation Backup](#create-and-verify-an-installation-backup)
    from independent storage with the trusted kit. Capture replacement
    Database Backups and Volume Backups as needed, and check exact-object
    retrieval and isolated restore or preview with the appropriate tools
    and keys. Resume schedules only after checking their destinations and
    access. Don't discard your last independently verified recovery copy
    while containment or replacement is still in progress.

 ### Keep retained copies private and retrievable

 Keep the installed directories and local files at their existing restricted
 ownership and modes. Local recovery points in `/var/lib/pantalan-recovery`
 are root-only; SQLite snapshots use `0600`. Treat Database dumps and S3
 staging as plaintext. For private downloads, exports and recovery inputs,
 use `0700` directories and `0600` files (`umask 077` when creating them).
 Do not make the service's data or settings world-readable to retrieve a copy.

 Keep storage private and scope write and multipart access to the required
 bucket and prefixes. Use separate read-only retrieval access where supported,
 scoped to the required objects and versions, and grant deletion separately.
 Keep the Recovery Kit and Recovery Key offline, separate from the backup
 destination, Pantalan and provider credentials. Keep a separate off-Node
 inventory of the endpoint, region, bucket, exact object key and version,
 plus a way to regain provider access without the original Node. Rehearse
 retrieval with that access and kit before relying on them.

 Set [remote lifecycle rules](#schedule-off-node-protection) to retain
 enough verified generations and handle noncurrent versions and abandoned
 uploads. Set retention by copy type; Pantalan's scheduled Database Backup
 retention count applies only to local copies. Removing history does not
 delete an object. Remove unneeded manual local copies explicitly after
 preserving required evidence and verified recovery copies.
 Keep matching kits for retained encrypted generations under restricted
 custody; deletion or expiry does not undo a disclosure.

## Secrets on the Node

`$PANTALAN_DATA_DIR/pantalan.db` holds secrets in plain text: every App's env
vars, each Database's passwords (MariaDB's root one too), each GitHub
Connection's private key and webhook secret, and the S3 Backup destination's
credentials. The `pantalan.db.bak-*` copies taken before each schema upgrade
hold the same secrets. `$PANTALAN_DATA_DIR/backups` holds local Backups and
S3 staging files, also unencrypted. Protect these files and any copies as
you would the secrets themselves. The API and Dashboard never show a
Connection's private key or webhook secret or saved S3 credentials.

## Databases' admin tools

"Open pgAdmin" and "Open phpMyAdmin" reach each Project's tool through
the second port, `PANTALAN_ADMIN_TOOLS_ADDR`, which lets in only a
signed-in Dashboard session. A tool stops after 30 minutes without a
request, and a WebSocket open to it (pgAdmin's query tool) closes within
a minute of signing out.

phpMyAdmin takes uploads, such as a dump to import, up to the Project's
Upload limit: 512 MB until you change it, from 2 to 10240 MB
(`upload_limit_mb` in `PUT /api/v1/projects/{id}`). Saving a new limit
closes the Project's phpMyAdmin if it is open, interrupting an import in
progress; the next Open uses the new limit. phpMyAdmin budgets 20 minutes
per import request. If it pauses the import, use its resume link and
select the same file. Existing phpMyAdmin containers keep their previous
timeout until recreated; stop and remove only the Project's phpMyAdmin
container after any active import finishes, then open it again.

Behind that port, Pantalan reaches each tool on a port Docker publishes
on the Node's loopback (`127.0.0.1`), as it reaches Apps. The tools ask
for no password, as they log in to every Database of the Project
themselves, so **any user or process on the Node itself can reach a
running tool, and through it the Project's Databases, without the
Dashboard's session.** Nothing outside the Node can. On a Node shared
with people who shouldn't see the Databases, stop the tools you opened
when you're done (`docker stop pantalan-pgadmin-<project-id>`) or don't
use them. This is a known limit; closing it needs a channel only the
Pantalan service can open, such as a Unix socket.

## Configuration

The service reads `PANTALAN_*` environment variables. An installed Node
keeps them in `/etc/pantalan/pantalan.env`; after editing it, run
`sudo systemctl restart pantalan`.

| Variable | Default | |
|---|---|---|
| `PANTALAN_ADMIN_TOKEN` | *(required)* | Bearer token for `/api` |
| `PANTALAN_DASHBOARD_ADDR` | `:8443` | HTTPS: Dashboard, API, webhooks, `/healthz` |
| `PANTALAN_ADMIN_TOOLS_ADDR` | `:8444` | HTTPS: the Databases' admin tools (pgAdmin, phpMyAdmin), on their own origin so a tool can't act on the Dashboard. Only the signed-in Admin's Dashboard session gets in (the Admin Token is refused). If it can't be bound, Pantalan logs it and the tools stay off |
| `PANTALAN_PROXY_ADDR` | `:80` | Public app traffic |
| `PANTALAN_PROXY_TLS_ADDR` | `:443` | Public app traffic over HTTPS (TLS 1.2 or later), for Domains with a Certificate, and the Dashboard Domain. If it can't be bound, Pantalan logs it and serves HTTP only |
| `PANTALAN_DATA_DIR` | `/var/lib/pantalan` | The database (`pantalan.db`), build checkouts, logs, `tls/`, the Domains' Certificates in `certs/` |
| `PANTALAN_WEBHOOK_SECRET` | *(empty: hand-added webhooks off)* | HMAC secret of webhooks added to repos by hand. Pushes from a GitHub Connection's App are checked against that Connection's own secret, so a Node that only deploys through Connections leaves this empty |
| `PANTALAN_WORKERS` | `2` | Concurrent deployments |
| `PANTALAN_PUBLIC_IP` | *(empty)* | The Node's Public IP, an IPv4 address, for test domains and the DNS hint. Without it, the first public IPv4 on the Node's interfaces, else the answer of `https://api.ipify.org`. Set it behind NAT, a load balancer or with several public IPs |
| `PANTALAN_FIREWALL` | `ufw` | Installer only, ignored by the service: `off` leaves the firewall alone (see [Firewall](installation.md#firewall)). Turning the Firewall on from the Dashboard sets it to `ufw` |
