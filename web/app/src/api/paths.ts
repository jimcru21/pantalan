// Every address under /api/v1/apps, /api/v1/projects, /api/v1/nodes, /api/v1/ssh-keys, /api/v1/databases, /api/v1/github-connections, /api/v1/notifications, /api/v1/dashboard-domain and /api/v1/cloudflare-connection the SPA calls, built in one place with
// its IDs escaped. Pages and components take them from here, never
// building one themselves.

import type { StateAction } from "@/components/state-buttons";

export const recoveryPath = "/api/v1/recovery";
export const recoveryDomainPath = (hostname: string) =>
  `${recoveryPath}/domains/${encodeURIComponent(hostname)}`;

const apps = "/api/v1/apps";
const app = (appId: string) => `${apps}/${encodeURIComponent(appId)}`;
const deployments = (appId: string) => `${app(appId)}/deployments`;
const deployment = (appId: string, deploymentId: string) =>
  `${deployments(appId)}/${encodeURIComponent(deploymentId)}`;
const deploymentLog = (appId: string, deploymentId: string) =>
  `${deployment(appId, deploymentId)}/log`;

const projects = "/api/v1/projects";
const project = (projectId: string) => `${projects}/${encodeURIComponent(projectId)}`;
const templateSetups = (projectId: string) => `${project(projectId)}/template-setups`;

const nodes = "/api/v1/nodes";
const node = (nodeId: string) => `${nodes}/${encodeURIComponent(nodeId)}`;
const sshProtection = (nodeId: string) => `${node(nodeId)}/ssh/protection`;

export const banPaths = {
  list: "/api/v1/bans",
  node: (nodeId: string) => `${node(nodeId)}/bans`,
  liftSharedSSH: (ip: string, nodeId?: string) =>
    `${nodeId ? `${node(nodeId)}/bans` : "/api/v1/bans"}/ssh/${encodeURIComponent(ip)}`,
  liftApp: (appId: string, ip: string, nodeId?: string) =>
    `${nodeId ? `${node(nodeId)}/bans` : "/api/v1/bans"}/apps/${encodeURIComponent(appId)}/${encodeURIComponent(ip)}`,
  unbanSSH: (nodeId: string, ip: string) =>
    `${sshProtection(nodeId)}/unban/${encodeURIComponent(ip)}`,
};

export const nodePaths = {
  sshProtection,
  /** GET the Nodes list, POST a Node to add. */
  nodes,
  /** GET one Node, DELETE (remove) it. */
  node,
  /** GET the selected Node's Local images. */
  images: (nodeId: string) => `${node(nodeId)}/images`,
  imageCleanup: `${nodes}/image-cleanup`,
  /** DELETE one Local image by its immutable ID. */
  image: (nodeId: string, imageId: string) =>
    `${node(nodeId)}/images/${encodeURIComponent(imageId)}`,
  /** GET what the Add Node form starts from: Pantalan's public key and the Node agent's address. */
  new: `${nodes}/new`,
  /** POST to set an added Node up again. */
  setup: (nodeId: string) => `${node(nodeId)}/setup`,
  /** A Node's setup log as Server-Sent Events. */
  setupStream: (nodeId: string) => `${node(nodeId)}/setup/stream`,
  /** GET a Node's SSH sign-in settings. */
  sshStatus: (nodeId: string) => `${node(nodeId)}/ssh`,
  /** GET a Node's Firewall. */
  firewall: (nodeId: string) => `${node(nodeId)}/firewall`,
  dockerProtection: (nodeId: string) => `${node(nodeId)}/firewall/docker-protection`,
  /** POST a port to open in it. */
  firewallRules: (nodeId: string) => `${node(nodeId)}/firewall/rules`,
  /** PUT or DELETE one of its rules. */
  firewallRule: (nodeId: string, ruleId: string) =>
    `${node(nodeId)}/firewall/rules/${encodeURIComponent(ruleId)}`,
  /** PUT an added App Node's Public IP. */
  publicIP: (nodeId: string) => `${node(nodeId)}/public-ip`,
  /** POST to start a Node refresh of the Build Node. */
  refresh: (nodeId: string) => `${node(nodeId)}/refresh`,
  /** GET an App Node's capacity and committed memory. */
  capacity: (nodeId: string) => `${node(nodeId)}/capacity`,
  /** GET a Node's Usage over range. */
  usage: (nodeId: string, range: string) =>
    `${node(nodeId)}/usage?range=${encodeURIComponent(range)}`,
};

const sshKeys = "/api/v1/ssh-keys";

export const sshKeyPaths = {
  /** GET the SSH keys setup can sign in with, Pantalan's first; POST a key to save. */
  keys: sshKeys,
  /** DELETE a saved SSH key. */
  key: (id: string) => `${sshKeys}/${encodeURIComponent(id)}`,
};

