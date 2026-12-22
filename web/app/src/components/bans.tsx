import { useEffect, useRef, useState, type ComponentProps } from "react";
import { Link } from "react-router";
import { useBans, useUnban, type Unban } from "@/api/bans";
import {
  SSHProtectionOff,
  SSHProtectionOperator,
  SSHProtectionUnavailable,
  SSHProtectionUnverified,
  type AppBanView,
  type SharedSSHBan,
  type BanStatus,
} from "@/api/generated/domain";
import { Modal } from "@/components/dialog";
import { FormAlert } from "@/components/form";
import { Panel } from "@/components/panel";
import { Loading, Spinner } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import { formatLocalDateTime } from "@/lib/format";

const enforcement: Record<BanStatus, string> = {
  confirmed: "Confirmed",
  pending_enforcement: "Pending enforcement",
  pending_removal: "Pending removal",
  unreachable: "Unreachable",
  upgrade_required: "Upgrade required",
  not_enforcing: "Not enforcing",
};

function BanTime({ value }: { value: string }) {
  return <time dateTime={value}>{formatLocalDateTime(value)}</time>;
}

function SharedBan({
  ban,
  names,
  disabled,
  pending,
  onUnban,
}: {
  ban: SharedSSHBan | AppBanView;
  names: Map<string, string>;
  disabled: boolean;
  pending: boolean;
  onUnban: ComponentProps<typeof Button>["onClick"];
}) {
  const app = "app_id" in ban ? ban : undefined;
  return (
    <li className="grid gap-2 py-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <code className="font-mono text-code [overflow-wrap:anywhere]">{ban.ip}</code>
          <p className="m-0 text-muted-foreground">
            {app ? (
              <Link
                className="text-primary hover:underline"
                to={`/apps/${encodeURIComponent(app.app_id)}`}
              >
                {app.app_name}
              </Link>
            ) : (
              "SSH"
            )}
            {" · "}
            {ban.reason}
          </p>
          {!ban.removing && (
            <p className="m-0">
              Expires <BanTime value={ban.expires_at} />
            </p>
          )}
        </div>
        {!ban.removing && (
          <Button
            variant="small"
            aria-label={
              app ? `Unban ${ban.ip} for ${app.app_name}` : `Unban ${ban.ip} across Nodes`
            }
            aria-busy={pending}
            disabled={disabled}
            onClick={onUnban}
          >
            {pending && <Spinner />}
            Unban
          </Button>
        )}
      </div>
      {Object.keys(ban.origins).length > 0 && (
        <div>
          <p className="m-0 font-semibold">Detected on</p>
          <ul className="m-0 list-none p-0">
            {Object.entries(ban.origins).map(([id, origin]) => (
              <li key={id} className="[overflow-wrap:anywhere]">
                {origin.node_name || id} · <BanTime value={origin.started_at} /> to{" "}
                <BanTime value={origin.expires_at} />
              </li>
            ))}
          </ul>
        </div>
      )}
      <div>
        <p className="m-0 font-semibold">Enforcement</p>
        <dl className="m-0 grid gap-1">
          {Object.entries(ban.nodes).map(([id, status]) => (
            <div key={id} className="flex flex-wrap gap-x-2 [overflow-wrap:anywhere]">
              <dt>{names.get(id) ?? id}</dt>
              <dd className="m-0 text-muted-foreground">{enforcement[status]}</dd>
            </div>
          ))}
        </dl>
      </div>
    </li>
  );
}

