import { useId, useState, type ReactNode } from "react";
import {
  FirewallManagedElsewhere,
  FirewallNotInstalled,
  FirewallNftables,
  FirewallOff,
  FirewallOn,
  FirewallUnavailable,
  type Firewall,
  type FirewallRule,
} from "@/api/generated/domain";
import { ApiError } from "@/api/client";
import { useNodeFirewall, useTurnFirewall } from "@/api/nodes";
import { idle, pillClass } from "@/components/status-pill";
import { CopyButton } from "@/components/copy-button";
import {
  CloseRuleDialog,
  closing,
  EditRuleDialog,
  OpenPortButton,
  OpenRequiredPortButton,
  protocols,
} from "@/components/firewall-changes";
import { FirewallSwitch, requiredFor } from "@/components/firewall-switch";
import { buttonClass } from "@/components/form";
import { Alert, Panel, Table, Td } from "@/components/panel";
import { ReadError } from "@/components/read-error";
import { Loading, Spinner } from "@/components/spinner";
import { docs } from "@/lib/docs";
import { cn } from "@/lib/utils";

/** A Node's Firewall: whether it is on, its Required ports, and every rule it has. */
export function FirewallPanel({ nodeId }: { nodeId: string }) {
  const query = useNodeFirewall(nodeId);
  const { data, error } = query;
  // An added Node whose Node agent isn't connected: its last reading isn't
  // kept on show, as none of it can be changed.
  if (error instanceof ApiError && error.status === 503) {
    return (
      <Panel title="Firewall">
        <div className="flex flex-wrap items-center justify-between gap-3 p-4">
          <p role="status" className="m-0 max-w-[70ch]">
            This Node can't be reached: its Node agent isn't connected. Its Firewall shows once it
            is.
          </p>
          <button type="button" onClick={() => void query.refetch()} className={buttonClass.small}>
            {query.isFetching && <Spinner />}
            {query.isFetching ? "Trying…" : "Try again now"}
          </button>
        </div>
      </Panel>
    );
  }
  return (
    <>
      {!data && !error && <Loading what="the Firewall" />}
      <ReadError query={query} what="the Firewall" />
      {data && <Read nodeId={nodeId} firewall={data} />}
    </>
  );
}

