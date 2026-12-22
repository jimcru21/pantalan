import { useRef, useState, type ReactNode } from "react";
import {
  SSHProtectionDisable,
  SSHProtectionEnable,
  SSHProtectionOff,
  SSHProtectionOn,
  SSHProtectionOperator,
  SSHProtectionUnavailable,
  SSHProtectionUnban,
  SSHProtectionUnverified,
  type SSHProtectionState,
} from "@/api/generated/domain";
import { useSSHProtection } from "@/api/ssh-protection";
import { Modal } from "@/components/dialog";
import { FormAlert } from "@/components/form";
import { Facts, Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { idle, pillClass, spinning } from "@/components/status-pill";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

const labels: Record<SSHProtectionState, [string, string]> = {
  [SSHProtectionOff]: ["Off", idle],
  [SSHProtectionOn]: ["On", "text-ok"],
  [SSHProtectionOperator]: ["Operator-managed", idle],
  [SSHProtectionUnverified]: ["Could not verify", "text-warn"],
};

export function SSHProtectionPanel({ nodeId }: { nodeId: string }) {
  const { status, change } = useSSHProtection(nodeId);
  const [confirmDisable, setConfirmDisable] = useState(false);
  const disableButton = useRef<HTMLButtonElement>(null);
  const data = status.isError ? undefined : status.data;
  const [label, tone] = labels[data?.state ?? SSHProtectionUnavailable] ?? ["Unavailable", idle];
  const facts: [string, ReactNode][] = [
    [
      "Status",
      <span role="status" className={cn(pillClass, status.isPending ? spinning : tone)}>
        {status.isPending ? (
          <>
            <Spinner /> Reading protection…
          </>
        ) : (
          label
        )}
      </span>,
    ],
  ];
  if (data?.ports?.length) {
    facts.push([
      "Protected SSH ports",
      <span className="font-mono text-code">{data.ports.join(", ")}</span>,
    ]);
  }
  const action = data?.managed ? SSHProtectionDisable : SSHProtectionEnable;
  const canChange = data?.state === SSHProtectionOff || data?.managed;
  const unban = change.variables?.action === SSHProtectionUnban ? change.variables.ip : undefined;
  const report = change.data;
  const lifted =
    unban && report?.active_bans && !report.problem && !report.active_bans.includes(unban);
  const uncertain = change.isError || report?.state === SSHProtectionUnavailable;
  const problem = unban
    ? (report?.problem ??
      (uncertain
        ? "Pantalan couldn't verify that the ban was lifted. Check the current bans before trying again."
        : undefined))
    : uncertain
      ? "Pantalan couldn't verify the change. Check this Node’s protection status before trying again."
      : report?.state === SSHProtectionUnverified
        ? report.problem
        : undefined;
  const unverified = data?.state === SSHProtectionUnverified;
  const needsCheck =
    unverified ||
    data?.state === SSHProtectionUnavailable ||
    status.isError ||
    !!problem ||
    !!data?.problem;
  const checkProtection = async () => {
    const checked = await status.refetch({ cancelRefetch: false });
    if (problem && checked.isSuccess && checked.data.state !== SSHProtectionUnavailable) {
      change.reset();
    }
  };
  return (
    <Panel title="SSH brute-force protection">
      <Facts facts={facts} />
      <div className="flex flex-col items-start gap-3 px-4 pb-4">
        <p className="m-0 text-meta text-muted-foreground">
          {
            "Pantalan’s policy: Five matching SSH failures from one IP within ten minutes trigger a ten-minute ban."
          }
        </p>
        {needsCheck && (
          <div className="grid justify-items-start gap-2 text-meta">
            {status.isError && <FormAlert>Couldn’t read SSH protection status.</FormAlert>}
            {data?.problem && data.problem !== problem && <p className="m-0">{data.problem}</p>}
            {problem && <FormAlert>{problem}</FormAlert>}
            {unverified && !!data.active_bans?.length && (
              <p className="m-0">
                Active bans are listed below, but Pantalan hasn’t verified that they cover every
                active SSH port.
              </p>
            )}
            <Button
              variant="small"
              disabled={status.isFetching || change.isPending}
              onClick={checkProtection}
            >
              {status.isFetching && <Spinner />}
              Check protection now
            </Button>
          </div>
        )}
        {data?.managed && (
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
                      variant="small"
                      aria-label={`Unban ${ip}`}
                      aria-busy={change.isPending && unban === ip}
                      data-agent-confirm={`Lifts the current SSH ban for ${ip} on this Node.`}
                      disabled={change.isPending}
                      onClick={() => change.mutate({ action: SSHProtectionUnban, ip })}
                    >
                      {change.isPending && unban === ip && <Spinner />}
                      Unban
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
        {lifted && (
          <p role="status" className="m-0 text-meta">
            Ban lifted for <span className="font-mono text-code">{unban}</span>.
          </p>
        )}
        {canChange && (
          <Button
            ref={data?.managed ? disableButton : undefined}
            variant={data?.managed ? "danger" : "primary"}
            aria-busy={change.isPending && !unban}
            data-agent-confirm={
              data?.managed
                ? undefined
                : "Enables temporary SSH bans on this Node and installs Fail2Ban if needed."
            }
            disabled={change.isPending}
            onClick={() => {
              if (data?.managed) setConfirmDisable(true);
              else change.mutate({ action });
            }}
          >
            {change.isPending && !unban && <Spinner />}
            {data?.managed ? "Disable protection" : "Enable protection"}
          </Button>
        )}
        <Modal
          open={confirmDisable}
          onClose={() => {
            setConfirmDisable(false);
            disableButton.current?.focus();
          }}
          width="sm"
          described
          lazy
        >
          {({ titleId, descriptionId, close }) => (
            <div className="grid gap-4 p-5">
              <h2 id={titleId} className="m-0 text-sm font-semibold">
                Disable SSH protection?
              </h2>
              <p id={descriptionId} className="m-0 text-meta">
                Pantalan will stop banning IPs after failed SSH sign-ins and lift its current SSH
                bans.
              </p>
              <div className="flex flex-wrap justify-end gap-2">
                <Button variant="secondary" onClick={close}>
                  Cancel
                </Button>
                <Button
                  variant="dangerConfirm"
                  disabled={!data?.managed || change.isPending}
                  data-agent-confirm="Stops Pantalan’s SSH brute-force protection and clears its active bans."
                  onClick={() => {
                    close();
                    change.mutate({ action: SSHProtectionDisable });
                  }}
                >
                  Turn off SSH protection
                </Button>
              </div>
            </div>
          )}
        </Modal>
      </div>
    </Panel>
  );
}
