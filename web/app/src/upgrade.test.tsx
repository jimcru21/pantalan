import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { NotificationWebhook, Upgrade } from "@/api/generated/httpapi";
import { reloadPage } from "@/lib/reload";
import { anUpgrade } from "@/test/fixtures";
import { json, status, type Api } from "@/test/network";
import { overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

vi.mock("@/lib/reload", () => ({ reloadPage: vi.fn() }));

function upgradeApi(upgrade: Upgrade): Api {
  return {
    ...overviewApi(),
    "GET /api/v1/upgrade": () => json<Upgrade>(upgrade),
    "GET /api/v1/notifications/webhook": () => json<NotificationWebhook>({ host: "" }),
  };
}

// The pending route has its own banner and timer; wait for the banner that stays mounted.
function banner(title: string) {
  return waitFor(() => {
    const main = within(screen.getByRole("main"));
    expect(main.getByRole("heading", { level: 1, name: title })).toBeVisible();
    expect(main.queryByText("Reading this page…")).not.toBeInTheDocument();
    return main.getByRole("status", { name: "Upgrade" });
  });
}

const devel = anUpgrade({ running: "(devel)", can_upgrade: false, cant_upgrade_reason: "devel" });
const twoHoursAgo = () => new Date(Date.now() - 2 * 3600_000).toISOString();
const newer = () =>
  anUpgrade({ running: "v1.2.0", latest: "v1.3.0", newer: true, checked_at: twoHoursAgo() });
const failed = () =>
  anUpgrade({
    running: "v1.2.0",
    checked_at: twoHoursAgo(),
    check_error: "github: GET /repos/jimcru21/pantalan/releases: 403 API rate limit exceeded",
  });

describe("the sidebar update notice", () => {
  it("links to the full running Release in Settings from the collapsed rail", async () => {
    const running = "v1.2.0-0.20261225005000-123456789abc";
    const { user } = renderApp("/", { api: upgradeApi({ ...newer(), running }) });
    const sidebar = within(screen.getByRole("complementary"));

    const notice = await sidebar.findByRole("link", { name: "Update available" });
    expect(notice).toHaveAttribute("href", "/settings#upgrades");
    expect(screen.getByRole("complementary")).not.toHaveTextContent(running);

    await user.click(sidebar.getByRole("button", { name: "Collapse sidebar" }));
    await user.click(sidebar.getByRole("link", { name: "Update available" }));
    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(await within(panel).findByText(running)).toBeInTheDocument();
  });

  it.each([
    ["up to date", () => anUpgrade({ latest: "v1.2.0", checked_at: twoHoursAgo() })],
    ["not checked yet", () => anUpgrade()],
    ["the check failed", failed],
    ["a development build", () => devel],
  ])("shows neither a notice nor a version in the sidebar when %s", async (_, upgrade) => {
    const release = upgrade();
    renderApp("/settings", { api: upgradeApi(release) });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    await within(panel).findAllByText(release.running);
    const sidebar = screen.getByRole("complementary");
    expect(within(sidebar).queryByRole("link", { name: "Update available" })).toBeNull();
    expect(sidebar).not.toHaveTextContent(release.running);
  });
});

describe("the Upgrades panel", () => {
  it("offers the next supported Release and shows the remaining hops", async () => {
    renderApp("/settings", {
      api: upgradeApi({ ...newer(), upgrade_path: ["v1.3.0", "v1.4.0", "v1.5.0"] }),
    });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(await within(panel).findByRole("button", { name: "Upgrade to v1.3.0" })).toBeEnabled();
    expect(panel).toHaveTextContent("Next Upgradev1.3.0 available");
    expect(panel).toHaveTextContent("Thenv1.4.0, v1.5.0");
    expect(panel).toHaveTextContent("Last checked2h ago");
    expect(within(panel).getByRole("button", { name: "Check now" })).toBeEnabled();
  });

  it("shows a queued deferral and its remediation without marking an Upgrade failed", async () => {
    const message = "Capture and verify a new Installation Backup.";
    renderApp("/settings", {
      api: upgradeApi({
        ...newer(),
        automatic: true,
        blocker: { reason: "receipt_expired", message },
        last_upgrade: {
          started_at: twoHoursAgo(),
          ended_at: twoHoursAgo(),
          from: "v1.2.0",
          to: "v1.3.0",
          ok: false,
          deferred: "receipt_expired",
          error: message,
          step: "",
          log: "",
        },
      }),
    });

    const panel = within(await screen.findByRole("region", { name: "Upgrades" }));
    expect(await panel.findByText(/Upgrade deferred/)).toBeVisible();
    expect(panel.getByText(message)).toBeVisible();
    expect(panel.getByRole("link", { name: "Installation Backup verification" })).toHaveAttribute(
      "href",
      "/settings#installation-backup-verification",
    );
    expect(panel.getByRole("switch", { name: "Automatic Upgrades" })).toBeChecked();
    expect(panel.queryByRole("button", { name: /Upgrade to|Upgrade again/ })).toBeNull();
    expect(panel.queryByText(/failed|Nothing was rolled back/)).toBeNull();
  });

  it("explains an unreachable Release without offering an Upgrade", async () => {
    const path_error = "No supported Upgrade path from v1.2.0 to a newer Release.";
    renderApp("/settings", {
      api: upgradeApi(anUpgrade({ latest: "v1.4.0", checked_at: twoHoursAgo(), path_error })),
    });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(await within(panel).findByText(path_error)).toBeVisible();
    expect(within(panel).queryByRole("button", { name: /Upgrade to/ })).toBeNull();
    expect(within(panel).queryByText(/up to date/i)).toBeNull();
  });

  it("says the running Release is up to date", async () => {
    renderApp("/settings", {
      api: upgradeApi(anUpgrade({ latest: "v1.2.0", checked_at: twoHoursAgo() })),
    });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(await within(panel).findByText("Up to date")).toBeInTheDocument();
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
      await within(panel).findByText("GitHub's API rate limit was reached. Check again later."),
    ).toBeInTheDocument();
    expect(
      within(panel).getByText(
        "github: GET /repos/jimcru21/pantalan/releases: 403 API rate limit exceeded",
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

    expect(await within(panel).findByRole("status")).toHaveTextContent(
      "Checked just now: v1.3.0 is available.",
    );
    expect(panel).toHaveTextContent("Next Upgradev1.3.0 available");
    expect(await screen.findByRole("link", { name: "Update available" })).toBeInTheDocument();
  });

  it("is on Settings, showing the running Release", async () => {
    renderApp("/settings", { api: upgradeApi(anUpgrade({ running: "v1.2.0" })) });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(await within(panel).findByText("v1.2.0")).toBeInTheDocument();
    expect(within(panel).queryByText(/can't be Upgraded/)).not.toBeInTheDocument();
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

describe("automatic Upgrades", () => {
  it("shows a durable suspension and submits its reason only on explicit resumption", async () => {
    const reason = "local-recovery: 20261229T000000.000000000Z-v1.2.0";
    const upgrade = anUpgrade({ automatic: true });
    const resume = vi.fn(async (request: Request) => {
      expect(await request.json()).toEqual({ reason });
      return json<Upgrade>(upgrade);
    });
    const { user } = renderApp("/settings", {
      api: {
        ...upgradeApi({ ...upgrade, suspended_reason: reason }),
        "POST /api/v1/upgrade/automatic/resume": resume,
      },
    });

    const panel = within(await screen.findByRole("region", { name: "Upgrades" }));
    expect(await panel.findByText(reason)).toBeVisible();
    expect(panel.getByRole("switch", { name: "Automatic Upgrades" })).toBeDisabled();
    expect(resume).not.toHaveBeenCalled();
    const button = panel.getByRole("button", { name: "Resume automatic Upgrades" });
    expect(button).toHaveAttribute("data-agent-confirm");
    await user.click(button);
    expect(await panel.findByText(/Check daily and take/)).toBeVisible();
    expect(panel.queryByText(reason)).toBeNull();
    expect(panel.getByRole("switch", { name: "Automatic Upgrades" })).toBeChecked();
  });

  it("are switched on and off on the Upgrades panel", async () => {
    const sent: unknown[] = [];
    let automatic = false;
    const { user } = renderApp("/settings", {
      api: {
        ...upgradeApi(anUpgrade()),
        "GET /api/v1/upgrade": () => json<Upgrade>(anUpgrade({ automatic })),
        "PUT /api/v1/upgrade/automatic": async (request) => {
          const body = (await request.json()) as { automatic: boolean };
          sent.push(body);
          automatic = body.automatic;
          return json<Upgrade>(anUpgrade({ automatic }));
        },
      },
    });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    const toggle = await within(panel).findByRole("switch", { name: "Automatic Upgrades" });
    expect(toggle).not.toBeChecked();
    expect(toggle).toHaveAccessibleDescription(/restarts the Dashboard.*does not roll back/);

    await user.click(toggle);
    expect(await within(panel).findByText("Automatic Upgrades on.")).toBeVisible();
    expect(toggle).toBeChecked();
    await user.click(toggle);
    expect(await within(panel).findByText("Automatic Upgrades off.")).toBeVisible();
    expect(toggle).not.toBeChecked();
    expect(sent).toEqual([{ automatic: true }, { automatic: false }]);
  });

  it("aren't offered on a development build", async () => {
    renderApp("/settings", { api: upgradeApi(devel) });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    await within(panel).findByText("Development build: can't be Upgraded.");
    expect(within(panel).queryByRole("switch")).not.toBeInTheDocument();
  });
});

describe("Upgrading from the Upgrades panel", () => {
  it("offers Upgrade to the newer Release, confirming first with its changelog", async () => {
    let upgrading = false;
    const running = () => ({ ...newer(), state: "running" });
    const { user, calls } = renderApp("/settings", {
      api: {
        ...upgradeApi(newer()),
        "GET /api/v1/upgrade": () => json<Upgrade>(upgrading ? running() : newer()),
        "POST /api/v1/upgrade": async (request) => {
          expect(await request.json()).toEqual({ release: "v1.3.0" });
          upgrading = true;
          return json<Upgrade>(running(), { status: 202 });
        },
      },
    });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    await user.click(await within(panel).findByRole("button", { name: "Upgrade to v1.3.0" }));
    const dialog = screen.getByRole("dialog", { name: "Upgrade to v1.3.0?" });
    expect(within(dialog).getByRole("link", { name: "v1.3.0's changelog" })).toHaveAttribute(
      "href",
      "https://github.com/jimcru21/pantalan/releases/tag/v1.3.0",
    );
    expect(calls.some((c) => c.method === "POST" && c.path === "/api/v1/upgrade")).toBe(false);

    await user.click(within(dialog).getByRole("button", { name: "Upgrade" }));

    expect(await banner("Settings")).toHaveTextContent(
      "Upgrading to v1.3.0… the Dashboard restarts.",
    );
    expect(calls.filter((c) => c.method === "POST" && c.path === "/api/v1/upgrade")).toHaveLength(
      1,
    );
    expect(within(panel).queryByRole("button", { name: /Upgrade/ })).not.toBeInTheDocument();
  });

  it("shows the one-time install command on an install without the units", async () => {
    renderApp("/settings", {
      api: upgradeApi(
        anUpgrade({
          can_upgrade: false,
          cant_upgrade_reason: "no_unit",
          latest: "v1.3.0",
          newer: true,
        }),
      ),
    });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    expect(await within(panel).findByText(/sudo sh install.sh/)).toHaveTextContent(
      "/releases/download/v1.3.0/install.sh",
    );
    expect(panel).toHaveTextContent("Next Upgradev1.3.0 available");
    expect(within(panel).getByRole("button", { name: "Check now" })).toBeEnabled();
    expect(within(panel).queryByRole("button", { name: /Upgrade/ })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Update available" })).toBeInTheDocument();
  });

  it("offers neither the button nor the command on a development build", async () => {
    renderApp("/settings", { api: upgradeApi({ ...devel, latest: "v1.3.0" }) });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    await within(panel).findByText("Development build: can't be Upgraded.");
    expect(within(panel).queryByRole("button", { name: /Upgrade/ })).not.toBeInTheDocument();
    expect(panel).not.toHaveTextContent("install.sh");
  });

  it("shows the last Upgrade that worked", async () => {
    renderApp("/settings", {
      api: upgradeApi(
        anUpgrade({
          last_upgrade: {
            started_at: twoHoursAgo(),
            ended_at: twoHoursAgo(),
            from: "v1.1.0",
            to: "v1.2.0",
            ok: true,
            error: "",
            step: "",
            log: "",
          },
        }),
      ),
    });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    await waitFor(() => expect(panel).toHaveTextContent("Last Upgradev1.1.0 to v1.2.0, 2h ago"));
  });

  it("shows where the last Upgrade failed and offers Upgrade again", async () => {
    renderApp("/settings", {
      api: upgradeApi({
        ...newer(),
        last_upgrade: {
          started_at: twoHoursAgo(),
          ended_at: twoHoursAgo(),
          from: "v1.2.0",
          to: "v1.3.0",
          ok: false,
          error: "exit status 1",
          step: "Migrating the database",
          log: "pantalan: migrate: disk full",
        },
      }),
    });

    const panel = await screen.findByRole("region", { name: "Upgrades" });
    await waitFor(() =>
      expect(panel).toHaveTextContent(
        "The Upgrade to v1.3.0 failed at Migrating the database. Nothing was rolled back.exit status 1",
      ),
    );
    expect(within(panel).getByText("pantalan: migrate: disk full")).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: "Upgrade again" })).toBeEnabled();
    expect(within(panel).queryByRole("button", { name: /Roll back/ })).not.toBeInTheDocument();
  });
});

describe("the Upgrade banner", () => {
  const upgrading = () => ({ ...newer(), state: "running" });

  it.each([
    ["/", "Overview"],
    ["/settings", "Settings"],
  ])("shows on %s while an Upgrade runs, in the page", async (path, title) => {
    renderApp(path, { api: upgradeApi(upgrading()) });

    expect(await banner(title)).toHaveTextContent("Upgrading to v1.3.0… the Dashboard restarts.");
  });

  it("says what a waiting Upgrade waits for", async () => {
    const waiting = (builds: number, backups: number, restores: number) =>
      upgradeApi({ ...newer(), state: "waiting", waiting_for: { builds, backups, restores } });
    renderApp("/", { api: waiting(2, 0, 0) });
    expect(await banner("Overview")).toHaveTextContent(
      "Waiting for 2 builds to end before upgrading.",
    );
  });

  it("names each kind of work a waiting Upgrade waits for", async () => {
    renderApp("/", {
      api: upgradeApi({
        ...newer(),
        state: "waiting",
        waiting_for: { builds: 1, backups: 2, restores: 1 },
      }),
    });
    expect(await banner("Overview")).toHaveTextContent(
      "Waiting for 1 build, 2 Backups and 1 restore to end before upgrading.",
    );
  });

  it("reloads once Pantalan answers with the new Release, through the restart", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let answer = () => json<Upgrade>(upgrading());
    renderApp("/", { api: { ...upgradeApi(upgrading()), "GET /api/v1/upgrade": () => answer() } });
    expect(await banner("Overview")).toHaveTextContent(
      "Upgrading to v1.3.0… the Dashboard restarts.",
    );

    answer = () => status(502);
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(await banner("Overview")).toHaveTextContent(
      "Upgrading to v1.3.0… the Dashboard restarts.",
    );
    expect(reloadPage).not.toHaveBeenCalled();

    answer = () => json<Upgrade>(anUpgrade({ running: "v1.3.0" }));
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    await waitFor(() => expect(reloadPage).toHaveBeenCalledOnce());
  });

  it("says after 5 minutes that the Upgrade didn't finish, and how to read the installer's log", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    renderApp("/", { api: upgradeApi(upgrading()) });
    expect(await banner("Overview")).toHaveTextContent(
      "Upgrading to v1.3.0… the Dashboard restarts.",
    );

    await act(() => vi.advanceTimersByTimeAsync(4 * 60_000));
    expect(screen.queryByText(/didn't finish/)).not.toBeInTheDocument();
    await act(() => vi.advanceTimersByTimeAsync(60_000));

    expect(await banner("Overview")).toHaveTextContent("The Upgrade to v1.3.0 didn't finish");
    expect(screen.getByText("sudo tail -n 100 /var/log/pantalan-install.log")).toBeInTheDocument();
  });
});