export const projectPaths = {
  /** GET the Projects list, POST a new Project. */
  projects,
  /** GET, PUT (rename) and DELETE one Project. */
  project,
  templateSetups,
  templateSetup: (projectId: string, setupId: string) =>
    `${templateSetups(projectId)}/${encodeURIComponent(setupId)}`,
};

export const appPaths = {
  volumeBackups: (appId: string) => `${app(appId)}/volume-backups`,
  volumeBackupSchedule: (appId: string) => `${app(appId)}/volume-backup-schedule`,
  volumeRestore: (appId: string) => `${app(appId)}/volume-restore`,
  /** GET the Apps list, POST a new App. */
  apps,
  /** GET, PUT (settings) and DELETE one App. */
  app,
  /** POST a move to another App Node. */
  move: (appId: string) => `${app(appId)}/move`,
  /** POST a Domain to the App. */
  domains: (appId: string) => `${app(appId)}/domains`,
  /** PATCH or DELETE one Domain of the App. */
  domain: (appId: string, hostname: string) =>
    `${app(appId)}/domains/${encodeURIComponent(hostname)}`,
  /** POST: request the Domain's failed Certificate again now. */
  certificateRetry: (appId: string, hostname: string) =>
    `${app(appId)}/domains/${encodeURIComponent(hostname)}/certificate/retry`,
  /** POST: replace the Domain's DNS records in conflict with Pantalan's A record. */
  dnsRecordReplace: (appId: string, hostname: string) =>
    `${app(appId)}/domains/${encodeURIComponent(hostname)}/dns-record/replace`,
  /** GET the App's Volumes with the storage each uses, POST a Volume. */
  volumes: (appId: string) => `${app(appId)}/volumes`,
  /** PATCH or DELETE one Volume of the App. */
  volume: (appId: string, volumeId: string) =>
    `${app(appId)}/volumes/${encodeURIComponent(volumeId)}`,
  /** GET and PUT the App's env vars as dotenv text. */
  env: (appId: string) => `${app(appId)}/env`,
  /** GET the App's Deployments, POST to deploy. */
  deployments,
  /** GET one Deployment of the App. */
  deployment,
  /** POST: a new Deployment of that Deployment's commit. */
  redeploy: (appId: string, deploymentId: string) => `${deployment(appId, deploymentId)}/redeploy`,
  rollback: (appId: string, deploymentId: string) => `${deployment(appId, deploymentId)}/rollback`,
  /** POST: cancels that Deployment while it's queued or building. */
  cancel: (appId: string, deploymentId: string) => `${deployment(appId, deploymentId)}/cancel`,
  /** The whole Deployment Log as plain text. */
  deploymentLog,
  /** The Deployment Log as Server-Sent Events. */
  deploymentLogStream: (appId: string, deploymentId: string) =>
    `${deploymentLog(appId, deploymentId)}/stream`,
  /** The App Log as Server-Sent Events. */
  appLogStream: (appId: string) => `${app(appId)}/log/stream`,
  /** GET recent HTTP responses and PUT the capture preference. */
  httpAccessLog: (appId: string) => `${app(appId)}/http-access-log`,
  /** GET the memory and CPU of the App's live container. */
  stats: (appId: string) => `${app(appId)}/stats`,
  /** GET the App's Usage history over a range, a UsageRangeName. */
  usage: (appId: string, range: string) => `${app(appId)}/usage?range=${encodeURIComponent(range)}`,
  /** DELETE the App's out-of-memory notice. */
  outOfMemory: (appId: string) => `${app(appId)}/out-of-memory`,
  /** POST: stop, start or restart the App's live container. */
  action: (appId: string, action: StateAction) => `${app(appId)}/${action}`,
};

export const backupDestinationPath = "/api/v1/backup-destination";
export const installationBackupKeysPath = "/api/v1/installation-backup-keys";
export const installationBackupsPath = "/api/v1/installation-backups";
export const installationBackupVerificationPath = "/api/v1/installation-backup-verification";

const databases = "/api/v1/databases";
const database = (id: string) => `${databases}/${encodeURIComponent(id)}`;

