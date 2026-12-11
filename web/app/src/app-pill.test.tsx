import { act, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Deployment, DeploymentStatus } from "@/api/generated/domain";
import type { App } from "@/api/generated/httpapi";
import { anAppListItem, appPageApi, appsListApi } from "@/test/app-fixtures";
import { aDeployment, anApp, aProject } from "@/test/fixtures";
import { json } from "@/test/network";
import { overviewApi } from "@/test/node-fixtures";
import { projectPageApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

// An App's pill, from its state, and beside it a newer Deployment's while
// one is live: the same in the App's header and in every list of Apps.

const labels = [
  "Not deployed",
  "Deploying",
  "Running",
  "Stopped",
  "Failed",
  "Queued",
  "Building",
  "Starting",
  "Live",
  "New Deployment: failed",
  "New Deployment: queued",
  "New Deployment: building",
];

/** Every pill label in el, sorted. */
const pills = (el: HTMLElement) =>
  labels
    .flatMap((l) =>
      within(el)
        .queryAllByText(l, { exact: true })
        .map(() => l),
    )
    .sort();

const cases: { state: App["state"]; newest?: DeploymentStatus; want: string[] }[] = [
  { state: "not_deployed", want: ["Not deployed"] },
  { state: "deploying", newest: "building", want: ["Deploying"] },
  { state: "failed", newest: "failed", want: ["Failed"] },
  { state: "running", newest: "live", want: ["Running"] },
  { state: "running", newest: "failed", want: ["Running", "New Deployment: failed"] },
  { state: "running", newest: "building", want: ["Running", "New Deployment: building"] },
  { state: "stopped", newest: "live", want: ["Stopped"] },
  { state: "stopped", newest: "queued", want: ["Stopped", "New Deployment: queued"] },
];

const app = anApp({ id: "app7", name: "shop" });
const live = aDeployment({ id: "dep-live", app_id: "app7", status: "live" });

/** The App's Deployments, newest first: the newest, after the live one when that isn't it. */
function deploymentsOf({ state, newest }: (typeof cases)[number]): Deployment[] {
  if (!newest) return [];
  const d = aDeployment({ id: "dep-new", app_id: "app7", status: newest });
  if (newest === "live") return [d];
  return state === "running" || state === "stopped" ? [d, live] : [d];
}

const listItem = (c: (typeof cases)[number]) =>
  anAppListItem({ ...app, state: c.state, latest_deployment: deploymentsOf(c)[0] });

describe("an App's pill", () => {
  it.each(cases)("in its header: $state, newest $newest", async (c) => {
    renderApp("/apps/app7", { api: appPageApi({ ...app, state: c.state }, deploymentsOf(c)) });

    const title = await screen.findByRole("heading", { level: 1, name: "shop" });
    await waitFor(() => expect(pills(title.parentElement!)).toEqual([...c.want].sort()));
  });

  it.each(cases)("in the Overview's App list: $state, newest $newest", async (c) => {
    renderApp("/", { api: { ...overviewApi(), ...appsListApi([listItem(c)]) } });

    const region = await screen.findByRole("region", { name: "Apps" });
    const row = await within(region).findByRole("row", { name: /shop/ });
    await waitFor(() => expect(pills(row)).toEqual([...c.want].sort()));
  });

  it.each(cases)("on its Project's App cards: $state, newest $newest", async (c) => {
    renderApp("/projects/p1", { api: projectPageApi(aProject(), [listItem(c)]) });

    const cards = await screen.findByRole("list", { name: "Apps" });
    const card = within(cards).getAllByRole("listitem")[0]!;
    expect(pills(card)).toEqual([...c.want].sort());
  });

  describe("once the first Deployment goes live", () => {
    afterEach(() => vi.useRealTimers());

    it("turns Running in the header without a reload", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      let current: { app: App; deployments: Deployment[] } = {
        app: { ...app, state: "deploying" },
        deployments: [aDeployment({ id: "dep1", app_id: "app7", status: "building" })],
      };
      const api = appPageApi(current.app, current.deployments);
      api["GET /api/v1/apps/app7"] = () => json<App>(current.app);
      api["GET /api/v1/apps/app7/deployments"] = () => json<Deployment[]>(current.deployments);
      renderApp("/apps/app7", { api });
      const title = await screen.findByRole("heading", { level: 1, name: "shop" });
      await waitFor(() => expect(pills(title.parentElement!)).toEqual(["Deploying"]));

      current = {
        app: { ...app, state: "running" },
        deployments: [aDeployment({ id: "dep1", app_id: "app7", status: "live" })],
      };
      await act(() => vi.advanceTimersByTimeAsync(2_000));

      await waitFor(() => expect(pills(title.parentElement!)).toEqual(["Running"]));
    });
  });
});
