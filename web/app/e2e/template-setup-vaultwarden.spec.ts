import { execFile } from "node:child_process";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { request as httpsRequest } from "node:https";
import { join } from "node:path";
import { promisify } from "node:util";
import type { Deployment, Project, TemplateSetup } from "../src/api/generated/domain";
import type { App, AppEnv, AppListItem, NodeListItem } from "../src/api/generated/httpapi";
import { expect, gotoAfterDockerChange, test } from "./fixtures";

// Never capture passwords, including the disposable one-time value, in a trace.
test.use({ trace: "off" });

const hostname = "vaultwarden.smoke.invalid";
const smtpPassword = "vaultwarden-test-mail-credential";
const customSecret = "vaultwarden-test-extra-credential";

test("reload recovers an accepted Vaultwarden Setup without recovering its secret", async ({
  page,
  context,
  admin,
  api,
}) => {
  const project = await api.post("/api/v1/projects", { data: { name: "Lost Setup Reply" } });
  expect(project.status()).toBe(201);
  const { id } = (await project.json()) as Project;
  const path = `/projects/${id}`;
  const setPath = `/api/v1${path}/template-setups`;
  const appsPath = `/api/v1/apps?project_id=${id}`;
  let accepted: { path: string; value: string } | undefined;
  try {
    await page.goto(path);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).press("Enter");
    await page.getByRole("button", { name: "Add" }).press("Enter");
    await page.getByRole("button", { name: "Templates", exact: true }).press("Enter");
    const dialog = page.getByRole("dialog", { name: "Templates" });
    await dialog.getByRole("button", { name: "Deploy Vaultwarden" }).press("Enter");
    await dialog
      .getByRole("textbox", { name: "Hostname", exact: true })
      .fill("lost-reply.smoke.invalid");
    await dialog.getByRole("button", { name: "Advanced inputs" }).press("Enter");
    await dialog.getByLabel("SMTP host", { exact: true }).fill("mail.smoke.invalid");
    await dialog.getByLabel("SMTP from", { exact: true }).fill("vault@smoke.invalid");
    await dialog.getByRole("button", { name: "Add secret" }).press("Enter");
    await dialog.getByLabel("Secret 1 name").fill("EXTRA_SECRET");
    await dialog.getByLabel("Secret 1 value").fill(customSecret);
    await page.route(`**${setPath}/*`, async (route) => {
      if (route.request().method() !== "PUT") return route.continue();
      expect(accepted, "the Dashboard must not repeat confirmation after reload").toBeUndefined();
      const reply = await route.fetch();
      expect(reply.status()).toBe(202);
      const { recovery } = (await reply.json()) as { recovery: { value: string }[] };
      accepted = { path: new URL(route.request().url()).pathname, value: recovery[0]!.value };
      await route.abort();
    });
    await dialog.getByRole("button", { name: "Confirm Setup" }).press("Enter");
    await expect(dialog.getByText(/result may be unknown/)).toBeVisible();
    if (!accepted) throw new Error("the server never accepted confirmation");
    const stored = JSON.stringify({
      browser: await context.storageState({ indexedDB: true }),
      tab: await page.evaluate(() => [Object.entries(sessionStorage), history.state]),
    });
    expect(stored.includes(accepted.value) || stored.includes(customSecret)).toBe(false);
    await page.reload();
    await expect(page.getByRole("heading", { name: "Set up Vaultwarden" })).toBeVisible();
    expect(new URL(page.url()).pathname).toBe(accepted.path.slice("/api/v1".length));
    await expect(page.getByText("Save your recovery values now")).toHaveCount(0);
    const reply = await api.get(accepted.path);
    expect(reply.ok()).toBe(true);
    const body = await reply.text();
    expect(
      body.includes(accepted.value) || body.includes(customSecret) || body.includes('"recovery"'),
    ).toBe(false);
    expect(await (await api.get(setPath)).json()).toHaveLength(1);
  } finally {
    const apps = (await (await api.get(appsPath)).json()) as AppListItem[];
    for (const app of apps) await api.delete(`/api/v1/apps/${app.id}`);
    await api.delete(`/api/v1/projects/${id}`);
  }
});

async function installTestCertificate() {
  const dir = process.env.PANTALAN_SMOKE_DATA_DIR!;
  const key = join(dir, "vaultwarden-key.pem");
  const cert = join(dir, "vaultwarden-cert.pem");
  await promisify(execFile)("openssl", [
    "req",
    "-x509",
    "-newkey",
    "ec",
    "-pkeyopt",
    "ec_paramgen_curve:prime256v1",
    "-noenc",
    "-subj",
    `/CN=${hostname}`,
    "-addext",
    `subjectAltName=DNS:${hostname}`,
    "-days",
    "90",
    "-keyout",
    key,
    "-out",
    cert,
  ]);
  const ca = await readFile(cert);
  const cache = join(dir, "certs", "letsencrypt");
  await mkdir(cache, { recursive: true });
  await writeFile(join(cache, hostname), Buffer.concat([await readFile(key), ca]), { mode: 0o600 });
  return ca;
}

