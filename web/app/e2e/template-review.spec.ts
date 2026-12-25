import { createHash, randomBytes } from "node:crypto";
import {
  AuthorityCloudflareOriginCA,
  TemplateFieldInputs,
  type Project,
} from "../src/api/generated/domain";
import type {
  Catalog,
  CloudflareConnection,
  ConfirmTemplateSetupRequest,
  NodeListItem,
  TemplateReview,
} from "../src/api/generated/httpapi";
import { expect, test } from "./fixtures";
import { readSmokeCatalog } from "./global-setup";

for (const viewport of ["desktop", "phone"] as const) {
  test(`reviews the accepted Vaultwarden declaration on ${viewport} without applying it`, async ({
    page,
    admin,
    api,
  }, info) => {
    const name = `review-${randomBytes(4).toString("hex")}`;
    const response = await api.post("/api/v1/projects", { data: { name } });
    expect(response.status(), await response.text()).toBe(201);
    const { id } = (await response.json()) as Project;
    const path = `/projects/${id}`;
    const reviewPath = `/api/v1${path}/templates/vaultwarden/review`;
    const catalog = await readSmokeCatalog();
    const digest = createHash("sha256").update(catalog).digest("hex");
    try {
      const nodes = (await (await api.get("/api/v1/nodes")).json()) as NodeListItem[];
      const eligible = nodes.filter((node) => node.can_place_app);
      expect(eligible.map((node) => node.role)).toEqual(["app"]);
      const [soleNode] = eligible;
      if (!soleNode) throw new Error("The smoke server's App Node is missing");
      if (viewport === "phone") await page.setViewportSize({ width: 390, height: 844 });
      await page.goto(path);
      await page.getByLabel("Username").fill(admin.username);
      await page.getByLabel("Password").fill(admin.password);
      await page.getByRole("button", { name: "Sign in" }).click();
      const add = page.getByRole("button", { name: "Add" });
      await expect(add).toBeVisible();
      const posts: string[] = [];
      page.on("request", (request) => {
        if (request.method() !== "GET") posts.push(new URL(request.url()).pathname);
      });
      await add.press("Enter");
      await page.getByRole("button", { name: "Templates", exact: true }).press("Enter");
      const dialog = page.getByRole("dialog", { name: "Templates" });
      await dialog.getByRole("button", { name: "Read guide for Vaultwarden" }).press("Enter");
      await expect(dialog.getByRole("heading", { name: "Getting started" })).toBeVisible();
      expect(posts).toEqual([]);
      await dialog.getByRole("button", { name: "Back to Templates" }).press("Enter");
      const deploy = dialog.getByRole("button", { name: "Deploy Vaultwarden" });
      await deploy.press("Enter");
      await expect(dialog.getByRole("heading", { name: "Review Vaultwarden" })).toBeFocused();
      await expect(dialog.getByRole("button", { name: "Confirm Setup" })).toBeVisible();
      await expect(dialog.getByText(name, { exact: true })).toBeVisible();
      await expect(dialog.getByText("catalog-v1.2.3", { exact: true })).toBeVisible();
      await expect(dialog.getByText(digest, { exact: true })).toBeVisible();
      await expect(dialog.getByText("Revision 2", { exact: true })).toBeVisible();
      await expect(dialog.getByText("/data", { exact: true })).toBeVisible();
      await expect(dialog.getByText("Domain: public", { exact: false })).toBeVisible();
      await expect(dialog.getByRole("combobox", { name: "App Node", exact: true })).toHaveText(
        soleNode.name,
      );
      await expect(dialog.getByRole("textbox", { name: "App name" })).toHaveValue("Vaultwarden");
      const hostname = dialog.getByRole("textbox", { name: "Hostname", exact: true });
      await expect(hostname).toHaveAttribute("required", "");
      await expect(dialog.getByRole("combobox", { name: /Cloudflare zone/i })).toHaveCount(0);
      await dialog.screenshot({ path: info.outputPath(`template-review-${viewport}.png`) });
      await hostname.fill("vault.example.test");
      await expect(dialog.getByText("https://vault.example.test", { exact: true })).toBeVisible();
      const advanced = dialog.getByRole("button", { name: "Advanced inputs" });
      const smtpPassword = dialog.getByLabel("SMTP password");
      await expect(smtpPassword).toBeHidden();
      await advanced.press("Enter");
      await expect(dialog.getByRole("spinbutton", { name: "SMTP port" })).toHaveValue("587");
      await expect(dialog.getByRole("combobox", { name: "SMTP security" })).toHaveText("starttls");
      await expect(smtpPassword).toHaveAttribute("type", "password");
      await expect(smtpPassword).not.toHaveAttribute("required");
      await dialog.getByRole("textbox", { name: "SMTP username" }).fill("mail-user");
      await expect(smtpPassword).toHaveAttribute("required", "");
      await smtpPassword.fill("throwaway-secret");
      await advanced.press("Enter");
      await expect(smtpPassword).toBeHidden();
      await advanced.press("Enter");
      await expect(smtpPassword).toHaveValue("throwaway-secret");
      await dialog.getByRole("button", { name: "Back to Templates" }).press("Enter");
      await expect(deploy).toBeFocused();
      await deploy.press("Enter");
      await expect(hostname).toHaveValue("");
      await expect(smtpPassword).toBeHidden();
      await page.keyboard.press("Escape");
      await expect(dialog).toBeHidden();
      await expect(add).toBeFocused();
      await expect(page).toHaveURL(path);
      expect(posts).toEqual([reviewPath, reviewPath]);
      expect(await (await api.get(`/api/v1/apps?project_id=${id}`)).json()).toEqual([]);
      expect(await (await api.get(`/api/v1/databases?project_id=${id}`)).json()).toEqual([]);
    } finally {
      await api.delete(`/api/v1/projects/${id}`);
    }
  });
}

