# Pantalan

A self-hosted platform that deploys apps from git or from Docker images as containers on servers the operator owns.

## Language

### Infrastructure

**Node**:
A server running Docker that Pantalan manages: the one Pantalan is installed on, and each one the **Admin** adds. Each has one role, picked when it is added and never changed: **App Node** or **Build Node**. Each has a **Node name**.
_Avoid_: Host, server, machine, Swarm node

**Node name**:
What Pantalan calls a **Node** everywhere it shows it, unique among Nodes and never empty. It starts as the Node's hostname, or as the address the **Admin** gave until an added Node first connects, and the Admin can rename any Node, the one Pantalan is installed on included. Renaming changes nothing else, and **Notifications** already made keep the old one.
_Avoid_: Hostname (for the name), label, alias

**App Node**:
A **Node** that runs **Apps** and **Databases**: the Node Pantalan is installed on, which also builds Apps while there is no **Build Node**, and each one the **Admin** adds as an App Node.
_Avoid_: Application node, worker

**Build Node**:
A **Node** that only builds **Apps** and runs none, so that a build never takes CPU, memory or disk from the Apps and Databases running on an **App Node**. It is optional and there is at most one: with it, every build runs on it, and a **Deployment** whose build can't reach it fails and is never built on an App Node.
_Avoid_: Builder, build agent, build server

**Node agent**:
The part of Pantalan that runs on an added **Node** and does Pantalan's work there. An added Node whose Node agent isn't connected can't be reached.
_Avoid_: Daemon, worker, build agent

**Local image**:
A Docker image stored on one **Node**, not a reference to an **Image** in a registry. Pantalan treats it as unused only when it can verify that no container on that Node, running or stopped, references it and no active **Deployment** needs that copy.
_Avoid_: Image (for a copy on a Node), build cache

**Retained Local image**:
A **Local image** on an **App**'s current **App Node** that Pantalan protects from automatic cleanup for **Deployment rollback**. Several successful **Deployments** can share the same retained copy.

**Release**:
A published version of Pantalan, named like v1.2.3, that it is installed or **Upgraded** to. Every **Node agent** runs the Release Pantalan runs.
_Avoid_: Version (alone), build, tag

**Upgrade**:
Pantalan, on the **Node** it is installed on, moving to a newer **Release**: when the **Admin** asks, or on its own once a day when the Admin has turned automatic Upgrades on. It waits for running builds, **Backups** and restores, never moves to an older Release and leaves that Node's Docker alone; added Nodes' Node agents follow on their own. Docker's daily package upgrade on an added Node is part of a **Node refresh**, not an Upgrade.
_Avoid_: Update, self-update, auto-update

**Supported Upgrade path**:
The sequence of **Releases** an **Admin** can follow from the installed **Release** to a target **Release**, including any required intermediate steps.

**Local recovery point**:
A copy of Pantalan's **Release**, state, configuration and identity kept on its **Node** immediately before an **Upgrade**. It lets the **Admin** recover that installation without reverting **Volume** files or **Database** contents.
_Avoid_: Installation Backup, migration snapshot, Deployment rollback

**Node refresh**:
Pantalan bringing what it runs on an added **Node** up to date: Docker's packages, and on the **Build Node** what builds with them. Once a day on its own, and on the Build Node also when the **Admin** asks. Not an **Upgrade**.
_Avoid_: Docker upgrade, Node update

**Public IP**:
The IPv4 address the internet reaches an **App Node** at; each App Node has its own. A **Domain**'s DNS A record points at the Public IP of the App Node **Serving** it.
_Avoid_: Node IP, server IP, external IP

**Firewall**:
What decides which ports of one **Node** can be reached from outside it, and from where. The **Admin** turns it on or off and opens and closes ports in it. It covers neither the ports Docker publishes on that Node nor a firewall the server's provider puts in front of it.
_Avoid_: Security group, ufw (for the concept), port settings

**Published port exception**:
An **Admin**'s permission to reach one Docker-published port from outside its **Node** when direct access is blocked. It applies only to the same container, published address, published port, protocol and container port; a replacement container needs its own exception.
_Avoid_: Firewall rule, open port

**Required port**:
A port Pantalan needs open in a **Node**'s **Firewall**, which the **Admin** can't close: those the **Domains** are served on at every **App Node**, and those of the **Dashboard** and the Databases' admin tools on the Node Pantalan is installed on. A **Build Node** has none, and SSH is not one.
_Avoid_: Locked port, system port, default port

