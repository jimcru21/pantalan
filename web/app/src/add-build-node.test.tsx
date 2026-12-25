import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Node, SSHKey } from "@/api/generated/domain";
import type { AddNode, ErrorResponse, NewBuildNode, NodeListItem } from "@/api/generated/httpapi";
import { json } from "@/test/network";
import { anAppNode, imageCleanupApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

type User = ReturnType<typeof renderApp>["user"];

const publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPantalanKey pantalan";
const setupURL = "/api/v1/nodes/b1/setup/stream";

const settingUp: Node = {
  id: "b1",
  role: "build",
  name: "10.0.0.5",
  hostname: "",
  state: "setting-up",
  address: "10.0.0.5",
  agent_address: "203.0.113.7:8443",
  ssh_port: 22,
  ssh_user: "root",
  docker_version: "",
};

const laptopKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAILaptopKey pantalan";
const keys: SSHKey[] = [
  { id: "pantalan", name: "Pantalan's key", public_key: publicKey },
  { id: "k1", name: "laptop", public_key: laptopKey, created_at: "2026-12-01T10:00:00Z" },
];

const addApi = (post = () => json<Node>(settingUp, { status: 202 })) => ({
  ...imageCleanupApi,
  "GET /api/v1/nodes": () => json<NodeListItem[]>([anAppNode()]),
  "GET /api/v1/ssh-keys": () => json<SSHKey[]>(keys),
  "GET /api/v1/nodes/new": () =>
    json<NewBuildNode>({ public_key: publicKey, agent_address: "203.0.113.7:8443" }),
  "POST /api/v1/nodes": post,
});

// The setup page of b1, and the log stream it opened.
async function openSetup() {
  const { eventSources } = renderApp("/nodes/b1/setup", { api: addApi() });
  const log = await screen.findByRole("log", { name: "Setup log" });
  const stream = await vi.waitUntil(() => eventSources.latest(setupURL));
  act(() => stream.open());
  return { log, stream };
}

// Opens Add Node from the Nodes page, and returns its dialog.
async function openAdd(user: User) {
  await user.click(await screen.findByRole("button", { name: "Add Node" }));
  return screen.findByRole("dialog", { name: "Add Node" });
}

describe("adding a Node", () => {
  it("starts from the Nodes page, shows Pantalan's key and the Node agent's address, and sets the Node up with what the Admin gives", async () => {
    const { user, calls } = renderApp("/nodes", { api: addApi() });

    const dialog = await openAdd(user);
    await user.selectOptions(within(dialog).getByLabelText("Role"), "Build Node");

    expect(window.location.pathname).toBe("/nodes");
    expect(await within(dialog).findByText(publicKey)).toBeVisible();
    expect(screen.getByLabelText("Sign in with")).toHaveValue("pantalan");
    expect(screen.getByLabelText("SSH port")).toHaveValue("22");
    expect(screen.getByLabelText("SSH user")).toHaveValue("root");
    const address = screen.getByLabelText("Address the Node agent connects to");
    expect(address).toHaveValue("203.0.113.7:8443");

    await user.type(screen.getByLabelText("Host"), "10.0.0.5");
    await user.clear(address);
    await user.type(address, "10.0.0.1:8443");
    await user.click(within(dialog).getByRole("button", { name: "Add Node" }));

    await waitFor(() => {
      expect(screen.getByRole("heading", { level: 1, name: "Node setup" })).toBeVisible();
      expect(window.location.pathname).toBe("/nodes/b1/setup");
    });
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toEqual({
      role: "build",
      host: "10.0.0.5",
      ssh_port: 22,
      ssh_user: "root",
      agent_address: "10.0.0.1:8443",
      ssh_key_id: "pantalan",
    } satisfies AddNode);
  });

  it("adds an App Node unless told otherwise, saying its server needs ports 80 and 443 free", async () => {
    const { user, calls } = renderApp("/nodes", { api: addApi() });

    const dialog = await openAdd(user);

    expect(within(dialog).getByLabelText("Role")).toHaveValue("app");
    expect(dialog).toHaveAccessibleDescription(/Ports 80 and 443 free, for an App Node's proxy/);
    await user.type(within(dialog).getByLabelText("Host"), "10.0.0.6");
    await user.click(within(dialog).getByRole("button", { name: "Add Node" }));

    await screen.findByRole("heading", { level: 1, name: "Node setup" });
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toMatchObject({ role: "app", host: "10.0.0.6" });
  });

  it("signs in with a saved SSH key, showing its public key", async () => {
    const { user, calls } = renderApp("/nodes", { api: addApi() });
    const dialog = await openAdd(user);

    await user.selectOptions(await within(dialog).findByLabelText("Sign in with"), "laptop");
    expect(within(dialog).getByText(laptopKey)).toBeVisible();
    expect(within(dialog).queryByText(publicKey)).not.toBeInTheDocument();
    await user.type(within(dialog).getByLabelText("Host"), "10.0.0.5");
    await user.click(within(dialog).getByRole("button", { name: "Add Node" }));

    await screen.findByRole("heading", { level: 1, name: "Node setup" });
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toMatchObject({ ssh_key_id: "k1" });
  });

  it("signs in with a private key the Admin pastes instead of Pantalan's", async () => {
    const { user, calls } = renderApp("/nodes", { api: addApi() });
    const pasted =
      "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjE\n-----END OPENSSH PRIVATE KEY-----";

    const dialog = await openAdd(user);
    await user.selectOptions(
      await within(dialog).findByLabelText("Sign in with"),
      "A private key pasted for this setup only",
    );
    expect(screen.queryByText(publicKey)).not.toBeInTheDocument();
    expect(screen.getByText(/used for this setup only and never kept/i)).toBeVisible();
    await user.type(screen.getByLabelText("Host"), "10.0.0.5");
    // a paste, not typing: user.type would read the key's braces as keys
    await user.click(screen.getByLabelText("Private key"));
    await user.paste(pasted);
    await user.click(within(dialog).getByRole("button", { name: "Add Node" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Node setup" })).toBeVisible();
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toEqual({
      role: "app",
      host: "10.0.0.5",
      ssh_port: 22,
      ssh_user: "root",
      agent_address: "203.0.113.7:8443",
      private_key: pasted,
    } satisfies AddNode);
  });

  it.each([
    "this key is protected by a passphrase, which Pantalan can't use: paste a key with no passphrase, or use Pantalan's key",
    "this isn't an SSH private key: paste the whole private key, from its BEGIN line to its END line",
  ])("shows a pasted key refused (%s) beside the key", async (refusal) => {
    const { user } = renderApp("/nodes", {
      api: addApi(() =>
        json<ErrorResponse>({ error: refusal, field: "private_key" }, { status: 400 }),
      ),
    });

    const dialog = await openAdd(user);
    await user.selectOptions(
      await within(dialog).findByLabelText("Sign in with"),
      "A private key pasted for this setup only",
    );
    await user.type(screen.getByLabelText("Host"), "10.0.0.5");
    await user.click(screen.getByLabelText("Private key"));
    await user.paste("not a key");
    await user.click(within(dialog).getByRole("button", { name: "Add Node" }));

    expect(await screen.findByText(refusal)).toBeVisible();
    const key = screen.getByLabelText("Private key");
    expect(key).toHaveAttribute("aria-invalid", "true");
    expect(key).toHaveFocus();
    expect(window.location.pathname).toBe("/nodes");
  });

  it("says why a second Build Node is refused, keeping what was typed", async () => {
    const { user } = renderApp("/nodes", {
      api: addApi(() =>
        json<ErrorResponse>(
          { error: "this version of Pantalan supports one Build Node, and it has one" },
          { status: 409 },
        ),
      ),
    });

    const dialog = await openAdd(user);
    const host = await within(dialog).findByLabelText("Host");
    await user.type(host, "10.0.0.6");
    await user.click(within(dialog).getByRole("button", { name: "Add Node" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "this version of Pantalan supports one Build Node",
    );
    expect(host).toHaveValue("10.0.0.6");
    expect(window.location.pathname).toBe("/nodes");
  });

  it("shows a field the server refuses beside that field", async () => {
    const { user } = renderApp("/nodes", {
      api: addApi(() =>
        json<ErrorResponse>(
          { error: "give the host and port the Node agent connects to", field: "agent_address" },
          { status: 400 },
        ),
      ),
    });

    const dialog = await openAdd(user);
    await user.type(await within(dialog).findByLabelText("Host"), "10.0.0.5");
    await user.click(within(dialog).getByRole("button", { name: "Add Node" }));

    expect(
      await screen.findByText("give the host and port the Node agent connects to"),
    ).toBeVisible();
    expect(screen.getByLabelText("Address the Node agent connects to")).toHaveAttribute(
      "aria-invalid",
      "true",
    );
  });

  it("offers only App Nodes while there is a Build Node already, saying it is the most there can be", async () => {
    const { user } = renderApp("/nodes", {
      api: {
        ...addApi(),
        "GET /api/v1/nodes": () =>
          json<NodeListItem[]>([
            anAppNode(),
            {
              id: "b1",
              role: "build",
              name: "build-1",
              hostname: "build-1",
              status: { level: "ok", reasons: [] },
            },
          ]),
      },
    });

    await screen.findByRole("table", { name: "Nodes" });
    expect(screen.queryByRole("region", { name: "No Build Node" })).not.toBeInTheDocument();
    const dialog = await openAdd(user);
    expect(within(dialog).getByRole("option", { name: "App Node" })).toBeEnabled();
    expect(
      within(dialog).getByRole("option", {
        name: "Build Node: there is one, the most this version supports",
      }),
    ).toBeDisabled();
  });
});

describe("a Node's setup", () => {
  it("shows its log as it happens, the server's host key fingerprint included, then that the Node is ready", async () => {
    const { log, stream } = await openSetup();

    act(() =>
      stream.emit(
        "==> Signing in\nSigned in to 10.0.0.5:22 as root. The server's SSH host key fingerprint is SHA256:abc.\n",
        { id: "90" },
      ),
    );
    expect(log).toHaveTextContent("SHA256:abc");
    act(() =>
      stream.emit(
        "==> Waiting for the Node agent to connect\n==> Marking the Node ready\nbuild-1 is ready.\n",
        { id: "180" },
      ),
    );
    act(() => stream.emit("ready", { type: "done" }));

    expect(log).toHaveTextContent("build-1 is ready.");
    expect(await screen.findByText("The Node is ready.")).toBeVisible();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("names the step that failed and why", async () => {
    const { stream } = await openSetup();

    act(() =>
      stream.emit(
        "==> Checking the user is root or can sudo without a password\n==> Setup failed while checking the user is root or can sudo without a password: bob is neither root nor can sudo without a password\n",
        { id: "200" },
      ),
    );
    act(() => stream.emit("failed", { type: "done" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(
      "Setup failed while checking the user is root or can sudo without a password: bob is neither root nor can sudo without a password",
    );
    expect(within(alert).getByText(/So no Node was added/)).toBeInTheDocument();
  });
});
