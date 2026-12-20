import { describe, expect, it } from "vitest";
import { aNode } from "@/test/node-fixtures";
import { overviewNodeIssues } from "./node-issues";

const inventory = "/nodes/node/inventory";

describe("Overview Node issues", () => {
  it("routes each typed reason by its identity and preserves its own severity", () => {
    const issues = overviewNodeIssues(
      aNode({
        status: {
          level: "down",
          reasons: ["Compatibility text"],
          reason_details: [
            { kind: "docker_unreachable", level: "down", message: "Daemon offline" },
            { kind: "disk", level: "warn", message: "Few bytes left", resource: "/my files" },
            { kind: "memory", level: "warn", message: "Little memory left" },
            {
              kind: "container",
              level: "warn",
              message: "Repeated failures",
              resource: "worker+1",
            },
          ],
        },
      }),
    );
    expect(issues).toEqual([
      {
        message: "Daemon offline",
        level: "down",
        to: `${inventory}?tab=docker`,
        action: "Troubleshoot Docker",
      },
      {
        message: "Few bytes left",
        level: "warn",
        to: `${inventory}?tab=usage#disk-%2Fmy%20files`,
        action: "View disk usage",
      },
      {
        message: "Little memory left",
        level: "warn",
        to: `${inventory}?tab=usage#memory`,
        action: "View memory usage",
      },
      {
        message: "Repeated failures",
        level: "warn",
        to: `${inventory}?q=worker%2B1&state=trouble`,
        action: "View container",
      },
    ]);
  });

  it("does not report the first sample as an incident but keeps an actual read failure", () => {
    const initial = aNode({
      host: undefined,
      status: { level: "off", reasons: ["No Node information yet"] },
    });
    expect(overviewNodeIssues(initial)).toEqual([]);
    expect(overviewNodeIssues({ ...initial, host_error: "Permission denied" })).toMatchObject([
      { message: "Can't read the Node: Permission denied", level: "warn" },
    ]);
  });

  it("recognizes known legacy reasons in a mixed outage", () => {
    const reasons = [
      "Docker unreachable",
      "Disk / has under 10% free",
      "Container web is unhealthy",
    ];
    const issues = overviewNodeIssues(aNode({ status: { level: "down", reasons } }));
    expect(issues).toMatchObject([
      { level: "down", to: `${inventory}?tab=docker` },
      { level: "warn", to: `${inventory}?tab=usage#disk-%2F` },
      { level: "warn", to: `${inventory}?q=web&state=trouble` },
    ]);
  });
});
