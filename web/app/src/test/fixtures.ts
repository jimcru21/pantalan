// API fixtures, typed by the types generated from the Go structs: a field
// renamed in Go breaks these at the type check, not at runtime.
import {
  DefaultUploadLimitMB,
  type Deployment,
  type Domain,
  type Project,
} from "@/api/generated/domain";
import type { App, Database, GitHubConnection, LoginInfo, Upgrade } from "@/api/generated/httpapi";

export function aLoginInfo(fields: Partial<LoginInfo> = {}): LoginInfo {
  return {
    hostname: "node-1",
    address: "203.0.113.7:8443",
    admin_exists: true,
    ...fields,
  };
}

export function anUpgrade(fields: Partial<Upgrade> = {}): Upgrade {
  return {
    running: "v1.2.0",
    can_upgrade: true,
    cant_upgrade_reason: "",
    latest: "",
    newer: false,
    check_error: "",
    state: "idle",
    automatic: false,
    ...fields,
  };
}

export function anApp(fields: Partial<App> = {}): App {
  return {
    id: "app1",
    project_id: "p1",
    node_id: "node",
    name: "hello",
    internal_name: "hello",
    repo_url: "https://github.com/example/hello.git",
    branch: "main",
    build_type: "dockerfile",
    image: "",
    registry_username: "",
    domains: [aDomain()],
    volumes: [],
    port: 8080,
    dockerfile_path: "",
    docker_context: "",
    build_stage: "",
    cpu_limit: null,
    memory_limit_mb: null,
    env_names: [],
    state: "running",
    created_at: "2026-11-01T09:00:00Z",
    ...fields,
  };
}

/** An App read, with its current Deployment facts from newest-first rows. */
export function appWithDeployments(app: App, rows: Deployment[]): App {
  return {
    ...app,
    serving_public_ip: app.serving_public_ip ?? app.public_ip,
    deployment_summary: {
      recent: rows.slice(0, 3),
      live: rows.find((d) => d.status === "live"),
      active: rows.filter(
        (d) => d.status === "queued" || d.status === "building" || d.status === "starting",
      ),
      total: rows.length,
    },
  };
}

export function aDatabase(fields: Partial<Database> = {}): Database {
  return {
    id: "db1",
    project_id: "p1",
    node_id: "node",
    name: "main-db",
    internal_name: "main-db",
    engine: "postgresql",
    version: "19",
    size: "small",
    username: "shop",
    database_name: "app",
    state: "running",
    daily_backups: true,
    keep_backups: 7,
    created_at: "2026-11-01T09:00:00Z",
    ...fields,
  };
}

export function aRedisDatabase(fields: Partial<Database> = {}): Database {
  return aDatabase({
    engine: "redis",
    version: "8.12",
    username: "",
    database_name: "",
    persistence: true,
    daily_backups: false,
    ...fields,
  });
}

export function aDomain(fields: Partial<Domain> = {}): Domain {
  return {
    hostname: "hello.example.com",
    enabled: true,
    certificate_authority: "letsencrypt",
    certificate: { status: "none" },
    dns_record: { status: "manual" },
    created_at: "2026-11-01T09:00:00Z",
    ...fields,
  };
}

export function aProject(fields: Partial<Project> = {}): Project {
  return {
    id: "p1",
    name: "Shop",
    created_at: "2026-11-01T08:00:00Z",
    node_id: "node",
    upload_limit_mb: DefaultUploadLimitMB,
    ...fields,
  };
}

export function aDeployment(fields: Partial<Deployment> = {}): Deployment {
  return {
    id: "dep1",
    app_id: "app1",
    ref: "main",
    commit: "0123456789abcdef0123456789abcdef01234567",
    image: "pantalan/hello:0123456",
    status: "live",
    build_type: "dockerfile",
    created_at: "2026-11-01T09:01:00Z",
    finished_at: "2026-11-01T09:02:00Z",
    ...fields,
  };
}

export function aGitHubConnection(fields: Partial<GitHubConnection> = {}): GitHubConnection {
  return {
    id: "conn1",
    account_name: "acme",
    account_type: "Organization",
    app_id: 42,
    app_url: "https://github.com/apps/pantalan-node-1-ab2c",
    installation_id: 7,
    installation_url: "https://github.com/organizations/acme/settings/installations/7",
    repositories_url: "https://github.com/organizations/acme/settings/installations/7",
    webhook_url: "https://203.0.113.7:8443/webhooks/github",
    created_at: "2026-11-01T09:00:00Z",
    ...fields,
  };
}
