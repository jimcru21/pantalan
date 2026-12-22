import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { useBans, useUnbanSSH } from "@/api/bans";
import {
  SSHProtectionOff,
  SSHProtectionOperator,
  SSHProtectionUnavailable,
  SSHProtectionUnverified,
} from "@/api/generated/domain";
import { Modal } from "@/components/dialog";
import { FormAlert } from "@/components/form";
import { Panel } from "@/components/panel";
import { Loading, Spinner } from "@/components/spinner";
import { Button } from "@/components/ui/button";

type Selection = { nodeId: string; nodeName: string; ip: string };

export function BansPanel({ nodeId }: { nodeId?: string }) {
  const bans = useBans(nodeId);
  const unban = useUnbanSSH();
  const [selected, setSelected] = useState<Selection>();
  const opener = useRef<HTMLElement>(null);
  const refresh = useRef<HTMLButtonElement>(null);
  const result = unban.variables;
  const report = unban.data;
  const uncertain =
    unban.isError ||
    (report &&
      (report.state === SSHProtectionUnavailable ||
        !report.active_bans ||
        (result && report.active_bans.includes(result.ip))));
  const problem =
    report?.problem ||
    (uncertain
      ? "Pantalan couldn't verify that the ban was lifted. Check the current bans before trying again."
      : undefined);
  useEffect(() => {
    if (result && !unban.isPending && document.activeElement === document.body) {
      refresh.current?.focus();
    }
  }, [result, unban.isPending]);
  const check = async () => {
    if ((await bans.refetch()).isSuccess) unban.reset();
  };

  return (
    <Panel
      title="Active bans"
      action={
        <Button
          ref={refresh}
          variant="small"
          onClick={check}
          disabled={bans.isFetching || unban.isPending}
        >
          {bans.isFetching && <Spinner />}
          Check bans now
        </Button>
      }
    >
      <div className="grid gap-3 px-4 py-3 text-meta">
        <p className="m-0 text-muted-foreground">
          Pantalan-managed SSH bans only affect SSH on the Node that applied them. Individual expiry
          times are unavailable.
        </p>
        {problem && <FormAlert>{problem}</FormAlert>}
        {unban.isSuccess && !problem && result && (
          <p role="status" className="m-0">
            Ban lifted for <code className="font-mono text-code">{result.ip}</code> on{" "}
            {result.nodeName}.
          </p>
        )}
        {bans.isPending && <Loading what="active bans" />}
        {bans.isError ? (
          <FormAlert>Couldn’t read active bans. Check again.</FormAlert>
        ) : (
          <div className="divide-y divide-hairline border-t border-hairline">
            {bans.data?.map((node) => (
              <section key={node.node_id} className="grid gap-2 py-3">
                <h3 className="m-0 text-sm font-semibold [overflow-wrap:anywhere]">
                  {nodeId ? (
                    node.node_name
                  ) : (
                    <Link
                      className="text-primary hover:underline"
                      to={`/nodes/${encodeURIComponent(node.node_id)}/bans`}
                    >
                      {node.node_name}
                    </Link>
                  )}
                </h3>
                {node.state === SSHProtectionUnverified && (
                  <p className="m-0 text-warn">SSH enforcement unverified.</p>
                )}
                {node.problem && <p className="m-0 text-muted-foreground">{node.problem}</p>}
                {node.bans?.length ? (
                  <ul className="m-0 list-none divide-y divide-hairline p-0">
                    {node.bans.map((ban) => {
                      const pending =
                        unban.isPending && result?.nodeId === node.node_id && result?.ip === ban.ip;
                      return (
                        <li
                          key={ban.ip}
                          className="flex flex-wrap items-center justify-between gap-2 py-2"
                        >
                          <div className="min-w-0">
                            <code className="font-mono text-code [overflow-wrap:anywhere]">
                              {ban.ip}
                            </code>
                            <p className="m-0 text-muted-foreground">
                              {ban.scope.toUpperCase()} · {ban.reason}
                              {ban.local_only && " · Local only"}
                            </p>
                          </div>
                          <Button
                            variant="small"
                            aria-label={`Unban ${ban.ip} on ${node.node_name}`}
                            aria-busy={pending}
                            disabled={unban.isPending}
                            onClick={(event) => {
                              opener.current = event.currentTarget;
                              setSelected({
                                nodeId: node.node_id,
                                nodeName: node.node_name,
                                ip: ban.ip,
                              });
                            }}
                          >
                            {pending && <Spinner />}
                            Unban
                          </Button>
                        </li>
                      );
                    })}
                  </ul>
                ) : (
                  <p className="m-0 text-muted-foreground">
                    {node.state === SSHProtectionOperator
                      ? "Operator-managed SSH jail; not listed by Pantalan."
                      : node.state === SSHProtectionOff
                        ? "Pantalan-managed SSH protection is off."
                        : node.bans
                          ? "No active bans."
                          : "Active bans are unavailable."}
                  </p>
                )}
              </section>
            ))}
          </div>
        )}
      </div>
      <Modal
        open={!!selected}
        onClose={() => {
          setSelected(undefined);
          opener.current?.focus();
        }}
        width="sm"
        described
        lazy
      >
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-sm font-semibold">
              Lift SSH ban?
            </h2>
            <p id={descriptionId} className="m-0 text-meta [overflow-wrap:anywhere]">
              Lift the SSH ban for {selected?.ip} on {selected?.nodeName} only.
            </p>
            <div className="flex flex-wrap justify-end gap-2">
              <Button variant="secondary" onClick={close}>
                Cancel
              </Button>
              <Button
                variant="primary"
                data-agent-confirm={`Lifts the SSH ban for ${selected?.ip} on ${selected?.nodeName} only.`}
                onClick={() => {
                  if (!selected) return;
                  close();
                  unban.mutate(selected);
                }}
              >
                Lift ban
              </Button>
            </div>
          </div>
        )}
      </Modal>
    </Panel>
  );
}
