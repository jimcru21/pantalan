// An App's Volumes (under /api/v1/apps/{id}/volumes): read with the
// storage each uses, and added, changed and removed. Each change answers
// the App, which goes straight into the cache, and takes effect on the
// next Deployment. A refused path fails with an ApiError on field "path".
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import { appKeys, retryUnlessAnswered } from "@/api/apps";
import { cacheApp } from "@/api/app-mutations";
import type {
  AddVolumeRequest,
  App,
  AppVolume,
  UpdateVolumeRequest,
} from "@/api/generated/httpapi";
import { appPaths } from "@/api/paths";

/** The App's Volumes with the bytes each uses: slow to read, so once a minute. */
export function useVolumes(appId: string) {
  return useQuery({
    queryKey: appKeys.volumes(appId),
    queryFn: () => request<AppVolume[]>(appPaths.volumes(appId)),
    retry: retryUnlessAnswered,
    refetchInterval: 60_000,
  });
}

function useVolumeMutation<T>(appId: string, send: (arg: T) => Promise<App>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: send,
    onSuccess: (app) => {
      cacheApp(client, app);
      void client.invalidateQueries({ queryKey: appKeys.volumes(appId) });
    },
  });
}

/** Adds a Volume, which the next Deployment mounts. */
export function useAddVolume(appId: string) {
  return useVolumeMutation(appId, (json: AddVolumeRequest) =>
    request<App>(appPaths.volumes(appId), { method: "POST", json }),
  );
}

/** Moves a Volume to another `path`, or undoes its removal with `removed: false`. */
export function useUpdateVolume(appId: string) {
  return useVolumeMutation(appId, ({ id, ...json }: UpdateVolumeRequest & { id: string }) =>
    request<App>(appPaths.volume(appId, id), { method: "PATCH", json }),
  );
}

/** Removes a Volume: its files are deleted once the next Deployment is live. */
export function useRemoveVolume(appId: string) {
  return useVolumeMutation(appId, (id: string) =>
    request<App>(appPaths.volume(appId, id), { method: "DELETE" }),
  );
}
