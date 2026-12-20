import type { Node, NodeReason, StatusLevel } from "@/api/generated/httpapi";
import { nodeInventoryPath } from "@/lib/node-inventory";

type NodeIssue = { message: string; level: StatusLevel; to?: string; action?: string };

export function overviewNodeIssues(node: Node | undefined): NodeIssue[] {
  if (!node) return [];
  const { level, reasons, reason_details: details } = node.status;
  if (details) return details.map(nodeIssue);
  if (level === "ok" || level === "setting_up") return [];
  if (level === "off") {
    return node.host_error
      ? [
          nodeIssue({
            kind: "host_read",
            level: "warn",
            message: `Can't read the Node: ${node.host_error}`,
          }),
        ]
      : [];
  }

  // Compatibility with responses that predate reason_details. Recognize only the old API's messages.
  return reasons.map((message, index) => {
    if (/^Docker unreachable(?::|$)/.test(message)) {
      return nodeIssue({ message, level: "down", kind: "docker_unreachable" });
    }
    if (message === "Memory has under 10% available") {
      return nodeIssue({ message, level: "warn", kind: "memory" });
    }
    const disk = /^Disk (.+) has under 10% free$/.exec(message)?.[1];
    if (disk) return nodeIssue({ message, level: "warn", kind: "disk", resource: disk });
    const container = /^Container (.+) is (?:unhealthy|restarting)$/.exec(message)?.[1];
    if (container) {
      return nodeIssue({ message, level: "warn", kind: "container", resource: container });
    }
    if (message.startsWith("Docker: ")) {
      return nodeIssue({ message, level: "warn", kind: "docker_warning" });
    }
    if (message.startsWith("Can't read the Node")) {
      return nodeIssue({ message, level: "warn", kind: "host_read" });
    }
    return { message, level: level === "down" && index > 0 ? "warn" : level };
  });
}

function nodeIssue({ message, level, kind, resource }: NodeReason): NodeIssue {
  const usage = `${nodeInventoryPath}?tab=usage`;
  const docker = `${nodeInventoryPath}?tab=docker`;
  switch (kind) {
    case "docker_unreachable":
      return { message, level, to: docker, action: "Troubleshoot Docker" };
    case "docker_warning":
      return { message, level, to: docker, action: "View Docker" };
    case "host_read":
      return { message, level, to: usage, action: "View Node usage" };
    case "disk":
      return {
        message,
        level,
        to: resource ? `${usage}#disk-${encodeURIComponent(resource)}` : usage,
        action: "View disk usage",
      };
    case "memory":
      return { message, level, to: `${usage}#memory`, action: "View memory usage" };
    case "container": {
      const params = new URLSearchParams();
      if (resource) params.set("q", resource);
      params.set("state", "trouble");
      return {
        message,
        level,
        to: `${nodeInventoryPath}?${params}`,
        action: resource ? "View container" : "View containers in trouble",
      };
    }
    default:
      return { message, level };
  }
}
