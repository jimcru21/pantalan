// The Nodes list (GET /api/v1/nodes), polled at the Node overview's
// cadence so its readings agree with the Overview's, and one Node's page.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import { retryUnlessAnswered } from "@/api/apps";
import type {
  DockerProtectionChange,
  Firewall,
  ImageCleanup,
  LocalImageInventory,
  Node,
  NodeCapacity,
  PortRule,
  SSHStatus,
} from "@/api/generated/domain";
import type {
  AddNode,
  DeleteLocalImage,
  FirewallSwitch,
  NewBuildNode,
  NodeDetail,
  NodeListItem,
  NodeSettings,
  NodeUsage,
  SetImageCleanup,
  SetNodePublicIP,
} from "@/api/generated/httpapi";
import { nodePaths } from "@/api/paths";
import { useKeptError } from "@/api/read";

/** Every Node with its role, status and current readings, every 5 s. No retries: the next poll is the retry. */
export function useNodes() {
  return useKeptError(
    useQuery({
      queryKey: ["nodes"],
      queryFn: () => request<NodeListItem[]>(nodePaths.nodes),
      refetchInterval: 5_000,
      retry: false,
    }),
  );
}

export function useAppNodeChoice(chosen: string | undefined, exclude?: string) {
  const nodes = useNodes();
  const options = nodes.data?.filter((node) => node.can_place_app && node.id !== exclude) ?? [];
  const selected = chosen ?? (exclude === undefined && options.length === 1 ? options[0]?.id : "");
  const nodeId = options.find((node) => node.id === selected)?.id ?? "";
  const placeholder =
    nodes.error && !nodes.data
      ? "Couldn't read the App Nodes"
      : !nodes.data
        ? "Reading the App Nodes…"
        : options.length
          ? "Choose an App Node"
          : "No App Nodes can be reached";
  return { nodes, options, nodeId, placeholder };
}

export const nodeCapacityKey = (nodeId: string) => ["nodes", nodeId, "capacity"] as const;

export function useAppNodeCapacity(nodeId: string) {
  return useQuery({
    queryKey: nodeCapacityKey(nodeId),
    queryFn: () => request<NodeCapacity>(nodePaths.capacity(nodeId)),
    enabled: nodeId !== "",
    retry: retryUnlessAnswered,
  });
}

export function useNodeSSHStatus(nodeId: string, enabled = true) {
  return useQuery({
    queryKey: ["nodes", nodeId, "ssh"],
    enabled,
    queryFn: () => request<SSHStatus>(nodePaths.sshStatus(nodeId)),
    refetchOnWindowFocus: "always",
    refetchInterval: 15_000,
    retry: false,
  });
}

/** One Node with its Docker version, every 5 s. No retries: the next poll is the retry. */
export function useNodeDetail(nodeId: string) {
  return useKeptError(
    useQuery({
      queryKey: ["nodes", nodeId],
      queryFn: () => request<NodeDetail>(nodePaths.node(nodeId)),
      refetchInterval: 5_000,
      retry: false,
    }),
  );
}

const imageCleanupKey = ["image-cleanup"];

export function useImageCleanup() {
  return useKeptError(
    useQuery({
      queryKey: imageCleanupKey,
      queryFn: ({ signal }) => request<ImageCleanup>(nodePaths.imageCleanup, { signal }),
      refetchInterval: 5_000,
      retry: false,
    }),
  );
}

export function useSetImageCleanup() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (enabled: boolean) =>
      request<ImageCleanup>(nodePaths.imageCleanup, {
        method: "PUT",
        json: { enabled } satisfies SetImageCleanup,
      }),
    onSuccess: async (state) => {
      await client.cancelQueries({ queryKey: imageCleanupKey });
      client.setQueryData(imageCleanupKey, state);
    },
  });
}

const nodeImagesKey = (nodeId: string) => ["nodes", nodeId, "images"] as const;

export function useNodeImages(nodeId: string) {
  return useQuery({
    queryKey: nodeImagesKey(nodeId),
    queryFn: ({ signal }) => request<LocalImageInventory>(nodePaths.images(nodeId), { signal }),
    refetchOnWindowFocus: "always",
    retry: false,
  });
}

export function useDeleteLocalImage(nodeId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, ...confirmation }: { id: string } & DeleteLocalImage) =>
      request<void>(nodePaths.image(nodeId, id), { method: "DELETE", json: confirmation }),
    onSettled: () => client.invalidateQueries({ queryKey: nodeImagesKey(nodeId) }),
  });
}

/**
 * A Node's Firewall, read from the Node when shown and when the browser tab
 * comes back. Changes refresh it when they finish.
 */
export function useNodeFirewall(nodeId: string) {
  return useQuery({
    queryKey: ["nodes", nodeId, "firewall"],
    queryFn: () => request<Firewall>(nodePaths.firewall(nodeId)),
    refetchInterval: (query) => (query.state.data?.docker_protection?.enabled ? 5000 : false),
    refetchOnWindowFocus: "always",
    retry: false,
  });
}

/**
 * PUT /api/v1/nodes/:id/firewall: waits until the switch has finished.
 */
export function useTurnFirewall(nodeId: string) {
  return useFirewallChange(nodeId, (on: boolean) =>
    request<void>(nodePaths.firewall(nodeId), {
      method: "PUT",
      json: { on } satisfies FirewallSwitch,
    }),
  );
}

