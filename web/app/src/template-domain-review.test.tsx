import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createAgent } from "@ui-sdk/react/agent";
import { MemoryRouter } from "react-router";
import { expect, test, vi } from "vitest";
import type { ConfirmTemplateSetupRequest, TemplateReview } from "@/api/generated/httpapi";
import { TemplateReviewPanel } from "@/projects/TemplateReview";
import { json, stubFetch } from "@/test/network";

const review: TemplateReview = {
  identity: {
    repository: "catalog/templates",
    tag: "v1",
    sha256: "digest",
    slug: "workbench",
    revision: 1,
  },
  project: { id: "project", name: "Project", created_at: "2026-01-01", upload_limit_mb: 512 },
  app_nodes: [{ id: "node", name: "Local" }],
  declaration: {
    name: "Workbench",
    apps: [
      {
        name: "workbench",
        node: "app-node",
        image: "workbench:1.0.0",
        domains: [{ name: "web", hostname: "public-hostname", scheme: "https" }],
      },
    ],
    inputs: [
      { name: "app-node", type: "app-node", required: true },
      { name: "public-hostname", type: "hostname", required: true },
    ],
  },
};

const agent = createAgent({ allow: (step) => !step.confirm });

test("DNS replacement requires an explicit answer and does not survive a hostname edit", async () => {
  const user = userEvent.setup();
  const sent: ConfirmTemplateSetupRequest[] = [];
  const attempt = "6b920ad4-01de-4c52-90f2-2858a1b50c81";
  vi.spyOn(crypto, "randomUUID").mockReturnValue(attempt);
  stubFetch({
    "POST /api/v1/projects/project/templates/workbench/review": () => json(review),
    "GET /api/v1/cloudflare-connection": () =>
      json({ connection: { zones: [{ name: "example.com" }], missing_permissions: [] } }),
    [`PUT /api/v1/projects/project/template-setups/${attempt}`]: async (request) => {
      const body: ConfirmTemplateSetupRequest = await request.json();
      sent.push(body);
      if (body.domain_options?.["public-hostname"]?.replace_dns_record === true) {
        return json({ field: "name", error: "Choose a different App name." }, { status: 409 });
      }
      return json(
        {
          field: "replace_dns_record.public-hostname",
          error: "An existing CNAME points elsewhere.",
        },
        { status: 409 },
      );
    },
  });
  render(
    <MemoryRouter>
      <QueryClientProvider client={new QueryClient()}>
        <TemplateReviewPanel
          projectId="project"
          slug="workbench"
          name="Workbench"
          onBack={vi.fn()}
        />
      </QueryClientProvider>
    </MemoryRouter>,
  );
  const hostname = await screen.findByRole("textbox", { name: "Public hostname" });
  const setup = screen.getByRole("button", { name: "Confirm Setup" });
  const filled = await agent.act({
    steps: [{ ref: "Public hostname", action: "setValue", args: ["shop.example.com"] }],
  });
  expect(filled.ok, filled.error?.message).toBe(true);
  expect(hostname).toHaveValue("shop.example.com");
  expect(await screen.findByRole("combobox", { name: "DNS for web" })).toHaveTextContent(
    "Managed in Cloudflare",
  );
  expect(screen.getByRole("combobox", { name: "Certificate authority for web" })).toHaveTextContent(
    "Let's Encrypt",
  );
  await user.click(setup);
  let conflict = await screen.findByRole("dialog", { name: /replace the dns record/i });
  expect(within(conflict).getByRole("button", { name: "Cancel" })).toHaveFocus();
  const replace = { steps: [{ ref: "Replace it", action: "press" }] };
  expect((await agent.act(replace)).ok).toBe(false);
  expect(sent).toHaveLength(1);
  expect(sent[0]?.domain_options?.["public-hostname"]?.replace_dns_record).toBeUndefined();
  if (!screen.queryByRole("dialog", { name: /replace the dns record/i })) await user.click(setup);
  conflict = await screen.findByRole("dialog", { name: /replace the dns record/i });
  await user.click(within(conflict).getByRole("button", { name: "Replace it" }));
  await screen.findByText("Choose a different App name.");
  expect(sent.at(-1)?.domain_options?.["public-hostname"]?.replace_dns_record).toBe(true);
  await user.clear(hostname);
  await user.type(hostname, "other.example.com");
  await user.click(setup);
  await screen.findByRole("dialog", { name: /other\.example\.com/i });
  expect(sent.at(-1)?.inputs["public-hostname"]).toBe("other.example.com");
  expect(sent.at(-1)?.domain_options?.["public-hostname"]?.replace_dns_record).toBeUndefined();
});
