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
  const unban = change.variables?.action === "unban" ? change.variables : undefined;
  const report = change.data;
  const lifted = unban && report?.state === "on" && !report.problem && report.active_bans;
  const uncertain = change.isError || report?.state === "unavailable";
  const problem = unban
    ? (report?.problem ??
      (uncertain
        ? "Pantalan couldn't verify that the ban was lifted. Check the current bans before trying again."
        : undefined))
    : uncertain
      ? "Pantalan couldn't verify the change. Check this Node’s protection status before trying again."
      : report?.state === "unverified"
        ? report.problem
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
        {data?.state === "on" && data.managed && (
          <div className="w-full">
            <h3 className="m-0 mb-2 text-sm font-semibold">Active bans</h3>
            {data.active_bans?.length ? (
              <ul className="m-0 list-none p-0">
                {data.active_bans.map((ip) => (
                  <li
                    key={ip}
                    className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline py-2"
                  >
                    <span className="font-mono text-code [overflow-wrap:anywhere]">{ip}</span>
                    <Button
                      className={buttonClass.small}
                      aria-label={`Unban ${ip}`}
                      data-agent-confirm={`Lifts the current SSH ban for ${ip} on this Node.`}
                      disabled={change.isPending}
                      onClick={() => change.mutate({ action: "unban", ip })}
                    >
                      {change.isPending && unban?.ip === ip ? "Unbanning…" : "Unban"}
                    </Button>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="m-0 text-meta text-muted-foreground">
                {data.active_bans ? "No active bans." : "Active bans are unavailable."}
              </p>
            )}
          </div>
        )}
        {problem && <FormAlert>{problem}</FormAlert>}
        {lifted && <p role="status" className="m-0 text-meta">{`Ban lifted for ${unban.ip}.`}</p>}
        {canChange && (
          <Button
            className={action === "enable" ? buttonClass.primary : buttonClass.danger}
            data-agent-confirm={
              action === "enable"
                ? "Enables temporary SSH bans on this Node and installs Fail2Ban if needed."
                : "Stops Pantalan’s SSH jail on this Node and clears its bans."
            }
            disabled={change.isPending}
            onClick={() => change.mutate({ action })}
          >
            {change.isPending && !unban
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
