import { act, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Firewall, Node, SSHKey } from "@/api/generated/domain";
import type { AddNode, NewBuildNode, NodeDetail, NodeUsage } from "@/api/generated/httpapi";
import { json } from "@/test/network";
import { anAddedNode } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPantalanKey pantalan";
const broken = anAddedNode({
  status: { level: "unreachable", reasons: ["Its Node agent isn't connected"] },
  address: "10.0.0.5",
  ssh_port: 2222,
  ssh_user: "alice",
  agent_address: "203.0.113.7:8443",
});
const b1: Node = {
  id: "b1",
  role: "build",
  name: "build-1",
  hostname: "build-1",
  state: "ready",
  address: "10.0.0.5",
  agent_address: "203.0.113.7:8443",
  ssh_port: 2222,
  ssh_user: "alice",
  docker_version: "",
};

const againApi = {
  "GET /api/v1/nodes/b1": () => json<NodeDetail>(broken),
  "GET /api/v1/nodes/b1/ssh": () => json({ state: "unavailable" }),
  "GET /api/v1/nodes/b1/ssh/protection": () => json({ state: "unavailable" }),
  "GET /api/v1/nodes/b1/usage": () =>
    json<NodeUsage>({ range: "1h", step_seconds: 60, buckets: [] }),
  "GET /api/v1/nodes/b1/firewall": () =>
    json<Firewall>({
      state: "not_installed",
      rules: [],
      required_ports: [],
      ssh_ports: [],
      default_allows: false,
      published_containers: [],
      ssh_to_open: [],
      turning_on: false,
    }),
  "GET /api/v1/nodes/new": () =>
    json<NewBuildNode>({ public_key: publicKey, agent_address: "198.51.100.1:8443" }),
  "GET /api/v1/ssh-keys": () =>
    json<SSHKey[]>([{ id: "pantalan", name: "Pantalan's key", public_key: publicKey }]),
  "POST /api/v1/nodes/b1/setup": () => json<Node>(b1, { status: 202 }),
};

describe("setting a Node up again", () => {
  it("is offered on an added Node's page and asks for the SSH details, key and address, filled in with the Node's", async () => {
    const { user, calls } = renderApp("/nodes/b1", { api: againApi });

    await user.click(await screen.findByRole("link", { name: "Set up again" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Set up again" })).toBeVisible();
    expect(window.location.pathname).toBe("/nodes/b1/setup-again");
    expect(await screen.findByLabelText("Host")).toHaveValue("10.0.0.5");
    expect(screen.getByLabelText("SSH port")).toHaveValue("2222");
    expect(screen.getByLabelText("SSH user")).toHaveValue("alice");
    const address = screen.getByLabelText("Address the Node agent connects to");
    expect(address).toHaveValue("203.0.113.7:8443");
    expect(screen.getByLabelText("Sign in with")).toHaveValue("pantalan");
    expect(await screen.findByText(publicKey)).toBeVisible();
    expect(
      screen.getByRole("option", { name: "A private key pasted for this setup only" }),
    ).toBeInTheDocument();

    await user.clear(address);
    await user.type(address, "10.0.0.1:8443");
    await user.click(screen.getByRole("button", { name: "Set up again" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Node setup" })).toBeVisible();
    expect(window.location.pathname).toBe("/nodes/b1/setup");
    const post = calls.find((c) => c.method === "POST");
    expect(post?.request.url).toMatch(/\/api\/v1\/nodes\/b1\/setup$/);
    expect(await post?.request.json()).toEqual({
      host: "10.0.0.5",
      ssh_port: 2222,
      ssh_user: "alice",
      agent_address: "10.0.0.1:8443",
      ssh_key_id: "pantalan",
    } satisfies AddNode);
  });

  it("says a failed setup again left the Node as it was", async () => {
    const { eventSources } = renderApp("/nodes/b1/setup?again", { api: againApi });
    await screen.findByRole("log", { name: "Setup log" });
    const stream = await vi.waitUntil(() => eventSources.latest("/api/v1/nodes/b1/setup/stream"));
    act(() => stream.open());

    act(() => {
      stream.emit(
        "==> Running a test build\n==> Setup failed while running a test build: ERROR: no space left on device\n",
      );
      stream.emit("failed", { type: "done" });
    });

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(
      "Setup failed while running a test build: ERROR: no space left on device",
    );
    expect(alert).toHaveTextContent("The Node is as it was");
    expect(alert).not.toHaveTextContent("no Node was added");
  });
});
