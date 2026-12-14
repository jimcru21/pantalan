import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { NotificationWebhook, Upgrade } from "@/api/generated/httpapi";
import { anUpgrade } from "@/test/fixtures";
import { json, type Api } from "@/test/network";
import { overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

function upgradeApi(upgrade: Upgrade): Api {
  return {
    ...overviewApi(),
    "GET /api/v1/upgrade": () => json<Upgrade>(upgrade),
    "GET /api/v1/notifications/webhook": () => json<NotificationWebhook>({ host: "" }),
  };
}

const devel = anUpgrade({ running: "(devel)", can_upgrade: false, cant_upgrade_reason: "devel" });
const twoHoursAgo = () => new Date(Date.now() - 2 * 3600_000).toISOString();
const newer = () =>
  anUpgrade({ running: "v1.2.0", latest: "v1.3.0", newer: true, checked_at: twoHoursAgo() });
const failed = () =>
  anUpgrade({
    running: "v1.2.0",
    checked_at: twoHoursAgo(),
    check_error:
      "github: GET /repos/jimcru21/pantalan/releases/latest: 403 API rate limit exceeded",
  });

describe("the running Release in the sidebar", () => {
  it("shows at the sidebar's foot, linking to Settings", async () => {
    renderApp("/", { api: upgradeApi(anUpgrade({ running: "v1.2.0" })) });

    const version = await screen.findByRole("link", { name: "Pantalan v1.2.0" });
    expect(version).toHaveTextContent("v1.2.0");
    expect(version).toHaveAttribute("href", "/settings");
  });

  it("stays reachable on the collapsed sidebar", async () => {
    const { user } = renderApp("/", { api: upgradeApi(anUpgrade({ running: "v1.2.0" })) });
    await user.click(await screen.findByRole("button", { name: "Collapse sidebar" }));

    expect(screen.getByRole("link", { name: "Pantalan v1.2.0" })).toHaveAttribute(
      "href",
      "/settings",
    );
  });

  it("shows (devel) for a development build", async () => {
    renderApp("/", { api: upgradeApi(devel) });

    expect(await screen.findByRole("link", { name: "Pantalan (devel)" })).toHaveTextContent(
      "(devel)",
    );
  });
});

describe("a newer Release in the sidebar", () => {
  it("shows vX.Y.Z available", async () => {
    renderApp("/", { api: upgradeApi(newer()) });

    const version = await screen.findByRole("link", { name: "Pantalan v1.2.0, v1.3.0 available" });
    expect(version).toHaveTextContent("v1.3.0 available");
    expect(version).toHaveAttribute("href", "/settings");
  });

  it("shows a dot when collapsed", async () => {
    const { user } = renderApp("/", { api: upgradeApi(newer()) });
    await user.click(await screen.findByRole("button", { name: "Collapse sidebar" }));

    const version = screen.getByRole("link", { name: "Pantalan v1.2.0, v1.3.0 available" });
    expect(version.querySelector(".newer-release-dot")).not.toBeNull();
  });

  it.each([
    ["up to date", () => anUpgrade({ latest: "v1.2.0", checked_at: twoHoursAgo() })],
    ["the check failed", failed],
  ])("shows no mark when %s", async (_, upgrade) => {
    const { user } = renderApp("/", { api: upgradeApi(upgrade()) });
    await user.click(await screen.findByRole("button", { name: "Collapse sidebar" }));

    const version = screen.getByRole("link", { name: "Pantalan v1.2.0" });
    expect(version).not.toHaveTextContent("available");
    expect(version.querySelector(".newer-release-dot")).toBeNull();
  });
});

describe("the Upgrades panel", () => {
  it("shows the newest Release, when Pantalan last checked and Check now", async () => {
    renderApp("/settings", { api: upgradeApi(newer()) });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(await within(panel).findByText("v1.3.0 available")).toBeInTheDocument();
    expect(panel).toHaveTextContent("Last checked2h ago");
    expect(within(panel).getByRole("button", { name: "Check now" })).toBeEnabled();
  });

  it("says the running Release is up to date", async () => {
    renderApp("/settings", {
      api: upgradeApi(anUpgrade({ latest: "v1.2.0", checked_at: twoHoursAgo() })),
    });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(await within(panel).findByText("v1.2.0, up to date")).toBeInTheDocument();
  });

  it("says Pantalan hasn't checked yet", async () => {
    renderApp("/settings", { api: upgradeApi(anUpgrade()) });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(await within(panel).findByText("Not checked yet")).toBeInTheDocument();
  });

  it("says why a check failed and when it tried", async () => {
    renderApp("/settings", { api: upgradeApi(failed()) });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(
      await within(panel).findByText(
        "Couldn't check: github: GET /repos/jimcru21/pantalan/releases/latest: 403 API rate limit exceeded",
      ),
    ).toBeInTheDocument();
    expect(panel).toHaveTextContent("Last checked2h ago");
  });

  it("checks now and shows what it found", async () => {
    const { user } = renderApp("/settings", {
      api: {
        ...upgradeApi(anUpgrade()),
        "POST /api/v1/upgrade/check": () => json<Upgrade>(newer()),
      },
    });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    await user.click(await within(panel).findByRole("button", { name: "Check now" }));

    expect(await within(panel).findByText("v1.3.0 available")).toBeInTheDocument();
    expect(
      await screen.findByRole("link", { name: "Pantalan v1.2.0, v1.3.0 available" }),
    ).toBeInTheDocument();
  });

  it("is on Settings, showing the running Release", async () => {
    renderApp("/settings", { api: upgradeApi(anUpgrade({ running: "v1.2.0" })) });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(await within(panel).findByText("v1.2.0")).toBeInTheDocument();
    expect(within(panel).queryByText(/can't be Upgraded/)).not.toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Notification Webhook" })).toBeInTheDocument();
  });

  it("says a development build can't be Upgraded", async () => {
    renderApp("/settings", { api: upgradeApi(devel) });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(
      await within(panel).findByText("Development build: can't be Upgraded."),
    ).toBeInTheDocument();
    expect(within(panel).getByText("(devel)")).toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: "Check now" })).not.toBeInTheDocument();
  });
});
