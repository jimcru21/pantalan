// The SSH keys setup signs in to a server with (GET /api/v1/ssh-keys):
// Pantalan's own first, then the ones the Admin saved.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { SSHKey } from "@/api/generated/domain";
import type { SaveSSHKey } from "@/api/generated/httpapi";
import { sshKeyPaths } from "@/api/paths";

const keys = ["ssh-keys"];

/** Every SSH key setup can sign in with, Pantalan's first. */
export function useSSHKeys() {
  return useQuery({ queryKey: keys, queryFn: () => request<SSHKey[]>(sshKeyPaths.keys) });
}

/**
 * POST /api/v1/ssh-keys: saves a private key under a name. A refusal is an
 * ApiError whose `field` is "name" or "private_key".
 */
export function useSaveSSHKey() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (key: SaveSSHKey) =>
      request<SSHKey>(sshKeyPaths.keys, { method: "POST", json: key }),
    gcTime: 0, // its variables hold a private key: keep none once the form is gone
    onSuccess: () => void client.invalidateQueries({ queryKey: keys }),
  });
}

/** DELETE /api/v1/ssh-keys/:id: deletes a saved key. */
export function useDeleteSSHKey(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<void>(sshKeyPaths.key(id), { method: "DELETE" }),
    onSuccess: () => void client.invalidateQueries({ queryKey: keys }),
  });
}