export function BansPanel({ nodeId }: { nodeId?: string }) {
  const bans = useBans(nodeId);
  const unban = useUnban();
  const [selected, setSelected] = useState<Unban>();
  const opener = useRef<HTMLElement>(null);
  const refresh = useRef<HTMLButtonElement>(null);
  const result = unban.variables;
  const report = unban.data;
  const names = new Map(bans.data?.nodes.map((node) => [node.node_id, node.node_name]));
  const description =
    selected?.kind === "app"
      ? `Lift the IP ban for ${selected.ip} on ${selected.appName} only.`
      : selected?.kind === "shared"
        ? `Lift the SSH ban for ${selected.ip} across Nodes.`
        : selected
          ? `Lift the SSH ban for ${selected.ip} on ${selected.nodeName} only.`
          : "";
  const shared = bans.data ? [...bans.data.shared, ...bans.data.apps] : [];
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
          Shared SSH bans apply only to SSH on Nodes with Pantalan-managed protection. Bans from
          before the Upgrade and bans on older Nodes stay local. App IP bans apply only to that
          App’s public serving Domains.
        </p>
        {problem && <FormAlert>{problem}</FormAlert>}
        {unban.isSuccess && !problem && result && (
          <p role="status" className="m-0">
            {result.kind === "shared" ? (
              <>
                Ban removal requested for <code className="font-mono text-code">{result.ip}</code>{" "}
                across Nodes.
              </>
            ) : result.kind === "app" ? (
              <>
                Ban removal requested for <code className="font-mono text-code">{result.ip}</code>{" "}
                on {result.appName}.
              </>
            ) : (
              <>
                Ban lifted for <code className="font-mono text-code">{result.ip}</code> on{" "}
                {result.nodeName}.
              </>
            )}
          </p>
        )}
        {bans.isPending && <Loading what="active bans" />}
        {bans.isError ? (
          <FormAlert>Couldn’t read active bans. Check again.</FormAlert>
        ) : (
          <div className="divide-y divide-hairline border-t border-hairline">
            {bans.data?.app_protection?.map((status) => (
              <p key={`${status.app_id}:${status.node_id}`} className="m-0 py-2 text-warn">
                {status.app_name} · {names.get(status.node_id) ?? status.node_id} ·{" "}
                {status.degraded
                  ? "IP ban tracking reached capacity. Existing bans and rate limiting remain in effect."
                  : `App IP bans: ${enforcement[status.status]}`}
              </p>
            ))}
            {shared.length > 0 && (
              <ul className="m-0 list-none divide-y divide-hairline p-0">
                {shared.map((ban) => {
                  const app = "app_id" in ban ? ban : undefined;
                  const selection: Unban = app
                    ? { kind: "app", appId: app.app_id, appName: app.app_name, ip: ban.ip, nodeId }
                    : { kind: "shared", ip: ban.ip, nodeId };
                  return (
                    <SharedBan
                      key={`${app?.app_id ?? "ssh"}:${ban.ip}`}
                      ban={ban}
                      names={names}
                      disabled={unban.isPending}
                      pending={
                        unban.isPending &&
                        result?.kind === selection.kind &&
                        result.ip === ban.ip &&
                        (result.kind !== "app" || result.appId === app?.app_id)
                      }
                      onUnban={(event) => {
                        opener.current = event.currentTarget;
                        setSelected(selection);
                      }}
                    />
                  );
                })}
              </ul>
            )}
            {bans.data?.nodes.map((node) => (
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
                {node.upgrade_required && (
                  <p className="m-0 text-warn">Upgrade required to sync SSH bans.</p>
                )}
                {!!node.pending_ssh_bans?.length && (
                  <ul className="m-0 list-none p-0">
                    {node.pending_ssh_bans.map((ip) => (
                      <li key={ip} className="py-2">
                        <code className="font-mono text-code [overflow-wrap:anywhere]">{ip}</code>
                        <p className="m-0 text-muted-foreground">SSH · Pending sync across Nodes</p>
                      </li>
                    ))}
                  </ul>
                )}
                {node.bans?.length ? (
                  <ul className="m-0 list-none divide-y divide-hairline p-0">
                    {node.bans.map((ban) => {
                      const pending =
                        unban.isPending &&
                        result?.kind === "local" &&
                        result.nodeId === node.node_id &&
                        result.ip === ban.ip;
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
                                kind: "local",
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
                ) : !node.pending_ssh_bans?.length ? (
                  <p className="m-0 text-muted-foreground">
                    {node.state === SSHProtectionOperator
                      ? "Operator-managed SSH jail; not listed by Pantalan."
                      : node.state === SSHProtectionOff
                        ? "Pantalan-managed SSH protection is off."
                        : node.bans
                          ? bans.data.shared.length
                            ? "No local-only SSH bans."
                            : "No active SSH bans."
                          : "Active SSH bans are unavailable."}
                  </p>
                ) : null}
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
              {selected?.kind === "app" ? "Lift App IP ban?" : "Lift SSH ban?"}
            </h2>
            <p id={descriptionId} className="m-0 text-meta [overflow-wrap:anywhere]">
              {description}
            </p>
            <div className="flex flex-wrap justify-end gap-2">
              <Button variant="secondary" onClick={close}>
                Cancel
              </Button>
              <Button
                variant="primary"
                data-agent-confirm={description}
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