function vaultwardenHTTPS(ca: Buffer, path: string, token?: string) {
  const { promise, resolve, reject } = Promise.withResolvers<{
    status?: number;
    adminCookie: boolean;
  }>();
  const body = token === undefined ? undefined : new URLSearchParams({ token }).toString();
  const req = httpsRequest(
    new URL(path, process.env.PANTALAN_SMOKE_PROXY_TLS_URL!),
    {
      ca,
      servername: hostname,
      method: body === undefined ? "GET" : "POST",
      headers: {
        Host: hostname,
        ...(body === undefined
          ? {}
          : {
              "Content-Type": "application/x-www-form-urlencoded",
              "Content-Length": Buffer.byteLength(body),
            }),
      },
    },
    (response) => {
      response.resume();
      response.on("end", () =>
        resolve({
          status: response.statusCode,
          adminCookie:
            response.headers["set-cookie"]?.some((cookie) => cookie.startsWith("VW_ADMIN=")) ??
            false,
        }),
      );
      response.on("error", reject);
    },
  );
  req.on("error", reject);
  req.setTimeout(5000, () => req.destroy(new Error("Vaultwarden HTTPS timed out")));
  req.end(body);
  return promise;
}

test("deploys the offline Vaultwarden declaration and shows recovery only once", async ({
  page,
  context,
  admin,
  api,
}, info) => {
  test.setTimeout(90_000);
  page.setDefaultTimeout(7500);
  const project = await api.post("/api/v1/projects", { data: { name: "Vaultwarden Smoke" } });
  expect(project.status()).toBe(201);
  const { id } = (await project.json()) as Project;
  const path = `/projects/${id}`;
  const setupList = `/api/v1${path}/template-setups`;
  const appsPath = `/api/v1/apps?project_id=${id}`;
  try {
    const ca = await installTestCertificate();
    const nodes = (await (await api.get("/api/v1/nodes")).json()) as NodeListItem[];
    const [node] = nodes.filter(({ can_place_app }) => can_place_app);
    if (!node) throw new Error("The smoke server's App Node is missing");
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(path);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).press("Enter");
    await page.getByRole("button", { name: "Add" }).press("Enter");
    await page.getByRole("button", { name: "Templates", exact: true }).press("Enter");
    const dialog = page.getByRole("dialog", { name: "Templates" });
    await dialog.getByRole("button", { name: "Read guide for Vaultwarden" }).press("Enter");
    await expect(dialog.getByRole("heading", { name: "Getting started" })).toBeVisible();
    expect(await (await api.get(setupList)).json()).toEqual([]);
    expect(await (await api.get(appsPath)).json()).toEqual([]);
    await dialog.getByRole("button", { name: "Back to Templates" }).press("Enter");
    await dialog.getByRole("button", { name: "Deploy Vaultwarden" }).press("Enter");
    await expect(dialog.getByRole("heading", { name: "Review Vaultwarden" })).toBeFocused();
    await expect(dialog.getByRole("combobox", { name: "App Node", exact: true })).toHaveText(
      node.name,
    );
    await dialog.getByRole("textbox", { name: "Hostname", exact: true }).fill(hostname);
    await dialog.getByRole("button", { name: "Advanced inputs" }).press("Enter");
    await dialog.getByLabel("SMTP host", { exact: true }).fill("mail.smoke.invalid");
    await dialog.getByLabel("SMTP from", { exact: true }).fill("vault@smoke.invalid");
    await dialog.getByLabel("SMTP username", { exact: true }).fill("vault");
    await expect(dialog.getByLabel("SMTP port", { exact: true })).toHaveCSS(
      "font-family",
      /JetBrains Mono/,
    );
    const smtp = dialog.getByLabel("SMTP password", { exact: true });
    await expect(smtp).toHaveAttribute("type", "password");
    await smtp.fill(smtpPassword);
    await dialog.getByRole("button", { name: "Add Env var" }).press("Enter");
    await dialog.getByLabel("Env var 1 name").fill("EXTRA_ENV");
    await dialog.getByLabel("Env var 1 value").fill("plain-value");
    await dialog.getByRole("button", { name: "Add secret" }).press("Enter");
    await dialog.getByLabel("Secret 2 name").fill("EXTRA_SECRET");
    const extra = dialog.getByLabel("Secret 2 value");
    await expect(extra).toHaveAttribute("type", "password");
    await extra.fill(customSecret);
    const confirmations: string[] = [];
    page.on("request", (req) => {
      if (req.method() === "PUT" && new URL(req.url()).pathname.startsWith(`${setupList}/`)) {
        confirmations.push(new URL(req.url()).pathname);
      }
    });
    await dialog.getByRole("button", { name: "Confirm Setup" }).press("Enter");
    await expect(
      dialog.getByRole("heading", { name: "Save your recovery values now" }),
    ).toBeFocused();
    const recovery = await dialog.getByLabel("ADMIN_TOKEN for vaultwarden").inputValue();
    expect(/^[\w-]{43}$/.test(recovery)).toBe(true);
    const noBrowserPersistence = async () => {
      const stored = JSON.stringify({
        browser: await context.storageState({ indexedDB: true }),
        tab: await page.evaluate(() => [Object.entries(sessionStorage), history.state]),
      });
      expect([recovery, smtpPassword, customSecret].some((value) => stored.includes(value))).toBe(
        false,
      );
    };
    await noBrowserPersistence();
    await dialog.getByRole("button", { name: "Continue to Setup" }).press("Enter");
    await expect(page.getByRole("heading", { name: "Set up Vaultwarden" })).toBeVisible();
    await expect(page.getByRole("status", { name: "Template Setup status" })).toHaveText(
      "Deployment queued",
    );
    expect(confirmations).toHaveLength(1);
    const [setup] = (await (await api.get(setupList)).json()) as TemplateSetup[];
    const [app] = setup!.apps;
    const appPath = `/api/v1/apps/${app!.id}`;
    const depPath = `${appPath}/deployments/${app!.deployment_id}`;
    await expect(page.getByRole("link", { name: "/data" })).toHaveAttribute(
      "href",
      `/apps/${app!.id}/volumes`,
    );
    const resource = (await (await api.get(appPath)).json()) as App;
    expect(resource.node_id).toBe(node.id);
    expect(resource.image).toMatch(/^vaultwarden\/server:1\.38\.0@sha256:/);
    const mounts = (await (await api.get(`${appPath}/volumes`)).json()) as {
      id: string;
      path: string;
    }[];
    expect(mounts).toMatchObject([{ id: app!.volumes[0]!.id, path: "/data" }]);
    const { env } = (await (await api.get(`${appPath}/env`)).json()) as AppEnv;
    expect(
      env.includes(`DOMAIN=https://${hostname}\n`) &&
        env.includes("SIGNUPS_ALLOWED=false\n") &&
        env.includes("EXTRA_ENV=plain-value\n") &&
        env.includes(`EXTRA_SECRET=${customSecret}\n`) &&
        env.includes(`SMTP_PASSWORD=${smtpPassword}\n`) &&
        env.includes("ADMIN_TOKEN=$argon2id$") &&
        !env.includes(recovery),
    ).toBe(true);
    let container: string | undefined;
    await expect
      .poll(
        async () => {
          const deployment = (await (await api.get(depPath)).json()) as Deployment;
          if (deployment.status === "failed")
            throw new Error(deployment.error || "Vaultwarden failed");
          container = deployment.container_id;
          return deployment.status;
        },
        { timeout: 60_000 },
      )
      .toBe("live");
    if (!container) throw new Error("Vaultwarden did not report a live container");
    const { stdout: mount } = await promisify(execFile)("docker", [
      "inspect",
      "--format",
      '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}',
      container,
    ]);
    expect(mount.trim()).toBe(`pantalan-${app!.id}-volume-${app!.volumes[0]!.id}`);
    await promisify(execFile)("docker", [
      "exec",
      container,
      "sh",
      "-c",
      "test -s /data/db.sqlite3",
    ]);
    const resources = page.getByRole("region", { name: "Resources" });
    await expect(resources.getByText("Live", { exact: true })).toBeVisible();
    await expect(resources.getByText(/HTTPS until/)).toBeInViewport({ ratio: 1 });
    await expect(page.getByText("DNS set by hand")).toBeVisible();
    await expect(page.getByRole("link", { name: `Open ${hostname}` })).toHaveCount(0);
    expect((await vaultwardenHTTPS(ca, "/alive")).status).toBe(200);
    // Vaultwarden itself must accept the original token against its workload hash.
    expect((await vaultwardenHTTPS(ca, "/admin", recovery)).adminCookie).toBe(true);
    await page.screenshot({ path: info.outputPath("vaultwarden-live-setup.png") });
    await page.reload();
    await expect(page.getByRole("heading", { name: "Set up Vaultwarden" })).toBeVisible();
    await expect(page.getByText("Save your recovery values now")).toHaveCount(0);
    await noBrowserPersistence();
    await gotoAfterDockerChange(page, path);
    await page
      .getByRole("region", { name: "Template Setups" })
      .getByRole("link", { name: "Vaultwarden" })
      .press("Enter");
    await expect(page.getByRole("heading", { name: "Set up Vaultwarden" })).toBeVisible();
    await expect(page.getByText("Save your recovery values now")).toHaveCount(0);
    for (const endpoint of [setupList, confirmations[0]!, appPath, depPath, `${depPath}/log`]) {
      const response = await api.get(endpoint);
      expect(response.status()).toBe(200);
      const body = await response.text();
      expect(
        [recovery, smtpPassword, customSecret, "$argon2id$"].some((value) => body.includes(value)),
      ).toBe(false);
    }
  } finally {
    const apps = (await (await api.get(appsPath)).json()) as AppListItem[];
    for (const app of apps) await api.delete(`/api/v1/apps/${app.id}`);
    await api.delete(`/api/v1/projects/${id}`);
  }
});
