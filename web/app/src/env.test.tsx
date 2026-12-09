import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { AppEnv, ErrorResponse } from "@/api/generated/httpapi";
import { anAppListItem, appPageApi, openEnv } from "@/test/app-fixtures";
import { deploymentsServer } from "@/test/deployment-fixtures";
import { aDeployment, anApp, aProject } from "@/test/fixtures";
import { json } from "@/test/network";
import { projectPageApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

const app = anApp({
  id: "app7",
  name: "shop",
  env_names: ["DATABASE_URL", "STRIPE_KEY"],
});
const envText = "DATABASE_URL=postgres://db/shop\nSTRIPE_KEY=sk_live_secret\n";

/** GET and PUT of app7's env vars; PUT answers `put` (by default, it stores them). */
function envApi(initial = envText, put?: (body: AppEnv) => Response) {
  let stored = initial;
  const sent: AppEnv[] = [];
  return {
    sent,
    api: {
      "GET /api/v1/apps/app7/env": () => json<AppEnv>({ env: stored }),
      "PUT /api/v1/apps/app7/env": async (req: Request) => {
        const body = (await req.json()) as AppEnv;
        sent.push(body);
        if (put) return put(body);
        stored = body.env;
        return json<AppEnv>({ env: stored });
      },
    },
  };
}

describe("an App's Env vars tab", () => {
  it("shows their values, masks secrets until shown, and opens the editor", async () => {
    const withPlain = { ...app, env_names: ["DATABASE_URL", "GREETING", "STRIPE_KEY"] };
    const { user } = renderApp("/apps/app7/env", {
      api: {
        ...appPageApi(withPlain, [aDeployment()]),
        ...envApi("DATABASE_URL=postgres://u:pw@db/shop\nGREETING=hi\nSTRIPE_KEY=sk_live_secret\n")
          .api,
      },
    });

    const env = await screen.findByRole("region", { name: "Env vars" });
    const row = (name: string) => within(env).getByText(name).closest("tr")!;
    expect(await within(row("GREETING")).findByText("hi")).toBeInTheDocument();
    // A secret by its name, and a URL holding a password.
    expect(env).not.toHaveTextContent("sk_live_secret");
    expect(env).not.toHaveTextContent("pw@db");
    expect(within(row("STRIPE_KEY")).getByLabelText("Hidden")).toBeInTheDocument();

    await user.click(within(env).getByRole("button", { name: "Show STRIPE_KEY" }));
    expect(row("STRIPE_KEY")).toHaveTextContent("sk_live_secret");
    expect(env).not.toHaveTextContent("pw@db");
    await user.click(within(env).getByRole("button", { name: "Hide STRIPE_KEY" }));
    expect(env).not.toHaveTextContent("sk_live_secret");

    await user.click(within(env).getByRole("button", { name: "Edit env vars" }));
    expect(screen.getByRole("dialog", { name: "Env vars of shop" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/apps/app7/env");
  });

  it("says so when the App has none", async () => {
    renderApp("/apps/app7/env", {
      api: { ...appPageApi({ ...app, env_names: [] }, []), ...envApi("").api },
    });

    const env = await screen.findByRole("region", { name: "Env vars" });
    expect(env).toHaveTextContent("No env vars.");
  });

  it("are not on the Project's Apps list, nor asked for by it", async () => {
    const { calls } = renderApp("/projects/p1", {
      api: projectPageApi(aProject(), [anAppListItem(app)]),
    });

    const list = await screen.findByRole("list", { name: "Apps" });
    expect(list).toHaveTextContent("shop");
    expect(list).not.toHaveTextContent("DATABASE_URL");
    expect(calls.map((c) => c.path)).not.toContain("/api/v1/apps/app7/env");
  });
});

describe("the env editor", () => {
  it("loads the App's env vars as text", async () => {
    const env = envApi();
    const { dialog } = await openEnv({ ...appPageApi(app, []), ...env.api });

    expect(await within(dialog).findByLabelText("Env vars")).toHaveValue(envText);
  });

  it("has no address of its own: the Env vars tab's address opens it closed", async () => {
    renderApp("/apps/app7/env", { api: { ...appPageApi(app, []), ...envApi().api } });

    await screen.findByRole("region", { name: "Env vars" });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("shows a refused line's number beside the text and keeps what was typed", async () => {
    const env = envApi(envText, () =>
      json<ErrorResponse>(
        { error: 'line 3: "oops" is not KEY=value', field: "env" },
        { status: 400 },
      ),
    );
    const { user, dialog } = await openEnv({ ...appPageApi(app, []), ...env.api });
    const d = within(dialog);
    const editor = await d.findByLabelText("Env vars");

    await user.type(editor, "oops");
    await user.click(d.getByRole("button", { name: "Save" }));

    expect(await d.findByText('line 3: "oops" is not KEY=value')).toBeVisible();
    expect(editor).toHaveAttribute("aria-invalid", "true");
    expect(editor).toHaveAccessibleDescription(/line 3: "oops" is not KEY=value/);
    expect(editor).toHaveFocus();
    expect(editor).toHaveValue(envText + "oops");
    expect(env.sent).toEqual([{ env: envText + "oops" }]);
    expect(d.queryByRole("status")).not.toBeInTheDocument();
  });

  it("saves, says it takes effect on the next Deployment and offers to deploy", async () => {
    // The server keeps the pairs, not the comments.
    const env = envApi(envText, () => json<AppEnv>({ env: "GREETING=hi\n" }));
    const server = deploymentsServer(app, [aDeployment({ app_id: "app7" })]);
    // The server adds a handler per Deployment it records, so pass its own api.
    const { user, calls, dialog } = await openEnv(Object.assign(server.api, env.api));
    const d = within(dialog);
    const editor = await d.findByLabelText("Env vars");

    await user.clear(editor);
    await user.type(editor, "# the shop{Enter}GREETING=hi{Enter}");
    await user.click(d.getByRole("button", { name: "Save" }));

    const saved = await d.findByRole("status");
    expect(saved).toHaveTextContent(/Saved.*take effect on the next Deployment/);
    expect(env.sent).toEqual([{ env: "# the shop\nGREETING=hi\n" }]);
    // The editor shows what the App now holds: the comment isn't kept.
    expect(editor).toHaveValue("GREETING=hi\n");
    // Saving never deploys.
    expect(calls.filter((c) => c.path.endsWith("/deployments") && c.method === "POST")).toEqual([]);

    await user.click(within(saved).getByRole("button", { name: "Deploy" }));

    expect(
      await screen.findByRole("heading", { level: 1, name: "Deployment dep-1" }),
    ).toBeVisible();
    expect(window.location.pathname).toBe("/apps/app7/deployments/dep-1");
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7/deployments",
    ]);
  });

  it("closes on Close, and loads what the App holds again on reopening", async () => {
    const env = envApi();
    const { user, dialog } = await openEnv({ ...appPageApi(app, []), ...env.api });
    const d = within(dialog);

    await user.type(await d.findByLabelText("Env vars"), "DRAFT=1");
    await user.click(d.getByRole("button", { name: "Close" }));
    expect(dialog).not.toHaveAttribute("open");

    await user.click(screen.getByRole("button", { name: "Edit env vars" }));
    expect(await d.findByLabelText("Env vars")).toHaveValue(envText);
  });
});