for (const viewport of ["desktop", "phone"] as const) {
  test(`composes independent Template Review Domains with fixture Zones on ${viewport}`, async ({
    page,
    admin,
    api,
  }, info) => {
    const response = await api.post("/api/v1/projects", {
      data: { name: `zone-review-${randomBytes(4).toString("hex")}` },
    });
    expect(response.status(), await response.text()).toBe(201);
    const { id } = (await response.json()) as Project;
    const path = `/projects/${id}`;
    const reviewPath = `/api/v1${path}/templates/vaultwarden/review`;
    const setupPath = `/api/v1${path}/template-setups`;
    const zones = ["example.com", "team.example.com", "example.net", "example.co"];
    const connection: CloudflareConnection = {
      connection: {
        account_id: "fixture",
        account_name: "Fixture account",
        zones: zones.map((name) => ({ id: name, name })),
        missing_permissions: [],
      },
      domains: [],
    };
    const loaded = Promise.withResolvers<void>();
    const refused = Promise.withResolvers<void>();
    const reviewResponse = await api.post(reviewPath);
    expect(reviewResponse.status(), await reviewResponse.text()).toBe(200);
    const review: TemplateReview = await reviewResponse.json();
    review.declaration.inputs.push(
      {
        name: "admin-hostname",
        type: "hostname",
        required: true,
        default: "Admin.Team.Example.com",
      },
      { name: "status-hostname", type: "hostname", required: true, default: "status.other.test" },
    );
    review.declaration.apps[0]!.domains!.push(
      { name: "admin", hostname: "admin-hostname", scheme: "https" },
      { name: "status", hostname: "status-hostname", scheme: "http" },
    );
    await page.route(`**${reviewPath}`, (route) => route.fulfill({ json: review }));
    await page.route("**/api/v1/cloudflare-connection", async (route) => {
      await loaded.promise;
      await route.fulfill({ json: connection });
    });
    await page.route(`**${setupPath}/*`, async (route) => {
      await refused.promise;
      await route.fulfill({
        status: 400,
        json: { field: `${TemplateFieldInputs}hostname`, error: "Choose an available hostname." },
      });
    });

    try {
      if (viewport === "phone") await page.setViewportSize({ width: 390, height: 844 });
      await page.goto(path);
      await page.getByLabel("Username").fill(admin.username);
      await page.getByLabel("Password").fill(admin.password);
      await page.getByRole("button", { name: "Sign in" }).click();
      await page.getByRole("button", { name: "Add" }).click();
      await page.getByRole("button", { name: "Templates", exact: true }).click();
      const writes: string[] = [];
      page.on("request", (request) => {
        if (request.method() !== "GET") writes.push(new URL(request.url()).pathname);
      });
      const dialog = page.getByRole("dialog", { name: "Templates" });
      const deploy = dialog.getByRole("button", { name: "Deploy Vaultwarden" });
      await deploy.click();

      const hostname = dialog.getByRole("textbox", { name: "Hostname", exact: true });
      const zone = dialog.getByRole("combobox", { name: "Hostname: Cloudflare zone", exact: true });
      const adminZone = dialog.getByRole("combobox", { name: "Admin hostname: Cloudflare zone" });
      const statusZone = dialog.getByRole("combobox", { name: "Status hostname: Cloudflare zone" });
      await hostname.fill("typed.other.test");
      loaded.resolve();
      await expect(zone).toHaveValue("Another domain");
      await expect(hostname).toHaveValue("typed.other.test");

      await dialog.getByRole("button", { name: "Back to Templates" }).click();
      await deploy.click();
      await expect(zone).toHaveValue("example.com");
      await expect(hostname).toHaveValue("");
      await expect(dialog.getByText("HTTPS · Set Hostname", { exact: true })).toBeVisible();
      await expect(adminZone).toHaveValue("team.example.com");
      await expect(dialog.getByRole("textbox", { name: "Admin hostname" })).toHaveValue("Admin");
      await expect(statusZone).toHaveValue("Another domain");
      await expect(dialog.getByRole("textbox", { name: "Status hostname" })).toHaveValue(
        "status.other.test",
      );

      await hostname.fill("vault");
      const preview = (value: string) => dialog.getByText(`https://${value}`, { exact: true });
      await expect(preview("vault.example.com")).toBeVisible();
      await hostname.press("Tab");
      await expect(zone).toBeFocused();
      await zone.press("ArrowDown");
      const options = dialog.getByRole("listbox", { name: "Cloudflare zones" });
      await expect(options.getByRole("option")).toHaveText([...zones, "Another domain"]);
      await options.screenshot({ path: info.outputPath(`template-zone-options-${viewport}.png`) });
      await zone.press("ArrowDown");
      await zone.press("Enter");
      await expect(preview("vault.team.example.com")).toBeVisible();
      await zone.fill("example.com");
      await zone.press("Enter");
      await expect(preview("vault.example.com")).toBeVisible();
      await expect(hostname).toHaveValue("vault");

      const pick = async (choice: string) => {
        await zone.click();
        await options.getByRole("option", { name: choice, exact: true }).click();
      };
      await hostname.fill("@");
      await pick("example.net");
      await expect(hostname).toHaveValue("@");
      await expect(preview("example.net")).toBeVisible();
      const chooseSetting = async (name: string, option: string) => {
        await dialog.getByRole("combobox", { name, exact: true }).press("Enter");
        await dialog.getByRole("option", { name: option, exact: true }).click();
      };
      const dns = "DNS for public";
      const authority = "Certificate authority for public";
      await chooseSetting(dns, "Set by hand");
      await chooseSetting(authority, "Cloudflare Origin CA");
      await pick("Another domain");
      await expect(hostname).toHaveValue("example.net");
      await expect(dialog.getByRole("combobox", { name: dns })).toHaveText("Set by hand");
      await expect(dialog.getByRole("combobox", { name: authority })).toHaveText(
        "Cloudflare Origin CA",
      );
      await pick("example.net");
      await expect(hostname).toHaveValue("@");
      await pick("Another domain");
      await pick("example.com");
      await expect(hostname).toHaveValue("");
      await expect(dialog.getByRole("combobox", { name: authority })).toHaveText("Let's Encrypt");

      const confirm = dialog.getByRole("button", { name: "Confirm Setup" });
      await confirm.click();
      await expect(hostname).toBeFocused();
      await hostname.fill("vault");
      await pick("Another domain");
      await expect(hostname).toHaveValue("vault.example.com");
      await zone.fill("");
      await zone.pressSequentially("example.co");
      await expect(hostname).toHaveValue("vault.example.com");
      await zone.pressSequentially("m");
      await expect(preview("vault.example.com")).toBeVisible();
      await zone.press("Enter");
      await expect(hostname).toHaveValue("vault");
      await expect(preview("vault.example.com")).toBeVisible();
      await pick("Another domain");
      await expect(dialog.getByRole("combobox", { name: dns })).toHaveText("Managed in Cloudflare");
      await chooseSetting(dns, "Set by hand");
      await chooseSetting(authority, "Cloudflare Origin CA");

      await dialog.getByRole("button", { name: "Advanced inputs" }).click();
      const smtp = dialog.getByRole("textbox", { name: "SMTP host", exact: true });
      await smtp.fill("mail.example.net");
      await dialog.getByRole("textbox", { name: "SMTP from" }).fill("vault@example.net");
      await expect(
        dialog.getByRole("combobox", { name: /SMTP host: Cloudflare zone/i }),
      ).toHaveCount(0);
      expect(writes).toEqual([reviewPath, reviewPath]);
      expect(await (await api.get(setupPath)).json()).toEqual([]);
      expect(await (await api.get(`/api/v1/apps?project_id=${id}`)).json()).toEqual([]);
      await expect(preview("vault.example.com")).toBeVisible();
      await expect(preview("Admin.Team.Example.com")).toBeVisible();
      const request = page.waitForRequest(
        (request) =>
          request.method() === "PUT" && new URL(request.url()).pathname.startsWith(`${setupPath}/`),
      );
      await confirm.click();
      const body: ConfirmTemplateSetupRequest = (await request).postDataJSON();
      expect(body.inputs).toMatchObject({
        hostname: "vault.example.com",
        "admin-hostname": "Admin.Team.Example.com",
        "status-hostname": "status.other.test",
        "smtp-host": "mail.example.net",
      });
      expect(body.domain_options).toEqual({
        hostname: {
          replace_dns_record: false,
          certificate_authority: AuthorityCloudflareOriginCA,
        },
      });
      await expect(hostname).toBeDisabled();
      await expect(zone).toBeDisabled();
      refused.resolve();
      await expect(hostname).toBeFocused();
      await expect(hostname).toHaveAccessibleDescription(/Choose an available hostname/);
      await expect(hostname).toHaveValue("vault.example.com");
    } finally {
      loaded.resolve();
      refused.resolve();
      await api.delete(`/api/v1/projects/${id}`);
    }
  });
}