**SSH sign-in settings**:
The rules for signing in to one **Node** over SSH: whether password sign-in or direct root login is allowed. Separate from which connections the **Firewall** lets reach SSH.
_Avoid_: SSH port settings, Firewall rules

**SSH brute-force protection**:
A **Node**'s temporary block on an address after repeated failed SSH sign-ins from it. It protects SSH, not the **Dashboard** or **Apps**.
_Avoid_: Firewall, Dashboard login protection
+
+**IP ban**:
+A temporary block Pantalan applies to one client IP for SSH or for one **App**. It records why it was set and the **Node** where it originated; sharing it across Nodes does not widen what it blocks.
+_Avoid_: Firewall rule, global block

### Apps

**Template**:
A blueprint for creating the Pantalan resources its **Apps** need and starting their first **Deployments**. It is not a live installation and does not own the resources created from it.

**Template Setup**:
A resumable attempt to create the resources declared by one **Template** in a **Project** and queue its **Apps**' first **Deployments**. Each **Deployment** has its own outcome and can be retried independently.

**Catalog**:
The collection of available **Templates** and their descriptions, icons and guides.

**Project**:
A named group of **Apps** and **Databases** that the **Admin** manages together, with no **App Node** of its own. Its Apps can reach its Apps and Databases by their **Internal names**, even on different App Nodes, but share no private access with other Projects.
_Avoid_: Workspace, stack, environment

**App**:
Something the Admin deploys from one **Source**, assigned to one **App Node** and belonging to exactly one **Project**. It can change Projects without changing Nodes. An App with **Volumes** can change Nodes only during disaster recovery from a **Volume Backup**. It is served at its **Domains** if it has any; without one only Apps in its Project reach it, by its **Internal name**. An App is not deployed, deploying, running, stopped or failed. It is running while it has a live **Deployment** the Admin hasn't stopped, and deploying or failed while it has none and its newest Deployment is on its way or failed; a newer Deployment on its way or failed leaves the state of an App that has a live one as it is. Stopping it keeps it stopped, across restarts of the **Node** too, until the Admin starts it or a new **Deployment** goes live; restarting it restarts its live Deployment's revision without a new Deployment.
_Avoid_: Service, application

**Installation Backup**:
An encrypted copy of a Pantalan installation's state, configuration, secrets and identity for recovery or migration to a replacement **Node**. It includes **App** and **Database** definitions, but not **Volume** files, Database contents, images or containers.
_Avoid_: Backup, snapshot, clone

**Recovery Key**:
The private key the **Admin** keeps separately from Pantalan to decrypt **Installation Backups** and **Volume Backups** made with its matching public key.
_Avoid_: Admin Token, recovery password

**Recovery Kit**:
The material the **Admin** keeps off the **Node** to identify, retrieve, verify and decrypt an **Installation Backup**. Its **Recovery Key** and trusted signing fingerprint also let the Admin verify and decrypt **Volume Backups** from that installation; it does not include credentials for the backup destination.
_Avoid_: Installation Backup, Recovery Key

**Verification receipt**:
A signed statement from a verifier trusted by the **Admin** that it successfully checked a specific **Installation Backup** off the **Node** at a particular time. It does not guarantee that the copy is still available. Without a registered verifier, the **Admin** can verify a downloaded copy in the Dashboard instead, which needs no receipt.
_Avoid_: Upload confirmation, backup status

**Recovery Mode**:
The state of a restored Pantalan installation while the **Admin** checks its **Nodes** and workloads against the **Installation Backup** or **Local recovery point**. Automatic changes remain suspended until the Admin completes recovery.
_Avoid_: Maintenance mode, safe mode

**Backup**:
A copy of one **Database**'s data taken at one moment, kept on the **Node** Pantalan is installed on or in an S3 bucket. The **Admin** can download or restore local Backups from the **Dashboard**, and can retrieve S3 Backups from their bucket. A Redis Database has no Backups.
_Avoid_: Snapshot, dump, export

**Database**:
A PostgreSQL, MariaDB or Redis server that Pantalan runs for a **Project** on one **App Node**, created on its own and not from a **Source**. It keeps its data across restarts, unless it is a Redis one with **Persistence** off, and is starting, running, stopped or failed. Its name, Project and App Node never change. It has no **Domains** and no **Deployments**, and the Project's **Apps** reach it by its **Internal name**.
_Avoid_: DB service, database app, template

