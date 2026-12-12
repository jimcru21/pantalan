import { act, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Node } from "@/api/generated/domain";
import type {
  AddBuildNode,
  ErrorResponse,
  NewBuildNode,
  NodeListItem,
} from "@/api/generated/httpapi";
import { json } from "@/test/network";
import { anAppNode } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPantalanKey pantalan";
const setupURL = "/api/v1/nodes/b1/setup/stream";

const settingUp: Node = {
  id: "b1",
  role: "build",
  hostname: "",
  state: "setting-up",
  address: "10.0.0.5",
  agent_address: "203.0.113.7:8443",
  ssh_port: 22,
  ssh_user: "root",
  docker_version: "",
};

const addApi = (post = () => json<Node>(settingUp, { status: 202 })) => ({
  "GET /api/v1/nodes": () => json<NodeListItem[]>([anAppNode()]),
  "GET /api/v1/nodes/new": () =>
    json<NewBuildNode>({ public_key: publicKey, agent_address: "203.0.113.7:8443" }),
  "POST /api/v1/nodes": post,
});

// The setup page of b1, and the log stream it opened.
function openSetup() {
  const view = renderApp("/nodes/b1/setup", { api: addApi() });
  const stream = view.eventSources.latest(setupURL);
  if (!stream) throw new Error(`no stream opened on ${setupURL}`);
  act(() => stream.open());
  return { ...view, stream };
}

describe("adding a Build Node", () => {
  it("starts from the Nodes page, shows Pantalan's key and the Node agent's address, and sets the Node up with what the Admin gives", async () => {
    const { user, calls } = renderApp("/nodes", { api: addApi() });

    await user.click(await screen.findByRole("link", { name: "Add Build Node" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Add Build Node" })).toBeVisible();
    expect(screen.getByRole("radio", { name: "Pantalan's key" })).toBeChecked();
    expect(await screen.findByText(publicKey)).toBeVisible();
    expect(screen.getByLabelText("SSH port")).toHaveValue("22");
    expect(screen.getByLabelText("SSH user")).toHaveValue("root");
    const address = screen.getByLabelText("Address the Node agent connects to");
    expect(address).toHaveValue("203.0.113.7:8443");

    await user.type(screen.getByLabelText("Host"), "10.0.0.5");
    await user.clear(address);
    await user.type(address, "10.0.0.1:8443");
    await user.click(screen.getByRole("button", { name: "Add Build Node" }));

    expect(
      await screen.findByRole("heading", { level: 1, name: "Build Node setup" }),
    ).toBeVisible();
    expect(window.location.pathname).toBe("/nodes/b1/setup");
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toEqual({
      host: "10.0.0.5",
      ssh_port: 22,
      ssh_user: "root",
      agent_address: "10.0.0.1:8443",
    } satisfies AddBuildNode);
  });

  it("signs in with a private key the Admin pastes instead of Pantalan's", async () => {
    const { user, calls } = renderApp("/nodes/new", { api: addApi() });
    const pasted =
      "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjE\n-----END OPENSSH PRIVATE KEY-----";

    await user.click(await screen.findByRole("radio", { name: "A private key of my own" }));
    expect(screen.queryByText(publicKey)).not.toBeInTheDocument();
    expect(screen.getByText(/used for this setup only and never kept/i)).toBeVisible();
    await user.type(screen.getByLabelText("Host"), "10.0.0.5");
    // a paste, not typing: user.type would read the key's braces as keys
    await user.click(screen.getByLabelText("Private key"));
    await user.paste(pasted);
    await user.click(screen.getByRole("button", { name: "Add Build Node" }));

    expect(
      await screen.findByRole("heading", { level: 1, name: "Build Node setup" }),
    ).toBeVisible();
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toEqual({
      host: "10.0.0.5",
      ssh_port: 22,
      ssh_user: "root",
      agent_address: "203.0.113.7:8443",
      private_key: pasted,
    } satisfies AddBuildNode);
  });

  it.each([
    "this key is protected by a passphrase, which Pantalan can't use: paste a key with no passphrase, or use Pantalan's key",
    "this isn't an SSH private key: paste the whole private key, from its BEGIN line to its END line",
  ])("shows a pasted key refused (%s) beside the key", async (refusal) => {
    const { user } = renderApp("/nodes/new", {
      api: addApi(() =>
        json<ErrorResponse>({ error: refusal, field: "private_key" }, { status: 400 }),
      ),
    });

    await user.click(await screen.findByRole("radio", { name: "A private key of my own" }));
    await user.type(screen.getByLabelText("Host"), "10.0.0.5");
    await user.click(screen.getByLabelText("Private key"));
    await user.paste("not a key");
    await user.click(screen.getByRole("button", { name: "Add Build Node" }));

    expect(await screen.findByText(refusal)).toBeVisible();
    const key = screen.getByLabelText("Private key");
    expect(key).toHaveAttribute("aria-invalid", "true");
    expect(key).toHaveFocus();
    expect(window.location.pathname).toBe("/nodes/new");
  });

  it("says why a second Build Node is refused, keeping what was typed", async () => {
    const { user } = renderApp("/nodes/new", {
      api: addApi(() =>
        json<ErrorResponse>(
          { error: "this version of Pantalan supports one Build Node, and it has one" },
          { status: 409 },
        ),
      ),
    });

    const host = await screen.findByLabelText("Host");
    await user.type(host, "10.0.0.6");
    await user.click(screen.getByRole("button", { name: "Add Build Node" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "this version of Pantalan supports one Build Node",
    );
    expect(host).toHaveValue("10.0.0.6");
    expect(window.location.pathname).toBe("/nodes/new");
  });

  it("shows a field the server refuses beside that field", async () => {
    const { user } = renderApp("/nodes/new", {
      api: addApi(() =>
        json<ErrorResponse>(
          { error: "give the host and port the Node agent connects to", field: "agent_address" },
          { status: 400 },
        ),
      ),
    });

    await user.type(await screen.findByLabelText("Host"), "10.0.0.5");
    await user.click(screen.getByRole("button", { name: "Add Build Node" }));

    expect(
      await screen.findByText("give the host and port the Node agent connects to"),
    ).toBeVisible();
    expect(screen.getByLabelText("Address the Node agent connects to")).toHaveAttribute(
      "aria-invalid",
      "true",
    );
  });
});

describe("a Build Node's setup", () => {
  it("shows its log as it happens, the server's host key fingerprint included, then that the Node is ready", async () => {
    const { stream } = openSetup();
    const log = await screen.findByRole("log", { name: "Setup log" });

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
    expect(await screen.findByText("The Build Node is ready.")).toBeVisible();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("names the step that failed and why", async () => {
    const { stream } = openSetup();
    await screen.findByRole("log", { name: "Setup log" });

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
