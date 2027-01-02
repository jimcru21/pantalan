# Installation

Everything about putting Pantalan on a server and keeping it there: what
the installer does, its flags, the firewall, upgrades, rollbacks,
uninstalling and verifying a release. For the short version, see the
[Quick start](../README.md#-quick-start).

## Install

On a fresh Debian 12, Debian 13, Ubuntu 24.04 LTS or Ubuntu 26.04 LTS
amd64 server, as a user who can `sudo`, download the installer, then run it:

```sh
curl -fL --max-time 120 -o install.sh https://github.com/jimcru21/pantalan/releases/latest/download/install.sh
sudo sh install.sh
```

Pantalan v1 is amd64 only. On arm64, stay on v0.22.0 and use its
[pinned installer](https://github.com/jimcru21/pantalan/releases/download/v0.22.0/install.sh)
and [matching checksums](https://github.com/jimcru21/pantalan/releases/download/v0.22.0/SHA256SUMS).
The v1 installer declines an install, Upgrade, or restore on arm64 before changing the installation.

Downloading first is the safer way to run it:

- **A failed download doesn't hang silently.** You see the progress and any
  error. If GitHub's download servers accept the connection and then send
  nothing, `--max-time` stops the download instead of waiting forever.
- **You can read or check it before it runs as root.** To check it against
  the release's checksums:

  ```sh
  curl -fL --max-time 120 -O https://github.com/jimcru21/pantalan/releases/latest/download/SHA256SUMS
  sha256sum -c --ignore-missing SHA256SUMS
  ```

The installer's own downloads (the binary and `SHA256SUMS`) give up after
four tries on a server that stops sending, rather than hanging.

Flags go after `install.sh`, for example for cloud-init or CI, where there's
no terminal to ask on:

```sh
sudo sh install.sh --admin-user alice --dashboard-port 8443
```

The one-line form `curl -fsSL <url> | sudo sh -s -- [flags]` also works.

| Flag | |
|---|---|
| `--admin-user NAME` | The Admin's username. Asked for on the terminal when missing; with no terminal, the install stops and names the flag. When an Admin already exists it is kept, and a differing `--admin-user` is ignored with a warning saying so. |
| `--dashboard-port N` | The Dashboard's HTTPS port, default `8443`. Ports below 1024 (80 and 443 among them), the ports SSH listens on, the app proxy's port (`PANTALAN_PROXY_ADDR` in the env file, `80` when unset) and the admin tools' port (`PANTALAN_ADMIN_TOOLS_ADDR`, `8444` when unset) are refused. When the default is taken and the flag wasn't given, the installer names what holds it and asks on the terminal, suggesting the next free port; with no terminal, it stops and names the flag. It never picks a port by itself. |
| `--version vX.Y.Z` | Install that release instead of the one the script came with. |
| `--no-firewall` | Leave the firewall entirely alone, on this run and every re-run (stored as `PANTALAN_FIREWALL=off`). |

Once installed, the env file holds the settings: a re-run reads the
Dashboard port and firewall mode from it, and a flag that disagrees with it
stops the run before changing anything. To change one, edit
`/etc/pantalan/pantalan.env`, then `sudo systemctl restart pantalan`. For
the Dashboard port, run the installer again (without the flag) instead of
restarting, so its firewall rule moves too.

Running the command is the consent: there's no "continue?" prompt. The
installer first checks this Node without changing anything (root, the
distro and architecture, systemd, Docker, and that the app proxy's port
(80, unless `PANTALAN_PROXY_ADDR` in the env file moves it), 443 and the
Dashboard port are free), then downloads the release binary and verifies it
against the release's `SHA256SUMS`, and checks the Admin username with it.
Only then does it change the Node:

- installs `git` and `ca-certificates`, and Docker CE from Docker's apt
  repository when no Docker is installed (with `"live-restore": true`, so
  app containers survive Docker upgrades). An existing Docker CE 28 or newer
  is used as it is and never upgraded; any other Docker (`docker.io`,
  `podman-docker`, snap, Docker CE older than 28) stops the install, and
  nothing is removed.
- creates the `pantalan` system user (no login shell, in the `docker`
  group) and these files:

  | Path | Owner, mode | |
  |---|---|---|
  | `/usr/local/bin/pantalan` | root, `0755` | the binary, replaced atomically |
  | `/etc/pantalan/pantalan.env` | root:pantalan, `0640` | settings, including a generated Admin Token |
  | `/etc/pantalan/installed` | root, `0644` | written when the install finishes, so later runs know to leave the [firewall](#firewall) as you set it |
  | `/var/lib/pantalan/` | pantalan, `0750` | the database, `tls/`, `builds/` |
  | `/var/lib/pantalan/admin-mfa.key` | pantalan, `0600` | separate authenticator encryption key, created during first CLI-authorized enrollment; not included in Installation Backups or Local recovery points |
  | `/etc/systemd/system/pantalan.service` | root, `0644` | owned by the installer and rewritten on every run: put your changes in `pantalan.service.d/` |
  | `/var/log/pantalan-install.log` | root, `0600` | the install's full output, minus the Admin password |

- creates the Admin with a generated password, starts the service and waits
  for it to answer on HTTPS (printing the service's last 50 log lines if it
  doesn't).
- last, on the first install, configures ufw so only SSH, 80, 443 and the
  Dashboard's two ports (its own and the admin tools',
  `PANTALAN_ADMIN_TOOLS_ADDR`, 8444 by default) are reachable (see
  [Firewall](#firewall)).

It ends with a summary: the version, the Dashboard URL, the certificate
fingerprint to compare with your browser's warning, the Admin and the
one-time Admin password, where the Admin Token is, how to recover a lost
password, and what happened to the firewall. The Admin Token is never
printed. The password is shown only on the terminal and kept out of the
install log, but an install with no terminal (cloud-init, CI) leaves it in
that tool's own log: run `sudo pantalan admin reset-password` afterwards if
that matters.

On a fresh install, sign in with the Admin username and password. To add
an authenticator, [turn on two-factor sign-in](administration.md#first-enrollment)
in **Settings → Account**. Upgrades keep working authenticators. An Upgrade
from a release that did not support authenticators ends its older sessions;
sign in again with your password.

If a step fails, the installer names it and the log; fix the cause and run
the same command again.

**The `docker` group is effectively root.** The service runs as `pantalan`
in a hardened unit (`ProtectSystem=strict`, `NoNewPrivileges`, only
`CAP_NET_BIND_SERVICE`), but anything that can talk to Docker can get root
on the Node, so that hardening is defence in depth, not a boundary.

### Firewall

The first install allows SSH, the app proxy (80 and 443 by default), the
Dashboard and the Databases' admin tools (TCP, IPv4 and IPv6) in ufw,
installing ufw if needed. Its rules carry the comment `pantalan` (the proxy,
Dashboard and admin tools ports: matched to the settings on every run) or
`pantalan-ssh` (one per SSH port, `allow` rather than `limit` so automation
isn't throttled, and never removed). SSH ports are everything sshd and `ssh.socket` listen on,
every `Port` in `sshd -T` and the port your session came in on, all
allowed before ufw is enabled, so enabling it doesn't lock you out. It
never runs `ufw disable` or `ufw reset`, never edits `/etc/default/ufw` and
adds no `DOCKER-USER` rules.

Once an install has finished, the firewall is yours. Running the installer
again, an Upgrade included, leaves ufw off if it is off and adds no SSH
rule, so SSH you closed or limited to one address stays that way. It only
matches Pantalan's Required port rules to the settings. This applies to the
first Upgrade from a Release that didn't write an install marker too:
keep `/var/log/pantalan-install.log` so the installer can see the earlier
install finished. **If you move SSH to another port, open
that port yourself first** (`sudo ufw allow 2222/tcp`). An install that
failed part-way isn't finished: run again, it does all of the first install's
firewall step.

What a run does depends on the Node:

| Node | What happens |
|---|---|
| First install, ufw inactive | Rules added, ufw enabled. |
| First install, ufw already active | Rules added only. Your rules and default policies are left as they are (a rule of yours for the same port stands in for Pantalan's); a default incoming policy other than deny or reject gets a warning. |
| firewalld active, or `nftables.service` active or enabled with your own ruleset | ufw skipped: not installed or changed. Open the proxy, Dashboard and admin tools ports in that firewall. (The stock `/etc/nftables.conf` that Docker CE's dependencies bring doesn't count.) |
| First install, with `MANAGE_BUILTINS=yes` or `IPV6=no` (with a global IPv6 address) in `/etc/default/ufw`, Docker's nftables firewall backend, or no SSH server found | Rules staged: added, but ufw left off. Check SSH, then run `sudo ufw --force enable`. |
| Later runs, ufw active | Pantalan's Required port rules are matched to the settings. SSH's rules are left as they are. |
| Later runs, ufw inactive or not installed | Left off, and the summary says so. If ufw is installed, Pantalan's Required port rules are still matched to the settings, for when you turn it on. |
| `--no-firewall` (`PANTALAN_FIREWALL=off`) | Nothing at all, on any run. |

Staged and skipped firewalls still end the install with success, since
Pantalan is running. `PANTALAN_FIREWALL` is read only by the installer; set
it to `off` in the env file to stop it managing the firewall. Setting it
back to `ufw` doesn't turn ufw on.

**To turn the firewall on later**, use the switch on the Dashboard's
[Security page](administration.md#turning-it-on-and-off), also after
`--no-firewall` and where ufw isn't installed. It installs ufw, opens
Pantalan's ports and SSH before it turns ufw on, and sets
`PANTALAN_FIREWALL` to `ufw`, so that later runs keep Pantalan's rules
matched to the settings.

Two things are outside ufw's reach:

- **Ports Docker publishes bypass ufw.** Docker forwards them itself, ahead
  of ufw, so a container published on `0.0.0.0` (Docker's default) is
  reachable from anywhere whatever ufw says. Pantalan's own app containers
  publish on `127.0.0.1` only; the summary warns about any running
  container that doesn't, whatever the firewall mode (Docker forwards those
  ports ahead of firewalld or an nftables ruleset too, and with
  `--no-firewall` nothing filters them), and the Dashboard lists them beneath
  the [Firewall's rules](administration.md#firewall).
- **Cloud security groups are separate.** A provider's firewall in front of
  the server knows nothing of ufw: open 80, 443 and the Dashboard's two ports
  there too.

### Upgrade and repair

Run the install command again. There's no separate upgrade mode: every step
checks what's already there and does only what's missing, so the same
command installs, upgrades, repairs a damaged install (a deleted unit, say)
and resumes one that failed part-way. It needs no flags and no terminal,
since the Admin, the Admin Token and the settings already exist; the Admin
prompt appears only when there's no Admin.

The installer compares the release it installs (the latest, or
`--version vX.Y.Z`) with what `pantalan version` says is installed:

- **Newer, supported starting Release:** the installer checks for a fresh
  [Verification receipt](administration.md#submit-a-verification-receipt)
  from the installed Release before changing anything. Only a supported
  step into the designated bootstrap Release may omit the receipt. The
  binary is then replaced atomically and the service restarted.
  The Admin, sessions, apps and the certificate carry over. If the new
  release changes the database schema, the service snapshots the database
  to `/var/lib/pantalan/pantalan.db.bak-<schema version>` before migrating
  it (the two most recent snapshots are kept). The summary opens with
  `Upgraded vA → vB` and has no Admin or password lines.
- **Newer, unsupported starting Release:** refused before changing the
  installation. Follow the starting Releases and any intermediate steps
  in the target Release's notes rather than jumping to the newest tag.
- **The same:** a repair. Anything missing is put back, and the service is
  restarted.
- **Older:** refused, before anything changes. See
  [Rolling back](#rolling-back).

The unit file is rewritten on every run; your own changes in
`/etc/systemd/system/pantalan.service.d/` are left alone.

### Prepare and validate an Upgrade

1. Read the target Release's notes and `upgrade-path` asset before choosing
   a hop. The supported path is **v0.21.0 → v0.22.0 → v1.0.0 → v1.1.0**. Only
   v0.21.0 can enter the bootstrap Release, v0.22.0, and only this hop
   can omit the Verification receipt. v1.0.0 accepts only v0.22.0 and
   requires a fresh receipt; v1.1.0 accepts only v1.0.0 and requires a
   fresh receipt too. Skipping a hop is refused.
   Use each hop's specific installer, not the latest download URL.
   From an older Release, follow the published starting Releases for
   each intermediate hop. If no supported path is documented, stop.
2. Confirm a fresh SSH login with working `sudo` and an independent
   console or other way back in. Inventory both running and stopped
   workloads, their App Nodes, the Build Node, Domains, Certificates
   and the Admin access you will check afterwards. Allow free space for
   the verified downloads and a complete Local recovery point without
   deleting existing points. Schedule a window without active builds,
   Backups or restores. For a direct SSH hop into the bootstrap Release
   from a source without the work lock, finish that work and stop
   `pantalan.service` before running the installer. Docker workloads
   continue running. Later Releases drain the work before replacing Pantalan.
   A relocated `PANTALAN_DATA_DIR` must be a single absolute directory.
   Set it in the installed EnvironmentFile or a persistent
   `pantalan.service.d` drop-in, grant that directory write access in
   the service's `ReadWritePaths`, and restart the service before upgrading.
   The installer refuses conflicting settings, external EnvironmentFiles,
   and unit mount overrides, even when an old default directory still exists.
   Older installers generated the Upgrade request units for the default
   directory; use SSH for the first Upgrade after relocating if those
   units still watch the old path.
3. [Make and retrieve an Installation Backup](administration.md#create-and-verify-an-installation-backup)
   off the Node. Check that you can retrieve it and use the matching
   Recovery Kit. Except for v0.21.0 → v0.22.0,
   verify it before each hop: [in the Dashboard](administration.md#verify-a-downloaded-copy-in-the-dashboard)
   on Releases after v1.0.0, or by [submitting a fresh receipt](administration.md#submit-a-verification-receipt)
   from a separately trusted verifier. v0.22.0 and v1.0.0 accept only a
   receipt. Keep the Recovery Kit and verifier private key stored off the Node. Also take separate
   [Database Backups](administration.md#recover-database-contents) and
   [Volume Backups](administration.md#recover-app-volumes), and verify
   how you would restore them. An Installation Backup protects
   installation state, not Database contents or Volume files. Redis
   has no Pantalan Backup; plan independently for data you must keep.
4. Use **Settings → Upgrades** or the specific target's verified
   `install.sh`, not a newer hop. The Dashboard and proxy can briefly
   stop answering. Healthy Docker containers stay running and stopped
   workloads stay stopped; don't restart them to make a check pass.
   When the Dashboard returns, verify the reported Release, Admin
   sign-in and Admin Token, placements, live routes and Certificates,
   Project connectivity, a real workload read/write, and a Deployment
   on the Build Node if configured. Added Node agents should return on
   the new Release without manual repair. A failed prerequisite is a
   deferral; an attempted failure calls for investigation before any retry.
5. If the Dashboard does not come back, collect the service and installer
   logs over SSH and follow [Rolling back](#rolling-back). Have the
   verified off-Node copy available if the Local recovery points are
   missing or damaged; never use it to overwrite the original Node.

### Upgrade without SSH

The Admin can Upgrade Pantalan from the Dashboard's Settings, on the
Upgrades panel (see [administration](administration.md#upgrades)).
Automation can do it over the API, with the Admin Token:
`POST /api/v1/upgrade/check` finds the supported path (`upgrade_path`, in
order; `path_error` explains when no path is supported). When `newer` is
true, `latest` is the next supported step, and `POST /api/v1/upgrade`
requests it. Check again after each hop. `GET /api/v1/upgrade` says
whether an Upgrade is `running` and how the last one ended (`last_upgrade`:
from and to which Release, ok or not, the installer step it failed at and
the end of the installer's output). It refuses with 409 while an Upgrade
waits or runs, for a development build, for an install without the Upgrade
units and when there's no supported next Release.
If verification is missing, expired or no longer trusted, the request
also returns 409. `blocker` on the Upgrade status gives the live reason
and remediation. A prerequisite that changes after the request was
accepted is checked again before the Upgrade runs; `last_upgrade.deferred`
identifies an unmet prerequisite, not a failed Upgrade.
`PUT /api/v1/upgrade/automatic` turns automatic Upgrades on or off.

An Upgrade restarts Pantalan, which would cut short a build, a Backup or
a restore. So it first waits: until no Deployment is building or
starting and no Backup or restore runs, `GET /api/v1/upgrade` says
`waiting`, with what it waits for in `waiting_for` (counts of
`builds`, `backups` and `restores`). A Deployment started while the
Upgrade waits or runs stays queued, its log saying it waits for the
Upgrade, and goes on once Pantalan is back. While the Upgrade runs, a new
Backup or restore is refused with 409; a scheduled Backup is skipped,
said in Pantalan's log, and taken at the next check after. A waiting
Upgrade can't be cancelled.

It is the upgrade above, run for you as root. The service runs as the
unprivileged `pantalan` user, so it only writes the Release it wants to
`/var/lib/pantalan/upgrade-request`. Two units the installer writes (and
rewrites on every run) do the rest:

- `pantalan-upgrade.path` watches that file and starts
- `pantalan-upgrade.service`, a oneshot that runs `pantalan upgrade` as
  root. It accepts only a plain `vX.Y.Z` newer than the installed Release,
  downloads that Release's `install.sh` and `SHA256SUMS` from Pantalan's
  release URL, checks the checksum and runs `sh install.sh --version vX.Y.Z`.
  It leaves the result in `/var/lib/pantalan/upgrade-result.json` (the
  last Upgrade's only) and removes the request.

The installer stops when `pantalan-upgrade.path` doesn't start. A request
the runner never ends (systemd stops it after 30 minutes) is dropped by
Pantalan once it is 30 minutes old, and the Upgrade recorded as failed.

An install made before these units existed has neither: `GET
/api/v1/upgrade` says `cant_upgrade_reason: "no_unit"`. Run the install
command once by hand to add them.

**When an Upgrade leaves the Dashboard down.** An Upgrade that fails after
the new binary is in place can leave the service stopped, with no API to
ask why. Sign in over SSH and read the installer's log and the runner's:

```sh
sudo tail -n 100 /var/log/pantalan-install.log
sudo journalctl -u pantalan-upgrade.service -n 100
```

Then fix the cause and run the install command again by hand, which
resumes where the Upgrade stopped; or roll back as below. Nothing is
rolled back for you.

### The Firewall's root helper

Reading or changing ufw takes root, and the service runs as the unprivileged
`pantalan` user. So the installer, with `--no-firewall` too, writes two
units (and rewrites them on every run) for the Dashboard's
[Security page](administration.md#firewall):

- `pantalan-firewall.socket` listens on `/run/pantalan-firewall.sock`,
  which only the `pantalan` user may connect to, and starts for each
  connection
- `pantalan-firewall@.service`, which runs `pantalan firewall` as root: it
  answers one request and exits, and nothing of it runs in between. It can
  read the Firewall and the containers it doesn't cover, open a port, edit
  or close a rule without closing or limiting a Required port, and turn the
  Firewall on or off. Turning it on may install ufw with `apt-get` and change
  `PANTALAN_FIREWALL` in `pantalan.env`. The helper finishes after answering,
  even if the Pantalan service restarts.

The installer stops when the socket doesn't start. When the Security page
can't read or change the Firewall,
`sudo journalctl -u 'pantalan-firewall@*'` and `sudo journalctl -u pantalan`
say why.

### The SSH status helper

`pantalan-ssh-status.socket` lets the unprivileged `pantalan` user request
one read of [SSH sign-in settings](administration.md#ssh-sign-in-settings).
`pantalan-ssh-status@.service` runs `pantalan ssh-status` as root and exits.
The helper accepts no options and doesn't change SSH or Firewall settings.
On an added Node, the Node agent reads SSH status itself.

### Rolling back

Sign in over SSH and use the independently installed, root-only recovery
command. It works without the Dashboard, the active Pantalan binary,
Release downloads or a Recovery Key.

```sh
sudo /usr/local/sbin/pantalan-recover list
sudo /usr/local/sbin/pantalan-recover restore <point-id>
```

Choose a Local recovery point by its Release and capture time. Type its full
ID to acknowledge that later Pantalan changes will be lost and older
credentials may work again. Any other input cancels without replacing
anything. The command restores the matching Release, service, settings,
identity and SQLite state, not Volume files or Database contents.

If interrupted, run the same `restore` command with the same point ID.
Pantalan cannot start normally while replacement is incomplete. If the
saved Release cannot enforce fresh two-factor enrollment, its binary stays
in the point and is never started. Instead the verified local
`pantalan-recover` copy supplies the newer controller. This opens Recovery
Mode with the point's state and settings without network access or an
installer download. Check the Release named by the command before planning
another Upgrade. If Recovery Mode cannot start after retrying the same
point, keep the Node fenced and use an Installation Backup on a clean Node.

Once Pantalan is in Recovery Mode, sign in with the restored Admin password.
If prompted for enrollment, run `sudo pantalan admin enrollment-code` on
the restored Node and [enroll a new authenticator](administration.md#enrollment-from-the-node).
The old authenticator, Sign-in recovery
codes (even those unused at capture), Dashboard sessions and pending
authorizations from the point cannot be used. Review Admin access, Node trust, workload credentials
and external connections before acknowledging the credential risk. Rotate
revived credentials with the affected clients and providers; a newer workload
can still use credentials that the restored settings no longer contain.
 If a copy or key was exposed, follow the
 [backup exposure checklist](administration.md#respond-to-backup-exposure).

In the Recovery checklist, compare saved Deployments and storage with what
the Nodes report. Do not remove a newer container or restore over newer data
just to match the checklist. Reconcile connected Nodes running a different
Release: this replaces the Node agent, not its workloads. Acknowledge an
unavailable Node to proceed with resolved resources. Its workloads stay
blocked across restarts. When it returns, review the reconnected Node and
its workloads before checking completion again.

An attempted Upgrade failure or Local recovery suspends automatic Upgrades.
A missing or stale prerequisite only defers the Upgrade. Completing
Recovery Mode and restarting do not clear suspension. Once the Dashboard
is back in normal operation and you have reviewed the reason, choose
**Settings → Upgrades → Resume automatic Upgrades** to clear it. This keeps
the saved on/off setting; with automatic Upgrades enabled, the next daily
check can act if the Upgrade is eligible.

For API operators, read `GET /api/v1/upgrade` and review `suspended_reason`
against the failure and `GET /api/v1/recovery` checklist. After completing
Recovery Mode and returning to normal operation, send
`POST /api/v1/upgrade/automatic/resume` with `{"reason":"<reviewed suspended_reason>"}`.
Use the exact reviewed reason; a changed reason or unfinished recovery
requires another review. The response is `202` for a queued resumption:
check `GET /api/v1/upgrade` again for the cleared reason. The Admin Token
must travel over a trusted HTTPS connection.

Without a usable Local recovery point, fence the original Node and
[restore an Installation Backup on a clean Node](administration.md#restore-on-a-clean-node).
Never restore an Installation Backup in place. A SQLite migration snapshot
is not a Local recovery point and cannot restore the Release or identity.

### Uninstall and purge

With `install.sh` downloaded as in [Install](#install):

```sh
sudo sh install.sh --uninstall
```

`--uninstall` stops and disables the service and removes its units (the
Upgrade's and the Firewall's root helper's too) and `/usr/local/bin/pantalan`. It keeps everything else and lists what it kept:
`/etc/pantalan/` (settings and the Admin Token), `/var/lib/pantalan/` (the
database, TLS certificate and builds), your `pantalan.service.d/` drop-ins,
the app containers (`label=pantalan.app`, which listen only on loopback),
the Project networks (`label=pantalan.project`), the `pantalan/*` images
and the `pantalan` user. Reinstall the **same Release** to bring it back,
with the same Admin and password, Admin Token, certificate and Apps.
Then take the supported Upgrade path if you want to move to a newer
Release. If an earlier uninstall did not record its Release, the installer
refuses to open the retained state as a fresh installation; identify and
recover its originating Release before trying an Upgrade. For a relocated
data directory, uninstall without `--purge` and review what to delete
separately. The installer does not recursively purge that directory.

```sh
sudo sh install.sh --purge
```

`--purge` does what `--uninstall` does and also deletes what it keeps: the
drop-ins, `/etc/pantalan/`, `/var/lib/pantalan/`, the app containers, the
Project networks, the `pantalan/*` images, the `pantalan` user, the offline
recovery command and all Local recovery points. There's no undo, so it asks you
to type `purge` on the terminal. With no terminal it refuses unless you add
`--yes` (`--purge --yes`); `--yes` is accepted only with `--purge`.

Both revert any pending SSH sign-in change before removing Pantalan.
Confirmed restrictions and your own OpenSSH settings stay. If rollback
fails, the installer keeps the recovery binary and stops; resolve the
rollback failure before running removal again.

Both delete Pantalan's `pantalan` ufw rules. Your own rules stay, the
ports you opened from the Dashboard included. So do the `pantalan-ssh`
rules, and ufw as active as it was, because removing an SSH rule from an
active ufw locks out your next login; the summary lists those and how to
delete them (`sudo ufw status numbered`, then `sudo ufw delete N`).

Neither ever removes Docker, ufw or git, which other things on the server may
use. The install log, `/var/log/pantalan-install.log`, stays too.

### Verify a release

The installer checks the binary it downloads against the release's
`SHA256SUMS`, which ships in the same release. To check a release out of
band, with the [GitHub CLI](https://cli.github.com/), download its assets
and verify them against GitHub's signed attestations:

```sh
gh release download v1.2.3 --repo jimcru21/pantalan
sha256sum -c SHA256SUMS

# The asset is the one published in release v1.2.3 (releases are immutable:
# once published, neither the assets nor the tag can change).
gh release verify-asset v1.2.3 pantalan_v1.2.3_linux_amd64 --repo jimcru21/pantalan

# The binary was built by this repository's release workflow, from the tag.
gh attestation verify pantalan_v1.2.3_linux_amd64 --repo jimcru21/pantalan \
  --signer-workflow jimcru21/pantalan/.github/workflows/release.yml \
  --source-ref refs/tags/v1.2.3
```

`SHA256SUMS` covers the two `pantalan_vX.Y.Z_linux_*` binaries, `install.sh`
(with the version built in), and `upgrade-path`. Stable v1 Releases also
publish the exact [Automation API contract](automation-api.md) as
`openapi-v1.json`. `gh release verify-asset` works for every asset; the build
provenance that `gh attestation verify` checks covers the two binaries.

## Add a Build Node

A Build Node is a second server that runs your builds, so they don't take
CPU, memory and disk from the Apps on this one. This version supports one.
Add it from the Dashboard's Nodes page (Add Build Node opens a dialog), or with the Admin
Token:

```sh
curl -k -H "Authorization: Bearer $PANTALAN_ADMIN_TOKEN" https://<node-ip>:8443/api/v1/nodes/new
# {"public_key":"ssh-ed25519 AAAA... pantalan","agent_address":"203.0.113.7:8443"}
curl -k -H "Authorization: Bearer $PANTALAN_ADMIN_TOKEN" -d '{"host":"198.51.100.4","ssh_port":22,"ssh_user":"root","agent_address":"203.0.113.7:8443"}' \
  https://<node-ip>:8443/api/v1/nodes
# then follow its setup log: GET /api/v1/nodes/<id>/setup/stream
```

**The server.** The same as for Pantalan itself: Debian 12 or 13, or Ubuntu
24.04 or 26.04, with systemd, and the same CPU architecture as this Node.

**Pantalan's key.** The form shows Pantalan's SSH public key. Pantalan makes
it once for the whole install and shows the same one every time. Add it to
`~/.ssh/authorized_keys` of the user Pantalan signs in as. That user must be
root, or able to run `sudo` without a password: setup checks this first and
stops before it changes anything when it isn't. Pantalan signs in only to set
the server up, so you can delete the key from `authorized_keys` once the Node
is ready.

**Or a saved key.** The Dashboard's SSH keys page keeps private keys you
save there, each under a name, for setup to sign in with; pick one under
"Sign in with" (or send its ID as `"ssh_key_id"`; `GET /api/v1/ssh-keys`
lists them). **A saved key is kept in `pantalan.db`**, as Pantalan's own
is, until you delete it there. Deleting it leaves the Nodes set up with it
running.

**Or a key pasted once.** Instead, you can paste a private key the server
already trusts (choose "A private key pasted for this setup only", or send
it as `"private_key"` in the API's body). Pantalan signs in with it for
that one setup, and otherwise sets up the same way. **A pasted key
passes through the Dashboard once and is never kept**: it is not stored, not
logged and not in any API response. A key protected by a passphrase is
refused before Pantalan connects, as is text that isn't a private key;
Pantalan can't use a passphrase, so paste a key without one.

**The address the Node agent connects to.** The Node agent on the added
server connects out to this Node's Dashboard port over HTTPS. The form fills
in the Public IP and the Dashboard port (`8443` by default); change it to an
address on a private network the two servers share if they have one. Builds
gain from it: the round trip is shorter, so a build's context and image cross
the link faster; traffic inside a private network usually has no egress fee;
and builds stay off the public internet. That
address and port must be reachable from the added server (the installer's
ufw rule already allows the Dashboard port; open it in a cloud firewall
too). The added server needs no open port of its own.

**What setup does to the server**, in order, stopping at the first step
that fails:

1. Signs in over SSH. The setup log shows the server's SSH host key
   fingerprint: check it is the server you meant (`ssh-keygen -lf
   /etc/ssh/ssh_host_ed25519_key.pub` on it). Nothing is remembered: SSH is
   not used again.
2. Checks the user is root or can `sudo` without a password.
3. Checks the distro, systemd and the architecture, and applies the
   installer's Docker rules: with no Docker it installs Docker CE from
   Docker's apt repository; Docker CE 28 or newer with buildx is used as it
   is; any other Docker (`docker.io`, snap, podman, an older Docker CE)
   stops the setup with nothing removed.
4. Copies Pantalan's own binary to `/usr/local/bin/pantalan`.
5. Writes the Node's secret and the address to connect to in
   `/etc/pantalan/agent.conf`, readable by root only.
6. Installs and starts the Node agent, `pantalan agent`, as the root
   systemd service `pantalan-agent.service`.
7. Waits up to two minutes for the Node agent to connect.
8. Runs a small test build on it, as every build will run there. The
   first one pulls BuildKit's image (`moby/buildkit`, about 370 MB) from
   Docker Hub, so the server needs to reach Docker Hub, and the
   registries your Apps' base images come from. A failed test build fails
   the setup. Then it marks the Node ready.

Setup changes no firewall rule and adds no user. A setup that fails leaves
no Node in Pantalan, and removes the Node agent's files it added (the
service, `agent.conf` and the binary) where it can. It never removes
Docker.
