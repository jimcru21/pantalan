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

describe("the Upgrades panel", () => {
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
  });
});