test("reviews one shared App Node choice for every workload", async ({ page, admin, api }) => {
  const response = await api.post("/api/v1/projects", {
    data: { name: `shared-review-${randomBytes(4).toString("hex")}` },
  });
  expect(response.status(), await response.text()).toBe(201);
  const { id } = (await response.json()) as Project;
  const path = `/projects/${id}`;
  const reviewPath = `/api/v1${path}/templates/shared-workbench/review`;
  const setupPath = `/api/v1${path}/template-setups`;
  const realReview = await api.post(reviewPath);
  expect(realReview.status(), await realReview.text()).toBe(200);
  const { app_nodes: eligible } = (await realReview.json()) as TemplateReview;
  expect(eligible).toHaveLength(1);
  const [soleNode] = eligible;
  if (!soleNode) throw new Error("The smoke server's App Node is missing");
  let nodes = eligible;
  const writes: string[] = [];
  await page.route(`**${reviewPath}`, async (route) => {
    const current = await route.fetch();
    const review = (await current.json()) as TemplateReview;
    await route.fulfill({ response: current, json: { ...review, app_nodes: nodes } });
  });
  page.on("request", (request) => {
    if (request.method() === "PUT") writes.push(new URL(request.url()).pathname);
  });

  try {
    await page.goto(path);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();
    await page.getByRole("button", { name: "Add" }).click();
    await page.getByRole("button", { name: "Templates", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Templates" });
    const deploy = dialog.getByRole("button", { name: "Deploy Shared Workbench" });
    const back = dialog.getByRole("button", { name: "Back to Templates" });
    const picker = dialog.getByRole("combobox", { name: "Shared node" });
    const confirm = dialog.getByRole("button", { name: "Confirm Setup" });
    await deploy.click();
    await expect(dialog.getByRole("combobox")).toHaveCount(1);
    await expect(picker).toHaveText(soleNode.name);
    await expect(dialog.getByText(`Shared node: ${soleNode.name}`, { exact: true })).toHaveCount(3);

    nodes = [...eligible, { id: "remote", name: "Remote App Node" }];
    await back.click();
    await deploy.click();
    await expect(picker).toHaveText("Choose an App Node");
    await dialog.getByLabel("Queue password").fill("TestPassword123");
    await expect(confirm).toBeDisabled();
    await picker.press("Enter");
    const options = dialog.getByRole("listbox", { name: "Shared node" });
    await expect(options.getByRole("option")).toHaveText([soleNode.name, "Remote App Node"]);
    await options.getByRole("option", { name: "Remote App Node" }).click();
    await expect(dialog.getByText("Shared node: Remote App Node", { exact: true })).toHaveCount(3);
    await expect(confirm).toBeEnabled();

    nodes = [];
    await back.click();
    await deploy.click();
    await expect(dialog.getByText("No App Nodes can be reached.", { exact: false })).toBeVisible();
    await expect(picker).toBeDisabled();
    await expect(confirm).toBeDisabled();
    await dialog.getByLabel("Queue password").press("Enter");
    expect(writes).toEqual([]);
    expect(await (await api.get(setupPath)).json()).toEqual([]);
    expect(await (await api.get(`/api/v1/apps?project_id=${id}`)).json()).toEqual([]);
    expect(await (await api.get(`/api/v1/databases?project_id=${id}`)).json()).toEqual([]);
  } finally {
    await api.delete(`/api/v1/projects/${id}`);
  }
});

test("keeps independent App Node picks and the accepted review across a Catalog refresh", async ({
  page,
  admin,
  api,
}) => {
  const name = `review-placements-${randomBytes(4).toString("hex")}`;
  const response = await api.post("/api/v1/projects", { data: { name } });
  expect(response.status(), await response.text()).toBe(201);
  const { id } = (await response.json()) as Project;
  const path = `/projects/${id}`;
  let noNodes = false;
  try {
    await page.route(`**/api/v1${path}/templates/vaultwarden/review`, async (route) => {
      const current = await route.fetch();
      const review = (await current.json()) as TemplateReview;
      review.app_nodes = noNodes
        ? []
        : [
            { id: "east", name: "East" },
            { id: "west", name: "West" },
          ];
      review.declaration.inputs.push({ name: "database-node", type: "app-node", required: true });
      review.declaration.databases = [
        { name: "accounts", node: "database-node", engine: "postgresql", version: "17" },
      ];
      await route.fulfill({ response: current, json: review });
    });
    const cached = (await (await api.get("/api/v1/catalog")).json()) as Catalog;
    await page.route("**/api/v1/catalog/refresh", (route) =>
      route.fulfill({ json: { ...cached, tag: "catalog-v1.2.4" } }),
    );
    await page.goto(path);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();
    await page.getByRole("button", { name: "Add" }).click();
    await page.getByRole("button", { name: "Templates", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Templates" });
    const deploy = dialog.getByRole("button", { name: "Deploy Vaultwarden" });
    await deploy.click();
    await expect(dialog.getByText("Database: accounts · postgresql 17")).toBeVisible();

    const appNode = dialog.getByRole("combobox", { name: "App Node", exact: true });
    const databaseNode = dialog.getByRole("combobox", { name: "Database node", exact: true });
    await appNode.press("Enter");
    await dialog
      .getByRole("listbox", { name: "App Node", exact: true })
      .getByRole("option", { name: "East", exact: true })
      .click();
    await databaseNode.press("Enter");
    await dialog
      .getByRole("listbox", { name: "Database node", exact: true })
      .getByRole("option", { name: "West", exact: true })
      .click();
    await dialog.getByRole("button", { name: "Refresh", exact: true }).click();
    await expect(dialog.getByText("Catalog updated.")).toBeVisible();
    await expect(dialog.getByText("catalog-v1.2.3", { exact: true })).toBeVisible();
    await expect(appNode).toHaveText("East");
    await expect(databaseNode).toHaveText("West");
    await expect(dialog.getByText("App Node: East", { exact: true })).toBeVisible();
    await expect(dialog.getByText("Database node: West", { exact: true })).toBeVisible();

    noNodes = true;
    await dialog.getByRole("button", { name: "Back to Templates" }).click();
    await deploy.click();
    await expect(dialog.getByText("No App Nodes can be reached.", { exact: false })).toBeVisible();
    await expect(appNode).toBeDisabled();
    await expect(databaseNode).toBeDisabled();
  } finally {
    await api.delete(`/api/v1/projects/${id}`);
  }
});
