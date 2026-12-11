import { describe, expect, it } from "vitest";
import { explainCertificateError, explainDeployError } from "@/lib/explain";

describe("explainDeployError", () => {
  it("names the fix for errors the deployer gives", () => {
    expect(explainDeployError("pull: manifest for nginx:nope not found")?.edit).toBe(
      "Change the Image",
    );
    expect(explainDeployError("build: exit status 1")).toEqual({
      says: "The build failed: its Deployment Log shows which step.",
    });
    expect(explainDeployError("the image exposes ports [80 443]: set the App's port")?.edit).toBe(
      "Set the port",
    );
  });

  it("leaves unknown errors and none alone", () => {
    expect(explainDeployError("disk on fire")).toBeUndefined();
    expect(explainDeployError(undefined)).toBeUndefined();
  });
});

describe("explainCertificateError", () => {
  it("says a DNS problem plainly, and nothing for others", () => {
    expect(explainCertificateError("DNS problem: NXDOMAIN looking up A")).toBe(
      "Its DNS doesn't point at this Node yet.",
    );
    expect(explainCertificateError("something else")).toBeUndefined();
  });
});
