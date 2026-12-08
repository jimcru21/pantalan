// The GitHub Connections API (/api/v1/github-connections), as TanStack
// queries and mutations.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type {
  ConnectGitHubRequest,
  GitHubConnection,
  GitHubManifestOffer,
  GitHubManifestRequest,
  GitHubWebhookURLRequest,
} from "@/api/generated/httpapi";
import { githubPaths } from "@/api/paths";

export const githubKeys = { list: ["github-connections"] as const };

/** Every GitHub Connection, each with its installation as GitHub has it now. */
export function useGitHubConnections() {
  return useQuery({
    queryKey: githubKeys.list,
    queryFn: () => request<GitHubConnection[]>(githubPaths.connections),
  });
}

/** POST a manifest request: resolves to the manifest and where to post it on GitHub. */
export function useGitHubManifest() {
  return useMutation({
    mutationFn: (req: GitHubManifestRequest) =>
      request<GitHubManifestOffer>(githubPaths.manifests, { method: "POST", json: req }),
  });
}

/** POST the code and state GitHub returned: saves the Connection. */
export function useConnectGitHub() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (req: ConnectGitHubRequest) =>
      request<GitHubConnection>(githubPaths.connections, { method: "POST", json: req }),
    onSuccess: () => void client.invalidateQueries({ queryKey: githubKeys.list }),
  });
}

/** PUT the Dashboard's address as where a Connection's App sends pushes. */
export function useSetWebhookURL(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (req: GitHubWebhookURLRequest) =>
      request<GitHubConnection>(githubPaths.webhookURL(id), { method: "PUT", json: req }),
    onSuccess: () => void client.invalidateQueries({ queryKey: githubKeys.list }),
  });
}

/** DELETE a Connection. The App stays on GitHub. */
export function useRemoveGitHubConnection() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => request<void>(githubPaths.connection(id), { method: "DELETE" }),
    onSuccess: (_, id) => {
      client.setQueryData<GitHubConnection[]>(githubKeys.list, (conns) =>
        conns?.filter((c) => c.id !== id),
      );
      void client.invalidateQueries({ queryKey: githubKeys.list });
    },
  });
}

/** Where the App's owner deletes it on GitHub: its settings' Advanced tab. */
export function deleteAppURL(conn: GitHubConnection): string {
  const slug = conn.app_url.split("/").pop() ?? "";
  const owner =
    conn.account_type === "Organization"
      ? `organizations/${encodeURIComponent(conn.account_name)}/`
      : "";
  return `https://github.com/${owner}settings/apps/${encodeURIComponent(slug)}/advanced`;
}
