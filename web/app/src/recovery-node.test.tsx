import { screen, waitFor } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { expect, test } from "vitest";
import type { RecoveryChecklistResponse } from "@/api/generated/httpapi";
import { json, status } from "@/test/network";
import { anAddedNode } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

test("re-enrollment verifies the survivor and refreshes the inspection without ordinary setup", async () => {
  let connected = false;
  const { user, calls } = renderApp("/recovery", {
    api: {
      "GET /api/v1/recovery": () =>
        json<RecoveryChecklistResponse>({
          recovery_mode: true,
          checklist: {
            access_warning: "Review access",
            state: {
              access_reviewed: true,
              original_fenced: true,
              public_ip: "203.0.113.1",
              activated: true,
              complete: false,
              partially_complete: false,
              resolutions: {},
            },
            inventory: {
              nodes: [
                {
                  node_id: "b1",
                  role: "build",
                  state: "ready",
                  status: connected ? "available" : "unreachable",
                  inventory: { containers: [], volumes: [] },
                },
              ],
              apps: [],
              databases: [],
              orphans: [],
              orphan_volumes: [],
            },
            domains: [],
          },
        }),
      "GET /api/v1/nodes/b1": () =>
        json(anAddedNode({ address: "10.0.0.5", ssh_port: 22, ssh_user: "root" })),
      "GET /api/v1/ssh-keys": () =>
        json([{ id: "pantalan", name: "Pantalan's key", public_key: "ssh-ed25519 test" }]),
      "POST /api/v1/recovery/nodes/b1/reenroll": () => {
        connected = true;
        return status(204);
      },
    },
  });
  await user.click(await screen.findByRole("button", { name: "Re-enroll Node b1" }));
  await screen.findByText("root@10.0.0.5:22");
  const edit = await createAgent().act({
    steps: [
      { ref: "SSH host key fingerprint", action: "setValue", args: ["SHA256:verified"] },
      { ref: "Replacement Dashboard address", action: "setValue", args: ["192.0.2.1:8443"] },
    ],
  });
  expect(edit.ok, edit.error?.message).toBe(true);
  await user.click(screen.getByRole("button", { name: "Replace trust and restart agent" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(screen.queryByRole("button", { name: "Re-enroll Node b1" })).not.toBeInTheDocument();
  const post = calls.find((call) => call.method === "POST");
  expect(await post?.request.json()).toEqual({
    agent_address: "192.0.2.1:8443",
    host_key: "SHA256:verified",
    ssh_key_id: "pantalan",
  });
});
