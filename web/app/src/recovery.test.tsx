import { screen, within } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { expect, test } from "vitest";
import {
  RecoveryAppPrefix,
  RecoveryCertificatePrefix,
  RecoveryDNSPrefix,
  RecoveryNodePrefix,
} from "@/api/generated/domain";
import type { RecoveryChecklistResponse } from "@/api/generated/httpapi";
import {
  RecoveryAcknowledged,
  type RecoveryChecklist,
  type RecoveryDecision,
  type RecoveryDomainReview,
} from "@/api/generated/service";
import { json, status } from "@/test/network";
import { renderApp } from "@/test/render";

function checklist(): RecoveryChecklist {
  return {
    access_warning: "Credentials revoked after the Installation Backup was created may work again.",
    state: {
      access_reviewed: false,
      original_fenced: false,
      public_ip: "",
      activated: false,
      complete: false,
      partially_complete: false,
      resolutions: {},
    },
    inventory: {
      nodes: [
        {
          node_id: "old-worker",
          role: "app",
          state: "ready",
          status: "unreachable",
          inventory: { containers: [], volumes: [] },
        },
      ],
      apps: [
        {
          app_id: "notes",
          node_id: "node",
          status: "missing",
          observed: [],
          expected_volume_names: ["notes-data"],
          missing_volume_ids: ["data"],
          removed_volume_ids: [],
        },
      ],
      databases: [],
      orphans: [],
      orphan_volumes: [],
    },
    domains: [],
  };
}

const path = "/api/v1/recovery";
const respond = (value: RecoveryChecklist) =>
  json<RecoveryChecklistResponse>({ recovery_mode: true, checklist: value });
const agent = createAgent();
const namedButton = (name: string) => screen.getByRole("button", { name });

test("uses the service's Node protection instead of offering an adoption it will refuse", async () => {
  const value = checklist();
  value.local_point = "point";
  value.restored_release = "v0.22.0";
  value.state.activated = true;
  value.inventory.databases.push({
    database_id: "ledger",
    node_id: "old-worker",
    status: "unverified",
    blocked_node_id: "old-worker",
    credential_status: "unverified",
    observed: [
      {
        node_id: "old-worker",
        saved: false,
        container: { id: "redis-id", name: "redis", state: "running" },
      },
    ],
    volume_present: true,
  });
  renderApp("/recovery", { api: { [`GET ${path}`]: () => respond(value) } });

  expect(await screen.findByRole("link", { name: "Node connectivity" })).toHaveAttribute(
    "href",
    "#node-connectivity",
  );
  expect(screen.queryByRole("button", { name: "Adopt observed Database" })).not.toBeInTheDocument();
});

test("gates activation, reports failed decisions, and reloads acknowledged blocks from the server", async () => {
  const value = checklist();
  const decisions: RecoveryDecision[] = [];
  const { user, reload } = renderApp("/recovery", {
    api: {
      [`GET ${path}`]: () => respond(value),
      [`POST ${path}/actions`]: async (request) => {
        const decision: RecoveryDecision = await request.json();
        decisions.push(decision);
        switch (decision.action) {
          case "review-access":
            value.state.access_reviewed = true;
            break;
          case "fence-original":
            value.state.original_fenced = true;
            break;
          case "confirm-public-ip":
            if (decision.public_ip !== "203.0.113.10") {
              return json(
                { error: "Give the replacement Node's Public IPv4 address", field: "public_ip" },
                { status: 400 },
              );
            }
            value.state.public_ip = decision.public_ip;
            break;
          case "activate":
            value.state.activated = true;
            break;
          case "acknowledge-node":
            value.state.resolutions[RecoveryNodePrefix + decision.id] = RecoveryAcknowledged;
            break;
          case "acknowledge-app":
            value.state.resolutions[RecoveryAppPrefix + decision.id] = RecoveryAcknowledged;
            break;
          case "complete":
            value.state.partially_complete = true;
            break;
          default:
            throw new Error(`Unexpected decision ${decision.action}`);
        }
        return status(204);
      },
    },
  });

  await screen.findByText(/credentials revoked after/i);
  expect(
    screen.getByText(/review external connections before marking access reviewed/),
  ).toBeVisible();
  expect(namedButton("Activate resolved resources")).toBeDisabled();
  await user.click(namedButton("Mark access reviewed"));
  await within(screen.getByRole("region", { name: "Identity and access" })).findByText(
    "Access review acknowledged.",
  );
  expect(screen.getByText(/External connection review acknowledged/)).toBeVisible();
  await user.click(namedButton("Acknowledge original Node is fenced"));
  expect(namedButton("Activate resolved resources")).toBeDisabled();

  const edit = await agent.act({
    steps: [{ ref: "Replacement Public IPv4", action: "setValue", args: ["bad-ip"] }],
  });
  expect(edit.ok, edit.error?.message).toBe(true);
  await user.click(namedButton("Confirm Public IP"));
  const message = "Give the replacement Node's Public IPv4 address";
  await screen.findByText(message);
  const input = screen.getByRole("textbox", { name: "Replacement Public IPv4" });
  expect(input).toHaveFocus();
  expect(input).toBeInvalid();
  expect(input).toHaveAccessibleDescription(message);
  expect(namedButton("Activate resolved resources")).toBeDisabled();
  await user.clear(input);
  await user.type(input, "203.0.113.10");
  await user.click(namedButton("Confirm Public IP"));
  await screen.findByText("203.0.113.10");
  await user.click(namedButton("Activate resolved resources"));
  await user.click(namedButton("Acknowledge Node old-worker"));
  await user.click(namedButton("Acknowledge App notes"));
  await user.click(namedButton("Check completion"));
  await screen.findByText("Partial completion saved.");
  reload();
  await screen.findByText("Partial completion saved.");
  expect(screen.getAllByText(/Acknowledged · still blocked/)).toHaveLength(2);
  expect(screen.getByText(/Missing on the assigned Node/)).toBeVisible();
  expect(decisions.map(({ action }) => action)).not.toContain("accept-empty-volumes");
});