function Read({ nodeId, firewall }: { nodeId: string; firewall: Firewall }) {
  const [toEdit, setToEdit] = useState<FirewallRule>();
  const [toClose, setToClose] = useState<FirewallRule>();
  const cantId = useId();
  const { state, rules, required_ports, ssh_ports } = firewall;
  const turn = useTurnFirewall(nodeId);
  const turningOn = firewall.turning_on || (turn.isPending && turn.variables);
  const turnOnError = firewall.turn_on_error ?? (turn.variables && turn.error?.message);
  const installed = state !== FirewallNotInstalled;
  if (state !== FirewallOn && state !== FirewallOff && installed) {
    return (
      <>
        <Panel title="Firewall">
          <p className="m-0 max-w-[70ch] p-4">{whyNone(firewall)}</p>
        </Panel>
        <PublishedContainers firewall={firewall} />
      </>
    );
  }
  const on = state === FirewallOn;
  return (
    <fieldset disabled={turningOn} className="m-0 grid min-w-0 gap-5 border-0 p-0">
      <Panel
        title="Firewall"
        action={
          <span className="flex items-center gap-3">
            {turningOn ? (
              <span className="inline-flex items-center gap-1.5 text-meta text-muted-foreground">
                <Spinner /> Turning on…
              </span>
            ) : (
              <span className={cn(pillClass, on ? "text-ok" : idle)}>{on ? "On" : "Off"}</span>
            )}
            <FirewallSwitch firewall={firewall} describedBy={cantId} turn={turn} />
            {installed && !turningOn && <OpenPortButton nodeId={nodeId} />}
          </span>
        }
      >
        {turningOn && (
          <p role="status" className="m-0 max-w-[70ch] px-4 pt-4">
            The Firewall is being turned on.{" "}
            {!installed && "Installing ufw can take a few minutes. "}
            It goes on if you leave this page.
          </p>
        )}
        {!turningOn && turnOnError && (
          <Alert>The Firewall couldn't be turned on: {turnOnError}</Alert>
        )}
        {firewall.cant_turn_on && (
          <p
            id={cantId}
            className="mx-4 mt-4 mb-0 max-w-[70ch] rounded-sm bg-warn-soft px-3 py-2.5 text-meta text-warn"
          >
            The Firewall can't be turned on: {firewall.cant_turn_on}.
          </p>
        )}
        <p className="m-0 max-w-[70ch] p-4">
          {!installed
            ? "ufw isn't installed on this Node, so it has no Firewall and nothing is blocked. Turning it on installs ufw. "
            : on
              ? `The Firewall lets in what its rules ${firewall.default_allows ? "don't block" : "allow"}. `
              : "The Firewall is off, so it blocks nothing. Its rules apply once it is on. "}
          {ssh_ports.length > 0 && (
            <>
              SSH listens on port{" "}
              <span className="font-mono text-code">{ssh_ports.join(", ")}</span>.{" "}
            </>
          )}
          <a href={docs.firewallPage}>Learn more</a>
        </p>
        {firewall.default_allows && <DefaultAllows required={required_ports.length > 0} />}
      </Panel>
      {installed && required_ports.length > 0 && (
        <Panel title="Required ports">
          <p className="m-0 max-w-[70ch] px-4 py-3 text-meta text-muted-foreground">
            This checks who this Node’s Firewall lets in over TCP. It doesn’t test connections from
            outside the Node.
          </p>
          <Table
            bare
            stack="container"
            label="Required ports"
            head={[{ label: "Port", num: true }, "For", "TCP access", "Actions"]}
          >
            {required_ports.map((p) => (
              <tr key={`${p.for} ${p.port}`}>
                <Td num mono>
                  {p.port}
                </Td>
                <Td className="whitespace-normal">{requiredFor[p.for] ?? p.for}</Td>
                <Td className="whitespace-normal">
                  <span className={cn(pillClass, !on ? idle : p.open ? "text-ok" : "text-warn")}>
                    {!on
                      ? "Rules inactive"
                      : !p.open
                        ? "Not all sources"
                        : p.by_rule
                          ? "Any source"
                          : "Any source by default"}
                  </span>
                </Td>
                <Td className="whitespace-normal @max-[36rem]:basis-full @max-[36rem]:empty:hidden">
                  {!p.by_rule && <OpenRequiredPortButton nodeId={nodeId} required={p} />}
                </Td>
              </tr>
            ))}
          </Table>
        </Panel>
      )}
      {installed && (
        <Panel title="Firewall rules">
          <Table
            bare
            stack="container"
            label="Firewall rules"
            head={[{ label: "Port or rule", num: true }, "Protocol", "Source", "Note", "Actions"]}
            empty={rules.length === 0 && "The Firewall has no rules."}
          >
            {rules.map((rule) => (
              <RuleRow
                key={rule.id}
                rule={rule}
                onEdit={() => setToEdit(rule)}
                onClose={() => setToClose(rule)}
              />
            ))}
          </Table>
        </Panel>
      )}
      <PublishedContainers firewall={firewall} />
      <EditRuleDialog nodeId={nodeId} rule={toEdit} onClose={() => setToEdit(undefined)} />
      <CloseRuleDialog nodeId={nodeId} rule={toClose} onClose={() => setToClose(undefined)} />
    </fieldset>
  );
}

const denyCommand = "sudo ufw default deny incoming";

/** The warning that ufw's default lets in what no rule is about; `required` is a Node with Required ports. */
function DefaultAllows({ required }: { required: boolean }) {
  return (
    <div
      role="alert"
      className="mx-4 mb-4 grid gap-2 rounded-sm bg-warn-soft px-3 py-2.5 text-meta text-warn"
    >
      <p className="m-0 max-w-[70ch]">
        ufw's default on this Node lets in every port that no rule is about, so closing a port does
        nothing. The command below has it block them instead. First check that a rule opens SSH
        {required && " and each Required port"}, or you lock yourself out.
      </p>
      <div className="flex items-start gap-2 rounded-sm border bg-background px-3 py-2 text-foreground">
        <code className="min-w-0 flex-1 font-mono text-code [overflow-wrap:anywhere]">
          {denyCommand}
        </code>
        <CopyButton text={denyCommand} />
      </div>
    </div>
  );
}

