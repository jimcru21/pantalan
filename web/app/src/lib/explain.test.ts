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

  it("does not prescribe a port change for readiness, startup or Node agent failures", () => {
    expect(
      explainDeployError("readiness check on port 8080: not healthy after 30s: status 404")?.edit,
    ).toBe("Change the health check");
    expect(
      explainDeployError(
        "health check on port 8080: the replacement container restarted during startup",
      ),
    ).toEqual({ says: "The replacement stopped or restarted before it was ready." });
    expect(
      explainDeployError(
        "readiness check on port 8080: this App Node's agent does not support custom health checks; upgrade the Node agent before deploying",
      ),
    ).toEqual({
      says: "Upgrade this App Node's agent before deploying with custom health settings.",
    });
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
