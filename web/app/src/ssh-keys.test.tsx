import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { SSHKey } from "@/api/generated/domain";
import type { ErrorResponse, SaveSSHKey } from "@/api/generated/httpapi";
import { json, status } from "@/test/network";
import { overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const pantalans: SSHKey = {
  id: "pantalan",
  name: "Pantalan's key",
  public_key: "ssh-ed25519 AAAAPantalan pantalan",
};
const laptop: SSHKey = {
  id: "k1",
  name: "laptop",
  public_key: "ssh-ed25519 AAAALaptop pantalan",
  created_at: "2026-12-01T10:00:00Z",
};

describe("the SSH keys page", () => {
  it("is in the sidebar and lists Pantalan's key, which can't be deleted, then the saved ones", async () => {
    const { user } = renderApp("/", {
      api: { ...overviewApi(), "GET /api/v1/ssh-keys": () => json([pantalans, laptop]) },
    });
    await user.click(await screen.findByRole("link", { name: "SSH keys" }));

    expect(await screen.findByRole("heading", { level: 1, name: "SSH keys" })).toBeVisible();
    const rows = within(await screen.findByRole("table", { name: "SSH keys" }))
      .getAllByRole("row")
      .slice(1);
    expect(rows.map((r) => within(r).getAllByRole("cell")[0]!.textContent)).toEqual([
      "Pantalan's keyMade by Pantalan",
      "laptop",
    ]);
    expect(within(rows[0]!).getByText(pantalans.public_key)).toBeInTheDocument();
    expect(within(rows[0]!).queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
    expect(within(rows[1]!).getByRole("button", { name: "Delete" })).toBeInTheDocument();
  });

  it("saves a pasted private key under a name", async () => {
    let saved: SSHKey[] = [pantalans];
    const { user, calls } = renderApp("/ssh-keys", {
      api: {
        "GET /api/v1/ssh-keys": () => json(saved),
        "POST /api/v1/ssh-keys": () => {
          saved = [pantalans, laptop];
          return json(laptop, { status: 201 });
        },
      },
    });

    await user.click(await screen.findByRole("button", { name: "Add SSH key" }));
    const dialog = await screen.findByRole("dialog", { name: "Add SSH key" });
    await user.type(within(dialog).getByLabelText("Name"), "laptop");
    await user.click(within(dialog).getByLabelText("Private key"));
    await user.paste("-----BEGIN OPENSSH PRIVATE KEY-----\nkey\n-----END OPENSSH PRIVATE KEY-----");
    await user.click(within(dialog).getByRole("button", { name: "Save key" }));

    expect(await screen.findByText("laptop")).toBeInTheDocument();
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toEqual({
      name: "laptop",
      private_key: "-----BEGIN OPENSSH PRIVATE KEY-----\nkey\n-----END OPENSSH PRIVATE KEY-----",
    } satisfies SaveSSHKey);
  });

  it("shows a refused key beside the key", async () => {
    const refusal = "this key is protected by a passphrase, which Pantalan can't use";
    const { user } = renderApp("/ssh-keys", {
      api: {
        "GET /api/v1/ssh-keys": () => json([pantalans]),
        "POST /api/v1/ssh-keys": () =>
          json<ErrorResponse>({ error: refusal, field: "private_key" }, { status: 400 }),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Add SSH key" }));
    const dialog = await screen.findByRole("dialog", { name: "Add SSH key" });
    await user.type(within(dialog).getByLabelText("Name"), "work");
    await user.click(within(dialog).getByLabelText("Private key"));
    await user.paste("encrypted");
    await user.click(within(dialog).getByRole("button", { name: "Save key" }));

    expect(await within(dialog).findByText(refusal)).toBeVisible();
    expect(within(dialog).getByLabelText("Private key")).toHaveAttribute("aria-invalid", "true");
  });

  it("deletes a saved key once asked to confirm", async () => {
    let saved: SSHKey[] = [pantalans, laptop];
    const { user, calls } = renderApp("/ssh-keys", {
      api: {
        "GET /api/v1/ssh-keys": () => json(saved),
        "DELETE /api/v1/ssh-keys/k1": () => {
          saved = [pantalans];
          return status(204);
        },
      },
    });

    await user.click(await screen.findByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("dialog", { name: "Delete laptop?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete key" }));

    await expect.poll(() => screen.queryByText("laptop")).toBeNull();
    expect(calls.some((c) => c.method === "DELETE" && c.path === "/api/v1/ssh-keys/k1")).toBe(true);
  });
});
