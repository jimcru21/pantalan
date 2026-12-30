// Starts the built binary for the suite and stops it afterwards: a fresh
// data dir, an Admin made with `pantalan admin create`, then `pantalan
// serve` on free loopback ports. The tests find it through the environment
// (server.ts). PANTALAN_BIN overrides the binary (default: make build's
// bin/pantalan).
import { execFile, spawn } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { existsSync } from "node:fs";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { request } from "@playwright/test";
import { serverEnv } from "./server";

const username = "alice";

export async function readSmokeCatalog() {
  const read = async (path: string) =>
    JSON.parse(await readFile(new URL(path, import.meta.url), "utf8")) as {
      schemaVersion: number;
      templates: unknown[];
    };
  const catalog = await read("vaultwarden-catalog.json");
  const shared = await read("../../../internal/httpapi/testdata/catalog-shared-placement.json");
  catalog.templates.push(...shared.templates);
  return Buffer.from(JSON.stringify(catalog));
}

export default async function globalSetup() {
  const bin =
    process.env.PANTALAN_BIN ?? fileURLToPath(new URL("../../../bin/pantalan", import.meta.url));
  if (!existsSync(bin)) throw new Error(`no binary at ${bin}: run make build first`);

  const dataDir = await mkdtemp(join(tmpdir(), "pantalan-smoke-"));
  const [dashboardPort, adminToolsPort, proxyPort, proxyTLSPort] = [
    await freePort(),
    await freePort(),
    await freePort(),
    await freePort(),
  ];
  const env = {
    ...process.env,
    PANTALAN_DATA_DIR: dataDir,
    PANTALAN_DASHBOARD_ADDR: `127.0.0.1:${dashboardPort}`,
    PANTALAN_ADMIN_TOOLS_ADDR: `127.0.0.1:${adminToolsPort}`,
    PANTALAN_PROXY_ADDR: `127.0.0.1:${proxyPort}`,
    PANTALAN_PROXY_TLS_ADDR: `127.0.0.1:${proxyTLSPort}`,
    PANTALAN_ADMIN_TOKEN: randomBytes(16).toString("hex"),
    PANTALAN_WEBHOOK_SECRET: randomBytes(16).toString("hex"),
    // A documentation address, so the suite never looks the Public IP up.
    PANTALAN_PUBLIC_IP: "203.0.113.10",
  };

  // The generated password is printed alone on stdout.
  const created = await promisify(execFile)(bin, ["admin", "create", "--username", username], {
    env,
  });
  const password = created.stdout.trim();

  // Seed the accepted bytes before serving; the review smoke exercises the real API without GitHub.
  // Vaultwarden is from pantalan-templates@349cafbf8d3562597bebc9079fde491871f86f0e; Workbench is an offline Setup fixture.
  const catalog = await readSmokeCatalog();
  const db = new DatabaseSync(join(dataDir, "pantalan.db"));
  try {
    db.prepare(
      "INSERT INTO catalog(id, repository, tag, sha256, content) VALUES (1, ?, ?, ?, ?)",
    ).run(
      "jimcru21/pantalan-templates",
      "catalog-v1.2.3",
      createHash("sha256").update(catalog).digest("hex"),
      catalog,
    );
  } finally {
    db.close();
  }

  let output = "";
  const serve = spawn(bin, ["serve"], { env, stdio: ["ignore", "pipe", "pipe"] });
  serve.stdout.on("data", (chunk) => (output += chunk));
  serve.stderr.on("data", (chunk) => (output += chunk));
  const exited = new Promise<number | null>((resolve) => serve.on("exit", resolve));

  const url = `https://127.0.0.1:${dashboardPort}`;
  const stop = async () => {
    serve.kill("SIGTERM");
    await exited;
    await rm(dataDir, { recursive: true, force: true });
  };
  try {
    await untilHealthy(url, exited);
  } catch (err) {
    await stop();
    throw new Error(`${(err as Error).message}\n--- pantalan serve output ---\n${output}`, {
      cause: err,
    });
  }

  Object.assign(
    process.env,
    serverEnv({ url, username, password, adminToken: env.PANTALAN_ADMIN_TOKEN }),
    {
      PANTALAN_SMOKE_WEBHOOK_SECRET: env.PANTALAN_WEBHOOK_SECRET,
      PANTALAN_SMOKE_PROXY_URL: `http://127.0.0.1:${proxyPort}`,
      PANTALAN_SMOKE_PROXY_TLS_URL: `https://127.0.0.1:${proxyTLSPort}`,
      PANTALAN_SMOKE_DATA_DIR: dataDir,
      PANTALAN_SMOKE_BIN: bin,
    },
  );
  return stop;
}

/** A TCP port nothing listens on right now. */
function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const server = createServer();
    server.on("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const address = server.address();
      server.close(() => resolve(typeof address === "object" && address ? address.port : 0));
    });
  });
}

/** Waits for /healthz to answer 200, failing if serve exits first. */
async function untilHealthy(url: string, exited: Promise<number | null>) {
  let code: number | null | undefined;
  void exited.then((c) => (code = c));
  const api = await request.newContext({ baseURL: url, ignoreHTTPSErrors: true });
  try {
    const deadline = Date.now() + 30_000;
    while (Date.now() < deadline) {
      if (code !== undefined) throw new Error(`pantalan serve exited with ${code}`);
      const ok = await api
        .get("/healthz")
        .then((res) => res.ok())
        .catch(() => false);
      if (ok) return;
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
    throw new Error(`pantalan serve didn't answer ${url}/healthz within 30 s`);
  } finally {
    await api.dispose();
  }
}