export function useChangeDockerProtection(nodeId: string) {
  return useFirewallChange(nodeId, (change: DockerProtectionChange) =>
    request<void>(nodePaths.dockerProtection(nodeId), { method: "PUT", json: change }),
  );
}

/**
 * POST /api/v1/nodes/:id/firewall/rules: opens a port. A refusal is an
 * ApiError whose `field` is "port", "protocol", "source" or "note".
 */
export function useOpenPort(nodeId: string) {
  return useFirewallChange(nodeId, (port: PortRule) =>
    request<void>(nodePaths.firewallRules(nodeId), { method: "POST", json: port }),
  );
}

/** PUT /api/v1/nodes/:id/firewall/rules/:rule: edits a simple rule. Refused as useOpenPort is. */
export function useEditRule(nodeId: string) {
  return useFirewallChange(nodeId, ({ ruleId, port }: { ruleId: string; port: PortRule }) =>
    request<void>(nodePaths.firewallRule(nodeId, ruleId), { method: "PUT", json: port }),
  );
}

/** DELETE /api/v1/nodes/:id/firewall/rules/:rule: closes a rule by its ID. */
export function useCloseRule(nodeId: string) {
  return useFirewallChange(nodeId, (ruleId: string) =>
    request<void>(nodePaths.firewallRule(nodeId, ruleId), { method: "DELETE" }),
  );
}

/** A change to a Node's Firewall, which is read again after it, failed or not: a rule may be gone. */
function useFirewallChange<T>(nodeId: string, mutationFn: (change: T) => Promise<void>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn,
    onSettled: () => client.invalidateQueries({ queryKey: ["nodes", nodeId, "firewall"] }),
  });
}

/**
 * A Node's Usage over range, every minute, its memory_limit being its
 * memory, as the Overview's Usage tab has the first Node's.
 */
export function useNodeUsageOf(nodeId: string, range: string) {
  return useQuery({
    queryKey: ["nodes", nodeId, "usage", range],
    queryFn: () => request<NodeUsage>(nodePaths.usage(nodeId, range)),
    select: (u) => ({
      ...u,
      buckets: u.buckets.map((b) => ({ ...b, memory_limit: b.memory_total })),
    }),
    refetchInterval: 60_000,
  });
}

/**
 * DELETE /api/v1/nodes/:id: removes an added Node. Its queries are
 * dropped and the Nodes list refreshed once it is gone.
 */
export function useRemoveNode(nodeId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<void>(nodePaths.node(nodeId), { method: "DELETE" }),
    onSuccess: () => {
      client.removeQueries({ queryKey: ["nodes", nodeId] });
      void client.invalidateQueries({ queryKey: ["nodes"], exact: true });
    },
  });
}

/**
 * PUT /api/v1/nodes/:id: renames any Node, the one Pantalan is installed
 * on included. A name another Node has fails with an ApiError on field
 * "name". The Nodes and the Overview's Node are read again.
 */
export function useRenameNode(nodeId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (name: string) =>
      request<Node>(nodePaths.node(nodeId), {
        method: "PUT",
        json: { name } satisfies NodeSettings,
      }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ["nodes"] });
      void client.invalidateQueries({ queryKey: ["node"], exact: true });
    },
  });
}

/** What the Add Node form starts from: Pantalan's key and the Node agent's address. */
export function useNewBuildNode() {
  return useQuery({
    queryKey: ["nodes", "new"],
    queryFn: () => request<NewBuildNode>(nodePaths.new),
  });
}

/**
 * POST /api/v1/nodes: starts setting a Node up and resolves to the Node,
 * whose setup log then streams. A refused add fails with an ApiError,
 * whose `field` names the field it is about, if one.
 */
export function useAddNode() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (node: AddNode) => request<Node>(nodePaths.nodes, { method: "POST", json: node }),
    gcTime: 0, // its variables may hold a pasted private key: keep none once the form is gone
    onSuccess: () => void client.invalidateQueries({ queryKey: ["nodes"], exact: true }),
  });
}

/** POST /api/v1/nodes/{id}/setup: sets an added Node up again, as useAddNode adds one. */
export function useSetUpNodeAgain(nodeId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (node: AddNode) =>
      request<Node>(nodePaths.setup(nodeId), { method: "POST", json: node }),
    gcTime: 0, // its variables may hold a pasted private key
    onSuccess: () => void client.invalidateQueries({ queryKey: ["nodes"] }),
  });
}

/**
 * PUT /api/v1/nodes/{id}/public-ip: sets an added App Node's Public IP; ""
 * goes back to the one its Node agent reports. A refusal fails with an
 * ApiError about public_ip.
 */
export function useSetNodePublicIP(nodeId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (publicIP: string) =>
      request<NodeDetail>(nodePaths.publicIP(nodeId), {
        method: "PUT",
        json: { public_ip: publicIP } satisfies SetNodePublicIP,
      }),
    onSuccess: (node) => {
      client.setQueryData(["nodes", nodeId], node);
      void client.invalidateQueries({ queryKey: ["nodes"], exact: true });
    },
  });
}

/**
 * POST /api/v1/nodes/{id}/refresh: starts a Node refresh of the Build
 * Node and resolves to it, refreshing, before it ends. A refusal fails
 * with an ApiError saying why.
 */
export function useRefreshNode(nodeId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<NodeDetail>(nodePaths.refresh(nodeId), { method: "POST" }),
    onSuccess: (node) => client.setQueryData(["nodes", nodeId], node),
  });
}
