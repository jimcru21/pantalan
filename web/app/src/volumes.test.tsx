import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Volume } from "@/api/generated/domain";
import type {
  AddVolumeRequest,
  App,
  AppVolume,
  ErrorResponse,
  UpdateVolumeRequest,
} from "@/api/generated/httpapi";
import { appPageApi } from "@/test/app-fixtures";
import { anApp } from "@/test/fixtures";
import { json, type Api } from "@/test/network";
import { renderApp } from "@/test/render";

const data: Volume = {
  id: "v1",
  path: "/data",
  removed: false,
  created_at: "2026-11-01T09:00:00Z",
};
const cache: Volume = {
  id: "v2",
  path: "/cache",
  removed: false,
  created_at: "2026-11-02T09:00:00Z",
};
const app = anApp({ id: "app7", name: "shop", volumes: [data, cache] });

// The App page of app, and its Volumes with the storage each uses.
function volumesApi(a = app, used: Record<string, number> = { v1: 2_621_440, v2: 0 }): Api {
  return {
    ...appPageApi(a),
    "GET /api/v1/apps/app7/volumes": () =>
      json<AppVolume[]>(a.volumes.map((v) => ({ ...v, storage_used: used[v.id] ?? 0 }))),
  };
}

describe("an App's Volumes tab", () => {
  it("sits between Domains and Settings, at its own address, with a count", async () => {
    const { user } = renderApp("/apps/app7", { api: volumesApi() });
    const tabs = within(await screen.findByRole("navigation", { name: "App" }));
    const names = tabs.getAllByRole("link").map((l) => l.textContent?.replace(/[\s\d]+$/, ""));
    expect(names.indexOf("Volumes")).toBeGreaterThan(names.indexOf("Domains"));
    expect(names.indexOf("Volumes")).toBeLessThan(names.indexOf("Settings"));

    await user.click(await tabs.findByRole("link", { name: "Volumes 2" }));

    expect(window.location.pathname).toBe("/apps/app7/volumes");
    expect(await screen.findByRole("region", { name: "Volumes" })).toBeInTheDocument();
  });

  it("lists each path with the storage it uses, and says how Volumes behave", async () => {
    renderApp("/apps/app7/volumes", { api: volumesApi() });

    const panel = await screen.findByRole("region", { name: "Volumes" });
    const rows = within(within(panel).getByRole("list", { name: "Volumes" })).getAllByRole(
      "listitem",
    );
    expect(rows.map((r) => within(r).getByText(/^\//).textContent)).toEqual(["/data", "/cache"]);
    expect(await within(rows[0]!).findByText("2.5 MiB")).toBeInTheDocument();
    expect(panel).toHaveTextContent(/next Deployment/);
    expect(panel).toHaveTextContent(/share/);
    expect(panel).toHaveTextContent(/image's files/);
    expect(panel).toHaveTextContent(/not backed up/);
  });

  it("says files are lost on the next Deployment when the App has no Volume", async () => {
    renderApp("/apps/app7/volumes", { api: volumesApi({ ...app, volumes: [] }) });

    const panel = await screen.findByRole("region", { name: "Volumes" });
    expect(panel).toHaveTextContent(/No Volumes/);
    expect(within(panel).queryByRole("list", { name: "Volumes" })).not.toBeInTheDocument();
  });

  it("adds a Volume", async () => {
    const added: Volume = {
      id: "v3",
      path: "/srv/uploads",
      removed: false,
      created_at: "2026-11-03T09:00:00Z",
    };
    const { user, calls } = renderApp("/apps/app7/volumes", {
      api: {
        ...volumesApi(),
        "POST /api/v1/apps/app7/volumes": () =>
          json<App>({ ...app, volumes: [data, cache, added] }, { status: 201 }),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Volumes" }));

    await user.type(p.getByLabelText("Path"), "/srv/uploads");
    await user.click(p.getByRole("button", { name: "Add Volume" }));

    expect(await p.findByText("/srv/uploads")).toBeInTheDocument();
    expect(p.getByLabelText("Path")).toHaveValue("");
    const post = calls.find((c) => c.method === "POST" && c.path === "/api/v1/apps/app7/volumes");
    expect(await post?.request.json()).toEqual({ path: "/srv/uploads" } satisfies AddVolumeRequest);
  });

  it("shows a refused path's error beside it, keeping what was typed", async () => {
    const { user } = renderApp("/apps/app7/volumes", {
      api: {
        ...volumesApi(),
        "POST /api/v1/apps/app7/volumes": () =>
          json<ErrorResponse>(
            { error: "path /data/x overlaps the App's Volume at /data", field: "path" },
            { status: 409 },
          ),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Volumes" }));
    const path = p.getByLabelText("Path");

    await user.type(path, "/data/x");
    await user.click(p.getByRole("button", { name: "Add Volume" }));

    expect(await p.findByText("path /data/x overlaps the App's Volume at /data")).toBeVisible();
    expect(path).toHaveAttribute("aria-invalid", "true");
    expect(path).toHaveFocus();
    expect(path).toHaveValue("/data/x");
  });

  it("moves a Volume to another path", async () => {
    const { user, calls } = renderApp("/apps/app7/volumes", {
      api: {
        ...volumesApi(),
        "PATCH /api/v1/apps/app7/volumes/v1": () =>
          json<App>({ ...app, volumes: [{ ...data, path: "/srv/data" }, cache] }),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Volumes" }));

    await user.click(p.getByRole("button", { name: "Edit /data" }));
    const dialog = within(screen.getByRole("dialog", { name: "Edit /data" }));
    expect(dialog.getByLabelText("Path")).toHaveAccessibleDescription(/next Deployment/);
    await user.clear(dialog.getByLabelText("Path"));
    await user.type(dialog.getByLabelText("Path"), "/srv/data");
    await user.click(dialog.getByRole("button", { name: "Save" }));

    expect(await p.findByText("/srv/data")).toBeInTheDocument();
    const patch = calls.find((c) => c.method === "PATCH");
    expect(await patch?.request.json()).toEqual({
      path: "/srv/data",
    } satisfies UpdateVolumeRequest);
  });

  it("removes a Volume once confirmed, and undoes the removal", async () => {
    let current = app;
    const { user, calls } = renderApp("/apps/app7/volumes", {
      api: {
        ...volumesApi(),
        "DELETE /api/v1/apps/app7/volumes/v1": () => {
          current = { ...app, volumes: [{ ...data, removed: true }, cache] };
          return json<App>(current);
        },
        "PATCH /api/v1/apps/app7/volumes/v1": () =>
          json<App>({ ...current, volumes: [data, cache] }),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Volumes" }));

    await user.click(p.getByRole("button", { name: "Remove /data" }));
    const dialog = screen.getByRole("dialog", { name: "Remove /data?" });
    expect(dialog).toHaveAccessibleDescription(/deleted/);
    await user.click(within(dialog).getByRole("button", { name: "Remove Volume" }));

    const undo = await p.findByRole("button", { name: "Undo removing /data" });
    expect(p.getAllByRole("listitem")[0]).toHaveTextContent(/next Deployment/);
    await user.click(undo);

    expect(await p.findByRole("button", { name: "Remove /data" })).toBeInTheDocument();
    const patch = calls.find((c) => c.method === "PATCH");
    expect(await patch?.request.json()).toEqual({ removed: false } satisfies UpdateVolumeRequest);
  });
});
