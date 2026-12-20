import { Button } from "@ui-sdk/react/button";
import type { ReactNode } from "react";
import type { SSHProtectionState } from "@/api/generated/domain";
import { useSSHProtection } from "@/api/ssh-protection";
import { buttonClass, FormAlert } from "@/components/form";
import { Facts, Panel } from "@/components/panel";

const labels: Record<SSHProtectionState, string> = {
  off: "Off",
  on: "On",
  operator: "Operator-managed",
  unverified: "Could not verify",
  unavailable: "Unavailable",
};

export function SSHProtectionPanel({ nodeId }: { nodeId: string }) {
  const { status, change } = useSSHProtection(nodeId);
  const data = status.isError ? undefined : status.data;
  const label = status.isPending ? "Reading protection…" : labels[data?.state ?? "unavailable"];
  const facts: [string, ReactNode][] = [["Status", <span role="status">{label}</span>]];
  if (data?.ports?.length) {
    facts.push(["Protected SSH ports", <span className="font-mono">{data.ports.join(", ")}</span>]);
  }
  const action = data?.managed ? "disable" : "enable";
  const canChange = data?.state === "off" || data?.managed;
  const problem = change.isError
    ? "Pantalan lost the response. Check this Node’s protection status before trying again."
    : change.data?.state === "unavailable" && data?.state === "unavailable"
      ? "Pantalan couldn't reach the Node to verify the change."
      : change.data?.state === "unverified"
        ? change.data.problem
        : undefined;
  return (
    <Panel title="SSH brute-force protection">
      <Facts facts={facts} />
      <div className="flex flex-col items-start gap-3 px-4 pb-4">
        <p className="m-0 text-meta text-muted-foreground">
          {
            "Pantalan’s policy: Five matching SSH failures from one IP within ten minutes trigger a ten-minute ban."
          }
        </p>
        {data?.problem && data.problem !== problem && (
          <p className="m-0 text-meta">{data.problem}</p>
        )}
        {problem && <FormAlert>{problem}</FormAlert>}
        {canChange && (
          <Button
            className={action === "enable" ? buttonClass.primary : buttonClass.danger}
            data-agent-confirm={
              action === "enable"
                ? "Enables temporary SSH bans on this Node and installs Fail2Ban if needed."
                : "Stops Pantalan’s SSH jail on this Node and clears its bans."
            }
            disabled={change.isPending}
            onClick={() => change.mutateAsync(action)}
          >
            {change.isPending
              ? "Changing protection…"
              : action === "enable"
                ? "Enable protection"
                : "Disable protection"}
          </Button>
        )}
      </div>
    </Panel>
  );
}
