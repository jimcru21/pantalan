import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { MemoryRouter } from "react-router";
import { expect, test } from "vitest";
import type { TemplateReview } from "@/api/generated/httpapi";
import { TemplateReviewPanel } from "@/projects/TemplateReview";
import { json, stubFetch } from "@/test/network";

const agent = createAgent({ allow: (step) => !step.confirm });

const review: TemplateReview = {
  identity: {
    repository: "example/templates",
    tag: "catalog-v1.0.0",
    sha256: "a".repeat(64),
    slug: "workbench",
    revision: 1,
  },
  project: { id: "p1", name: "Project", created_at: "2026-01-01", upload_limit_mb: 512 },
  app_nodes: [{ id: "first", name: "Local" }],
  declaration: {
    name: "Workbench",
    apps: [{ name: "web", image: "example/workbench:1.0.0", node: "app-node" }],
    databases: [{ name: "queue", node: "database-node", engine: "redis", version: "8.4" }],
    inputs: [
      { name: "app-node", type: "app-node", required: true },
      { name: "database-node", type: "app-node", required: true },
      { name: "redis-url", type: "secret", required: true },
    ],
  },
};

test("an agent can correct a Database name without reading its connection URL or confirming Setup", async () => {
  stubFetch({
    "POST /api/v1/projects/p1/templates/workbench/review": () => json(review),
    "POST /api/v1/internal-name-preview": async (request) => {
      const { name } = (await request.json()) as { name: string };
      return json({ internal_name: name === "Jobs Cache" ? "jobs-cache" : "queue" });
    },
  });
  render(
    <MemoryRouter>
      <QueryClientProvider client={new QueryClient()}>
        <TemplateReviewPanel projectId="p1" slug="workbench" name="Workbench" onBack={() => {}} />
      </QueryClientProvider>
    </MemoryRouter>,
  );
  const name = await screen.findByRole("textbox", { name: "Database name for queue" });
  const snapshot = agent.snapshot().filter((part) => !part.offPage);
  expect(snapshot.map((part) => part.label)).toEqual(
    expect.arrayContaining([
      "Database name for queue",
      "Database node",
      "Redis URL",
      "Confirm Setup",
    ]),
  );
  const result = await agent.act({
    steps: [
      { ref: "Database name for queue", action: "setValue", args: ["Jobs Cache"] },
      { ref: "Redis URL", action: "setValue", args: ["redis://default:secret@jobs-cache:6379"] },
    ],
  });
  expect(result.ok, result.error?.message).toBe(true);
  expect(name).toHaveValue("Jobs Cache");
  expect(await screen.findByText("jobs-cache", { exact: true })).toBeVisible();
  expect(JSON.stringify(agent.snapshot())).not.toContain("redis://default:secret");
  expect((await agent.act({ steps: [{ ref: "Confirm Setup", action: "press" }] })).ok).toBe(false);
});
