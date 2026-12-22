// Node overview API fixtures, typed by the generated types (see
// fixtures.ts): GET /api/v1/node and its tabs' endpoints.
import type {
  AppListItem,
  NodeContainer,
  Node,
  NodeDockerInfo,
  NodeEvent,
  NodeEventLog,
  NodeDetail,
  NodeImage,
  NodeListItem,
} from "@/api/generated/httpapi";
import {
  SSHProtectionUnavailable,
  SSHUnavailable,
  type ImageCleanup,
  type Project,
  type SSHProtection,
  type SSHStatus,
} from "@/api/generated/domain";
import { aProject } from "./fixtures";
import { json, type Api } from "./network";

export const MiB = 2 ** 20;
const GiB = 2 ** 30;

export const imageCleanupApi = {
  "GET /api/v1/nodes/image-cleanup": () => json<ImageCleanup>({ enabled: false, outcomes: {} }),
};

/** A healthy Node with a host reading and Docker up. */
export function aNode(fields: Partial<Node> = {}): Node {
  return {
    name: "node-1",
    ip: "203.0.113.10",
    arch: "amd64",
    status: { level: "ok", reasons: ["Healthy"] },
    host: {
      hostname: "node-1",
      os: "Linux 6.12.38",
      uptime_seconds: ((12 * 24 + 4) * 60 + 17) * 60 + 42,
      load: [0.42, 0.38, 0.31],
      cpu: { ratio: 0.3, history: [0.1, 0.2, 0.3] },
      memory: {
        total: 8 * GiB,
        available: 2 * GiB,
        used: 6 * GiB,
        swap_total: 2 * GiB,
        swap_used: 0,
        history: [0.7, 0.75],
      },
      pantalan: {
        memory_used: 182 * MiB,
        memory_history: [180 * MiB, 182 * MiB],
        cpu_ratio: 0.014,
        cpu_history: [0.01, 0.012, 0.014],
      },
      disks: [
        { path: "/var/lib/docker", total: 100 * GiB, free: 25 * GiB },
        { path: "/", total: 40 * GiB, free: 30 * GiB },
      ],
    },
    docker: {
      reachable: true,
      version: "29.1.3",
      containers: { running: 3, total: 4, unhealthy: 0 },
    },
    ...fields,
  };
}

/** The Nodes list's entry for the Node Pantalan is installed on, read as aNode reads it. */
export function anAppNode(fields: Partial<NodeListItem> = {}): NodeListItem {
  const { status, host } = aNode();
  return {
    id: "node",
    role: "app",
    can_place_app: true,
    name: "node-1",
    hostname: "node-1",
    status,
    host,
    ...fields,
  };
}

/** A Build Node Pantalan added, ready, as GET /api/v1/nodes/{id} has it. */
export function anAddedNode(fields: Partial<NodeDetail> = {}): NodeDetail {
  return {
    id: "b1",
    role: "build",
    name: "build-1",
    hostname: "build-1",
    status: { level: "ok", reasons: ["Healthy"] },
    ...fields,
  };
}

/** The same Node while Docker can't be read. */
export function aNodeWithDockerDown(
  reason = "dial unix /var/run/docker.sock: connect: no such file",
): Node {
  return aNode({
    status: { level: "down", reasons: [`Docker unreachable: ${reason}`] },
    docker: { reachable: false, error: reason },
  });
}

export function aContainer(fields: Partial<NodeContainer> = {}): NodeContainer {
  return {
    id: "c0ffee",
    name: "postgres",
    image: "postgres:17",
    created: "2026-11-01T09:00:00Z",
    state: "running",
    status: "Up 3 hours",
    ports: [{ private_port: 5432, type: "tcp" }],
    stats: { cpu: 0.125, memory_used: 256 * MiB, memory_limit: 8 * GiB },
    ...fields,
  };
}

export function anImage(fields: Partial<NodeImage> = {}): NodeImage {
  return {
    id: "sha256:1",
    tags: ["postgres:17"],
    size: 450 * MiB,
    created: "2026-10-20T12:00:00Z",
    in_use: true,
    ...fields,
  };
}

export function aDockerInfo(fields: Partial<NodeDockerInfo> = {}): NodeDockerInfo {
  const use = { total: 4, active: 2, size: 2 * GiB, reclaimable: GiB };
  return {
    version: "29.1.3",
    api_version: "1.47",
    min_api_version: "1.24",
    max_api_version: "1.52",
    driver: "overlay2",
    cgroup_version: "2",
    cgroup_driver: "systemd",
    root_dir: "/var/lib/docker",
    warnings: [],
    disk_usage: {
      images: use,
      containers: use,
      volumes: use,
      build_cache: use,
      at: "2026-11-09T10:00:00Z",
    },
    ...fields,
  };
}

export function anEvent(fields: Partial<NodeEvent> = {}): NodeEvent {
  return {
    time: "2026-11-09T10:15:30.123456789Z",
    container_id: "c0ffee",
    container: "postgres",
    image: "postgres:17",
    action: "start",
    gap_before: false,
    ...fields,
  };
}

export function anEventLog(fields: Partial<NodeEventLog> = {}): NodeEventLog {
  return { events: [anEvent()], ...fields };
}

export function inventoryPage<T>(items: T[], { page = 1, total = items.length } = {}) {
  return json({ items, page, total, page_size: 25 });
}

export function unavailableSSH(nodeId: string): Api {
  const path = `/api/v1/nodes/${nodeId}/ssh`;
  return {
    [`GET ${path}`]: () => json<SSHStatus>({ state: SSHUnavailable }),
    [`GET ${path}/protection`]: () => json<SSHProtection>({ state: SSHProtectionUnavailable }),
  };
}

export function overviewApi(): Api {
  return {
    "GET /api/v1/node": () => json<Node>(aNode()),
    "GET /api/v1/node/containers": () => inventoryPage([aContainer()]),
    "GET /api/v1/apps": () => json<AppListItem[]>([]),
    "GET /api/v1/projects": () => json<Project[]>([aProject()]),
  };
}

/** Docker's 503 for the overview's Docker reads while it is unreachable. */
export function dockerUnreachable(
  reason = "dial unix /var/run/docker.sock: connect: no such file",
) {
  return json({ error: `Docker unreachable: ${reason}` }, { status: 503 });
}