**Persistence**:
Whether a Redis **Database** keeps its data across restarts, picked by the **Admin** at creation and never changed. With it on, writes fail once the data fills the memory its **Size** gives it. With it off, the data is gone whenever the Database stops, restarts, is resized or **Crashes**, and the least recently used data is dropped once the memory is full. A PostgreSQL or MariaDB Database has none: it always keeps its data.
_Avoid_: Volume (for a Database), persistent volume, cache mode

**Size**:
One of a fixed list of capacities for a **Database**, from Small to 2XLarge, that sets how much CPU and memory it may use and how many connections it accepts. The **Admin** picks it at creation and can change it later, which restarts the Database.
_Avoid_: Plan, tier, performance preset

**Upload limit**:
The largest file the **Admin** can upload to a **Project**'s phpMyAdmin, such as a dump to import into one of its MariaDB **Databases**. Each Project has its own, 512 MB until the Admin changes it; a change closes the Project's phpMyAdmin if it is open.
_Avoid_: Import limit, max upload size

**Limits**:
The CPU and memory an **App** may use while it runs, each set by the **Admin** or left empty for no limit. A change takes effect on the App's next **Deployment**; building the App is not limited.
_Avoid_: Size (for an App), resources, quota

**Usage**:
The CPU and memory an **App**, a **Database** or a **Node** uses, now and over the last 7 days; a **Database**'s also counts its open connections against its **Size**'s and the size of its data, which for a Redis one is the memory its data takes. An App's and a Database's Usage stays with them across **Deployments**, renames and moves, and goes when they are deleted, as an added Node's does when it is removed; there is none for the time Pantalan isn't running.
_Avoid_: Metrics, stats, monitoring, telemetry, resources

**Traffic**:
The requests the proxy passes to an **App** through its **Domains**, counted together over the last 7 days: how many, how many failed with a server error, and how long they took. A Domain that redirects adds none; the proxy failing to reach the App counts as a failure.
_Avoid_: Metrics, requests, analytics, hits

**Crash**:
An **App**'s live container or a **Database**'s container stopping when the **Admin** didn't stop, restart, deploy, restore or resize it, out of memory included.
_Avoid_: Restart, failure, die, exit

**Volume**:
A path inside an **App**'s container whose files Pantalan keeps across **Deployments**, restarts and rollbacks: the App's own storage. An App can have several; each stays with its App when the App is renamed or moves **Project**, and its files are lost when it is removed or its App is deleted.
_Avoid_: Disk, mount, persistent storage, bind mount

**Volume Backup**:
An encrypted, signed copy of the files, ownership and permissions of all of one **App**'s **Volumes**, captured together while the App is stopped. It is kept off the **App Node** and restored as a unit, independently of an **Installation Backup**.
_Avoid_: Backup, Installation Backup, snapshot

**Domain**:
A public hostname that belongs to one **App** and either serves it or redirects to another Domain of the same App that serves it, keeping the path and query. An App can have several of each. A Domain can be turned off: the proxy stops answering for it, but it stays the App's and no other App can take it.
_Avoid_: Host, URL, route

**Serving**:
Where a **Domain** is served: the **App Node** its **App** is live on, or, while nothing is live, the one assigned to the App. Its route, **Certificate** and DNS record stay on the original Node during an App move until the App is live on the new one.
_Avoid_: Home node, current node, target node

**Certificate**:
What lets a **Domain** or the **Dashboard Domain** be served over HTTPS. Pantalan gets it from the Domain's **Certificate authority**, or from Let's Encrypt for the Dashboard Domain, and renews it before it expires; each Certificate covers exactly one of them.
_Avoid_: SSL, cert, TLS cert