export const databasePaths = {
  /** GET the Databases list (?project_id= for one Project's), POST a new Database. */
  databases,
  /** GET and DELETE one Database. */
  database,
  /** GET the Database's password and connection URL. */
  connection: (id: string) => `${database(id)}/connection`,
  /** GET how many bytes the Database's data takes. */
  storage: (id: string) => `${database(id)}/storage`,
  /** GET the running Database's memory and CPU. */
  stats: (id: string) => `${database(id)}/stats`,
  /** GET the Database's Usage history over a range, a UsageRangeName. */
  usage: (id: string, range: string) => `${database(id)}/usage?range=${encodeURIComponent(range)}`,
  /** DELETE the Database's out-of-memory notice. */
  outOfMemory: (id: string) => `${database(id)}/out-of-memory`,
  /** DELETE why the Database's last restore failed. */
  restoreError: (id: string) => `${database(id)}/restore-error`,
  /** PUT another Size for the Database. */
  size: (id: string) => `${database(id)}/size`,
  /** POST a new password for the running Database. */
  password: (id: string) => `${database(id)}/password`,
  /** POST to stop, start or restart the Database. */
  action: (id: string, action: StateAction) => `${database(id)}/${action}`,
  /** The Database Log as Server-Sent Events. */
  logStream: (id: string) => `${database(id)}/log/stream`,
  /** A page that redirects to the Database's admin tool, on the Dashboard's second port. */
  adminTool: (id: string) => `${database(id)}/admin-tool`,
  /** PUT the daily Backup switch and how many scheduled Backups are kept. */
  backupSchedule: (id: string) => `${database(id)}/backup-schedule`,
  /** GET the Database's Backups, POST to take one now. */
  backups: (id: string) => `${database(id)}/backups`,
  /** DELETE one Backup. */
  backup: (id: string, backupId: string) =>
    `${database(id)}/backups/${encodeURIComponent(backupId)}`,
  /** POST to restore one Backup into its Database. */
  restore: (id: string, backupId: string) =>
    `${database(id)}/backups/${encodeURIComponent(backupId)}/restore`,
  /** POST to restore a Database from an exact S3 object. */
  restoreS3: (id: string) => `${database(id)}/backups/restore-s3`,
  /** GET one Backup's file, as stored. */
  backupDownload: (id: string, backupId: string) =>
    `${database(id)}/backups/${encodeURIComponent(backupId)}/download`,
};

const connections = "/api/v1/github-connections";

export const githubPaths = {
  /** GET the GitHub Connections, POST GitHub's code and state to save one. */
  connections,
  /** POST: a manifest for a new GitHub App, and the GitHub address to post it to. */
  manifests: `${connections}/manifests`,
  /** DELETE one Connection. */
  connection: (id: string) => `${connections}/${encodeURIComponent(id)}`,
  /** PUT where the Connection's App sends pushes. */
  webhookURL: (id: string) => `${connections}/${encodeURIComponent(id)}/webhook-url`,
  /** GET the repos a Connection reads, as GitHub has them now. */
  repositories: (id: string) => `${connections}/${encodeURIComponent(id)}/repositories`,
  /** GET the branches of a repo ("owner/repo") a Connection reads. */
  branches: (id: string, fullName: string) =>
    `${connections}/${encodeURIComponent(id)}/repositories/${fullName
      .split("/")
      .map(encodeURIComponent)
      .join("/")}/branches`,
};

const notifications = "/api/v1/notifications";

/** GET the running Release and whether this install can Upgrade, POST to Upgrade to the newest Release. */
export const upgradePath = "/api/v1/upgrade";
/** POST: check for a newer Release now. */
export const upgradeCheckPath = "/api/v1/upgrade/check";
/** PUT: turn automatic Upgrades on or off. */
export const upgradeAutomaticPath = "/api/v1/upgrade/automatic";
export const upgradeResumePath = "/api/v1/upgrade/automatic/resume";

export const notificationPaths = {
  /** GET the Notifications, newest first. */
  notifications,
  /** GET how many are unseen. */
  unseen: `${notifications}/unseen`,
  /** POST: mark the shown ones seen. */
  seen: `${notifications}/seen`,
  /** POST: clear the named Notifications. */
  clear: `${notifications}/clear`,
  /** GET a Server-Sent Event stream: a NotificationsChanged event each time they change. */
  stream: `${notifications}/stream`,
  /** GET the Notification Webhook's host, PUT its URL ("" turns it off). */
  webhook: `${notifications}/webhook`,
  /** POST: send a test message to the Notification Webhook. */
  webhookTest: `${notifications}/webhook/test`,
};

const dashboardDomain = "/api/v1/dashboard-domain";

export const dashboardDomainPaths = {
  /** GET the Dashboard Domain, PUT one to set, DELETE to remove it. */
  dashboardDomain,
  /** POST: request its failed Certificate again now. */
  certificateRetry: `${dashboardDomain}/certificate/retry`,
};

const cloudflareConnection = "/api/v1/cloudflare-connection";

export const cloudflarePaths = {
  /** GET the Cloudflare Connection, PUT a token to save or replace it, DELETE to remove it. */
  connection: cloudflareConnection,
  /** POST a token: what Cloudflare says it can do, saving nothing. */
  check: `${cloudflareConnection}/check`,
  /** POST to refresh the zones and permissions of the saved token. */
  refresh: `${cloudflareConnection}/refresh`,
};

const zoneRecords = (zone: string) => `/api/v1/zones/${encodeURIComponent(zone)}/records`;

export const zonePaths = {
  /** GET a Zone's DNS records, read from Cloudflare; POST one to add it. */
  records: zoneRecords,
  /** PUT a record to change it, DELETE to delete it. */
  record: (zone: string, id: string) => `${zoneRecords(zone)}/${encodeURIComponent(id)}`,
};
