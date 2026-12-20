import { type SSHPolicy } from "@/api/generated/domain";
import { useNodeSSHStatus } from "@/api/nodes";
import { Facts, Panel } from "@/components/panel";

const policyLabel: Record<SSHPolicy, string> = {
  allowed: "Allowed",
  disabled: "Disabled",
  key_only: "Key only",
  conditional: "Varies or depends on sign-in method",
  unverified: "Could not verify",
};

export function SSHStatusPanel({ nodeId }: { nodeId: string }) {
  const { data, isPending, isError } = useNodeSSHStatus(nodeId);
  return (
    <Panel title="SSH sign-in settings">
      {data?.state === "available" && !isError ? (
        <>
          <Facts
            facts={[
              [
                "Listening ports",
                data.ports?.length ? (
                  <span className="font-mono">{data.ports.join(", ")}</span>
                ) : data.ports ? (
                  "No SSH listeners found"
                ) : (
                  "Could not verify"
                ),
              ],
              ["Password sign-in", policyLabel[data.password ?? "unverified"]],
              ["Direct root login", policyLabel[data.root ?? "unverified"]],
            ]}
          />
          <p className="m-0 px-4 pb-4 text-meta text-muted-foreground">
            Read-only. Sign-in settings are read from OpenSSH, not tested with an account.
          </p>
        </>
      ) : (
        <p role="status" className="m-0 p-4">
          {isPending ? "Reading SSH sign-in settings…" : "Unavailable"}
        </p>
      )}
    </Panel>
  );
}