test("shows current DNS conflicts and binds changes to the exact reviewed plan", async () => {
  const value = checklist();
  value.state.activated = true;
  value.state.public_ip = "203.0.113.10";
  value.domains.push({
    hostname: "dash.example.test",
    node_id: "node",
    dashboard: true,
    authority: "letsencrypt",
  });
  const dns: RecoveryDomainReview["dns"] = {
    hostname: "dash.example.test",
    node_id: "node",
    public_ip: "203.0.113.10",
    replacement_ip: "203.0.113.10",
    authority: "letsencrypt",
    proxied: false,
    manual: false,
    action: "conflict",
    reconciled: false,
    conflict: "Adjust conflicting records independently.",
    token: "conflict",
    records: [
      {
        id: "record",
        type: "A",
        content: "192.0.2.1",
        proxied: false,
        modified_on: "now",
        managed: false,
      },
    ],
  };
  const { user } = renderApp("/recovery", {
    api: {
      [`GET ${path}`]: () => respond(value),
      [`GET ${path}/domains/dash.example.test`]: () =>
        json<RecoveryDomainReview>({
          dns,
          certificate: {
            hostname: dns.hostname,
            node_id: dns.node_id,
            authority: dns.authority,
            held: false,
            expired: false,
          },
        }),
      [`POST ${path}/actions`]: async (request) => {
        expect(await request.json()).toEqual({
          action: "apply-dns",
          id: dns.hostname,
          token: "reviewed-update",
        });
        dns.conflict = "The live records no longer match the proposed change.";
        dns.action = "conflict";
        return json({ error: "DNS review is stale" }, { status: 409 });
      },
    },
  });
  const review = await screen.findByRole("button", { name: "Review dash.example.test" });
  await user.click(review);
  await screen.findByText(/Adjust conflicting records independently/);
  expect(screen.queryByRole("button", { name: /Apply DNS/ })).not.toBeInTheDocument();
  dns.action = "update";
  dns.conflict = undefined;
  dns.token = "reviewed-update";
  dns.record_id = "record";
  await user.click(namedButton("Refresh inspection"));
  await user.click(
    await screen.findByRole("button", { name: "Review DNS change for dash.example.test" }),
  );
  const dialog = screen.getByRole("dialog");
  expect(dialog).toHaveTextContent("192.0.2.1");
  expect(dialog).toHaveTextContent("203.0.113.10");
  await user.click(within(dialog).getByRole("button", { name: "Apply DNS change" }));
  expect(await within(dialog).findByRole("alert")).toHaveTextContent("DNS review is stale");
  await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
  await screen.findByText(/The live records no longer match the proposed change/);
});

test("rechecks previously approved DNS and Certificates on reload without offering hidden changes", async () => {
  const value = checklist();
  value.state.activated = true;
  value.state.public_ip = "203.0.113.10";
  const hostname = "dash.example.test";
  value.domains.push({ hostname, node_id: "node", dashboard: true, authority: "letsencrypt" });
  value.state.resolutions[RecoveryDNSPrefix + hostname] = "approved-dns";
  value.state.resolutions[RecoveryCertificatePrefix + hostname] = "node";

  const liveCheck = Promise.withResolvers<void>();
  let drifted = false;
  const { user, reload } = renderApp("/recovery", {
    api: {
      [`GET ${path}`]: () => respond(value),
      [`GET ${path}/domains/${hostname}`]: async () => {
        await liveCheck.promise;
        return json<RecoveryDomainReview>({
          dns: {
            hostname,
            node_id: "node",
            public_ip: value.state.public_ip,
            replacement_ip: value.state.public_ip,
            authority: "letsencrypt",
            proxied: false,
            manual: false,
            records: [
              {
                id: "original",
                type: "A",
                content: drifted ? "192.0.2.1" : value.state.public_ip,
                proxied: false,
                modified_on: "now",
                managed: true,
              },
            ],
            record_id: "original",
            action: drifted ? "update" : "none",
            reconciled: !drifted,
            token: drifted ? "new-preview" : "approved-dns",
          },
          certificate: {
            hostname,
            node_id: "node",
            authority: "letsencrypt",
            held: true,
            expired: false,
          },
        });
      },
    },
  });
  const dnsSection = () => within(screen.getByRole("region", { name: "Public IP and DNS" }));
  await screen.findByRole("region", { name: "Public IP and DNS" });
  const checking = await dnsSection().findByText("Checking live status…");
  expect(within(checking).getByRole("img", { name: "In progress" })).toBeVisible();
  liveCheck.resolve();
  expect(await dnsSection().findByText("Verified")).toBeVisible();
  expect(dnsSection().queryByText("Checking live status…")).not.toBeInTheDocument();

  drifted = true;
  reload();
  await screen.findByRole("region", { name: "Public IP and DNS" });
  expect(await dnsSection().findByText("Action required")).toBeVisible();
  expect(dnsSection().queryByRole("button", { name: /Review DNS change/ })).not.toBeInTheDocument();
  await user.click(namedButton(`Review ${hostname}`));
  expect(await dnsSection().findByText(/Proposed change/)).toBeVisible();
  expect(
    dnsSection().getByRole("button", { name: `Review DNS change for ${hostname}` }),
  ).toBeVisible();
  await user.click(namedButton(`Hide review for ${hostname}`));
  expect(dnsSection().queryByRole("button", { name: /Review DNS change/ })).not.toBeInTheDocument();
});
