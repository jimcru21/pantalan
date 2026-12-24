import { type QueryClient, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { retryUnlessAnswered } from "@/api/apps";
import { request } from "@/api/client";
import {
  type TemplateSetup,
  TemplateSetupPending,
  type TemplateSetupRecovery,
} from "@/api/generated/domain";
import type { ConfirmTemplateSetupRequest } from "@/api/generated/httpapi";
import { projectPaths } from "@/api/paths";

const listKey = (project: string) => ["template-setups", project] as const;
const setupKey = (project: string, id: string) => [...listKey(project), id] as const;

const attemptPrefix = (project: string) => `pantalan:template-setup:${project}:`;

export function pendingTemplateAttempts(project: string) {
  const prefix = attemptPrefix(project);
  return new Set(
    Object.keys(sessionStorage)
      .filter((key) => key.startsWith(prefix))
      .map((key) => sessionStorage.getItem(key)),
  );
}

export function rememberTemplateAttempt(project: string, slug: string) {
  const key = attemptPrefix(project) + slug;
  const attempt = sessionStorage.getItem(key) ?? crypto.randomUUID();
  sessionStorage.setItem(key, attempt);
  return attempt;
}

export function forgetTemplateAttempt(project: string, slug: string, id: string) {
  const key = attemptPrefix(project) + slug;
  if (sessionStorage.getItem(key) === id) sessionStorage.removeItem(key);
}

export function useTemplateSetups(project: string) {
  return useQuery({
    queryKey: listKey(project),
    queryFn: ({ signal }) =>
      request<TemplateSetup[]>(projectPaths.templateSetups(project), { signal }),
    retry: retryUnlessAnswered,
    refetchInterval: ({ state }) =>
      state.data?.some(({ status }) => status === TemplateSetupPending) ? 1000 : false,
  });
}

export function useTemplateSetup(project: string, id: string) {
  return useQuery({
    queryKey: setupKey(project, id),
    queryFn: ({ signal }) =>
      request<TemplateSetup>(projectPaths.templateSetup(project, id), { signal }),
    retry: retryUnlessAnswered,
    refetchInterval: ({ state }) => (state.data?.status === TemplateSetupPending ? 1000 : false),
  });
}

function saveSetup(client: QueryClient) {
  return async (setup: TemplateSetup) => {
    const queryKey = setupKey(setup.project_id, setup.id);
    await client.cancelQueries({ queryKey, exact: true });
    client.setQueryData(queryKey, setup);
    void client.invalidateQueries({ queryKey: listKey(setup.project_id), exact: true });
  };
}

export function useConfirmTemplateSetup(project: string) {
  const client = useQueryClient();
  // Neither the draft nor the one-time reply belongs in a Query or mutation cache.
  return async (id: string, json: ConfirmTemplateSetupRequest, signal: AbortSignal) => {
    const { recovery, ...setup } = await request<
      TemplateSetup & { recovery?: TemplateSetupRecovery[] }
    >(projectPaths.templateSetup(project, id), { method: "PUT", json, signal, cache: "no-store" });
    await saveSetup(client)(setup);
    return { setup, recovery };
  };
}

export function useChangeTemplateSetup(project: string, id: string, action: "resume" | "abandon") {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () =>
      request<TemplateSetup>(`${projectPaths.templateSetup(project, id)}/${action}`, {
        method: "POST",
      }),
    onSuccess: saveSetup(client),
  });
}