/** The containers that can be reached whatever the Firewall says; nothing when there are none. */
function PublishedContainers({ firewall }: { firewall: Firewall }) {
  const { published_containers: containers, containers_error: error } = firewall;
  if (!error && containers.length === 0) return null;
  return (
    <Panel title="Ports Docker publishes">
      {error ? (
        <Alert>
          This Node's containers couldn't be read, so any whose ports can be reached whatever the
          Firewall says aren't listed: {error}
        </Alert>
      ) : (
        <>
          <p className="m-0 max-w-[70ch] p-4">
            Docker forwards these containers' ports ahead of the Firewall, so they can be reached
            whatever it says.
          </p>
          <Table
            bare
            label="Ports Docker publishes"
            head={["Container", { label: "Ports", num: true }]}
          >
            {containers.map((c) => (
              <tr key={c.name}>
                <Td mono>{c.name}</Td>
                <Td num mono className="whitespace-normal">
                  {c.ports.map((p) => `${p.port}/${p.protocol}`).join(", ")}
                </Td>
              </tr>
            ))}
          </Table>
        </>
      )}
    </Panel>
  );
}

/**
 * A simple rule in its parts, which can be edited; any other as ufw prints
 * it, across them. One that opens a Required port can't be closed.
 */
function RuleRow({
  rule,
  onEdit,
  onClose,
}: {
  rule: FirewallRule;
  onEdit: () => void;
  onClose: () => void;
}) {
  const marks = (
    <>
      {rule.required && <Mark>Required port</Mark>}
      {rule.ssh && <Mark>SSH</Mark>}
    </>
  );
  return (
    <tr>
      {rule.port ? (
        <>
          <Td num>
            <span className="font-mono text-code">{rule.port}</span>
            {marks}
          </Td>
          <Td className="whitespace-normal">{protocols[rule.protocol ?? ""]}</Td>
          <Td
            mono={rule.source !== undefined}
            className="whitespace-normal [overflow-wrap:anywhere]"
          >
            {rule.source ?? "Anyone"}
          </Td>
        </>
      ) : (
        <Td colSpan={3} className="whitespace-normal [overflow-wrap:anywhere]">
          <span className="font-mono text-code">{rule.text}</span>
          {marks}
        </Td>
      )}
      <Td muted className="whitespace-normal [overflow-wrap:anywhere] @max-[36rem]:empty:hidden">
        {rule.note}
      </Td>
      <Td className="@max-[36rem]:basis-full">
        <span className="flex flex-wrap gap-2 @max-[36rem]:empty:hidden @max-[36rem]:[&_button]:min-h-11">
          {rule.port && (
            <button
              type="button"
              onClick={onEdit}
              aria-label={`Edit ${rule.text}`}
              className={buttonClass.small}
            >
              Edit
            </button>
          )}
          {!rule.required && (
            <button
              type="button"
              onClick={onClose}
              aria-label={`${closing(rule)} ${rule.text}`}
              className={buttonClass.dangerSmall}
            >
              {closing(rule)}
            </button>
          )}
        </span>
      </Td>
    </tr>
  );
}

function Mark({ children }: { children: string }) {
  return (
    <span className="ml-1.5 inline-block rounded-full bg-secondary px-1.75 py-px align-[1px] text-2xs font-semibold text-muted-foreground">
      {children}
    </span>
  );
}

/** Why there are no rules to show. */
function whyNone({ state, manager }: Firewall): ReactNode {
  switch (state) {
    case FirewallManagedElsewhere:
      return `${manager === FirewallNftables ? "A custom nftables ruleset" : manager} manages this Node's firewall, so Pantalan leaves it alone. Look at its rules on the Node.`;
    case FirewallUnavailable:
      return "The Firewall isn't available here: Pantalan has no way to read it on this Node.";
    default:
      return `Pantalan answered “${state}”, which this Dashboard doesn't know: reload the page.`;
  }
}