**Certificate authority**:
Where a **Domain**'s **Certificate** comes from, picked per Domain: Let's Encrypt, Let's Encrypt staging (the real flow, but browsers don't trust the result), Cloudflare Origin CA (trusted only by Cloudflare, so the Domain is served to browsers through Cloudflare's proxy), or none, which leaves the Domain on plain HTTP. Cloudflare Origin CA needs a **Cloudflare Connection** that sees the Domain's **Zone**, and puts that whole Zone's SSL mode on Full (strict) when the Domain goes on it; Pantalan never puts it back.
_Avoid_: Issuer, provider, SSL mode

**Source**:
Where an **App** comes from: either one git repository and branch, which Pantalan builds, or one **Image**, which it runs as it is. An App has exactly one Source and the Admin can change it.
_Avoid_: Provider, origin

**Image**:
A Docker image an **App** is deployed from without a build, named by its reference in a registry and read with a username and password of the App's own when the registry asks for them.
_Avoid_: Docker provider, container image, prebuilt app

**Internal name**:
The name **Apps** in the same **Project** use to reach an App or a **Database**, derived from its name and independent of its **App Node**.
_Avoid_: Network name, alias, hostname

**Link**:
What joins an **App** to another App or a **Database** of the same **Project** when the App's env vars address the other by its **Internal name**. Pantalan works it out from the env vars; the Admin never declares one.
_Avoid_: Connection, dependency, wire

**Connection URL**:
The URL, password included, that an **App** puts in its env vars to reach a **Database** by its **Internal name**. It is a copy: it goes stale when the Database's password changes.
_Avoid_: Connection string, DSN, database connection

**Deployment**:
One attempt to put a specific revision of an App live, a commit or the digest of an **Image**: queued, then building, starting and live, or ending failed, cancelled or superseded. One still building an hour after it started building fails. The Admin can cancel one while it is queued or building; the App's live Deployment, if any, goes on serving.
_Avoid_: Release, build, rollout

**Deployment rollback**:
A new **Deployment** that runs the exact image of an earlier successful **Deployment** with the **App**'s current configuration. It does not restore **Volume** or **Database** contents.

**Git redeploy**:
A new **Deployment** that fetches and rebuilds an earlier **Deployment**'s commit from its original **Source**. The resulting image can differ from the one built before.
_Avoid_: Deployment rollback

**Deployment health check**:
The check on the assigned **App Node** that decides whether a **Deployment** is ready to go live. An **App** with a serving **Domain** (on or off) or a **Readiness path** must answer HTTP; otherwise its container must stay running through a short settling period.

**Readiness path**:
An HTTP path the **App** must answer directly with a successful response before a **Deployment** can go live. Setting one opts the **App** into HTTP checks even without a serving **Domain**.

**Startup grace period**:
Extra time at the start of an HTTP **Deployment health check** before the readiness timeout starts counting. The **Deployment** can go live during this period as soon as the check passes.

**Deployment Log**:
A Deployment's own output, from fetching the commit or pulling the **Image** until it is live or has failed.
_Avoid_: Build log

**App Log**:
What the App's live container writes to stdout and stderr.
_Avoid_: Container log, runtime log

**HTTP Access Log**:
The recent individual requests Pantalan's proxy handles for an **App** through its serving **Domains**, including requests the proxy rejects or cannot forward. It excludes redirects generated by Pantalan's proxy and is separate from the **App Log** and aggregated **Traffic**.
_Avoid_: App Log (for proxy requests), Traffic (for individual requests)

### Access

**Admin**:
The single account created during installation for the person who signs in to the **Dashboard**.
_Avoid_: User, root, owner

**Two-factor sign-in**:
The **Admin**'s optional requirement to enter a code from their authenticator app as well as their password for every new **Dashboard** session. It starts off and the Admin can turn it on or off in Account settings.
_Avoid_: Two-step login, Admin Token authentication

**Enrollment code**:
A short-lived, single-use code the **Admin** obtains on the **Node** Pantalan is installed on to set up an authenticator with their password. It grants no **Dashboard** session.
_Avoid_: Sign-in recovery code, Admin Token

**Sign-in recovery code**:
A single-use code the **Admin** keeps separately to replace a lost authenticator using their password, without needing access to the **Node**. It grants no **Dashboard** session.
_Avoid_: Recovery Key, Enrollment code, Admin Token

**Authenticator reset**:
The **Admin** revoking their authenticator, **Sign-in recovery codes** and all **Dashboard** sessions from the command line on the **Node** Pantalan is installed on. It gives the Admin an **Enrollment code** and leaves the password unchanged.
_Avoid_: Password reset

**Database Log**:
What a **Database**'s container writes to stdout and stderr.
_Avoid_: App Log (for a Database), engine log

**Password change**:
The **Admin** replacing their own password with one they choose, from the **Dashboard**, by giving the current one. It signs out every other Dashboard session and keeps the one that made it.
_Avoid_: Password reset (for this)

**Password reset**:
Giving the **Admin** a new generated password from the command line on the **Node** Pantalan is installed on, without the current one. It signs out every **Dashboard** session without resetting the authenticator.
_Avoid_: Password change (for this), password recovery

**Automation API**:
The operations Pantalan supports for scripts using the **Admin Token**. An operation is not part of the Automation API merely because the token grants access.
_Avoid_: Dashboard API, token-accessible routes

**Admin Token**:
The shared secret that authenticates automation against the API, separate from the **Admin**'s password and authenticator. Replacing it ends the old token's access without signing the Admin out of the **Dashboard**.
_Avoid_: API key, password

**GitHub Connection**:
Pantalan's read access to the repositories of one GitHub account or organization, set up once by the Admin. Any App, in any Project, whose repository belongs to that account deploys through it.
_Avoid_: GitHub App, integration, Git provider

**Cloudflare Connection**:
Pantalan's access to the **Zones** of one Cloudflare account, set up once by the **Admin**. For every **Domain** in a Zone it sees, Pantalan keeps the DNS record pointing at the **Public IP** of the Domain's **App Node**, from when the Domain is added until it is removed, except while the Admin sets that record by hand, from keeping the records already there when adding the Domain, or changing it in its Zone, until the Admin has Pantalan replace them. A Domain in no Zone it sees keeps the DNS record the Admin sets by hand. It does not cover the **Dashboard Domain**. Removing it leaves every DNS record as it is, and Pantalan stops keeping them.
_Avoid_: Cloudflare integration, DNS provider, Cloudflare account

**Zone**:
A DNS zone of the Cloudflare account a **Cloudflare Connection** reaches, such as example.com: the DNS records of every hostname under it, which the **Admin** changes from the **Dashboard** while the Connection sees it. A **Domain** is in at most one Zone.
_Avoid_: Cloudflare domain, DNS zone, site

**Dashboard**:
The browser interface to Pantalan, reached after the Admin signs in.
_Avoid_: Panel, console, UI

**Dashboard Domain**:
The one public hostname the **Admin** can give the **Dashboard**, served over HTTPS only, with a **Certificate**. It belongs to no **App**, so it is not a **Domain**, and with or without it the Dashboard stays reachable at the address of the **Node** Pantalan is installed on.
_Avoid_: Domain (for the Dashboard), Dashboard URL, admin domain

**Dashboard certificate**:
The certificate the **Dashboard** is served with over HTTPS at its **Node**'s address, made and renewed by Pantalan itself. It belongs to no **Domain** and to no **Dashboard Domain**, so it is not a **Certificate**.
_Avoid_: Certificate (for the Dashboard), TLS cert

### Notifications

**Notification**:
A short message Pantalan keeps for the **Admin**, and sends to the **Notification Webhook** when one is set, when a **Deployment** fails, a scheduled **Backup** fails or can't start, a **Certificate** or the **Dashboard certificate** can't be obtained or renewed, a **Domain**'s DNS record can't be kept pointing at its **Public IP** through the **Cloudflare Connection**, a **Database** or an **App** is killed for running out of memory, a **Node**'s status gets worse, an added Node that can't be reached included, a **Build Node**'s setup fails, or a failed **Upgrade** suspends automatic Upgrades, even if the Admin started it over SSH or in the **Dashboard**. A restore, or a **Backup** the Admin asks for, makes none when it fails: the Admin is watching it. The same failure of the same thing makes at most one Notification an hour. The Admin reads them in the Dashboard, which shows each one as it happens and counts the ones not yet seen; Pantalan keeps only the newest hundred.
A successful change to the **Admin**'s credentials or use of a **Sign-in recovery code** also creates a Notification, without revealing secrets.
_Avoid_: Alert, alarm, ping

**Cleared Notification**:
A **Notification** the **Admin** removed from the Dashboard, not one they merely saw. Clearing a **Notification** doesn't resolve the failure or recall a message sent to the **Notification Webhook**.

**Notification Webhook**:
The one URL every **Notification** is sent to, whichever **Node** it is about, set by the **Admin**. Pantalan shapes each message for Discord or Slack when the URL is theirs, and sends plain JSON otherwise.
_Avoid_: Target, channel, notifier, hook
