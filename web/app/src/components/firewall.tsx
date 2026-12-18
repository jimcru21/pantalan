import { useState, type ReactNode } from "react";
import {
  FirewallManagedElsewhere,
  FirewallNotInstalled,
  FirewallOff,
  FirewallOn,
  FirewallUnavailable,
  RequiredForAdminTools,
  RequiredForDashboard,
  RequiredForDomains,
  type Firewall,
  type FirewallRule,
} from "@/api/generated/domain";
import { ApiError } from "@/api/client";
import { useNodeFirewall } from "@/api/nodes";
import { idle, pillClass } from "@/apps/DeploymentStatus";
import {
  CloseRuleDialog,
  closing,
  OpenPortButton,
  OpenRequiredPortButton,
  protocols,
} from "@/components/firewall-changes";
import { buttonClass } from "@/components/form";
import { Panel, Table, Td } from "@/components/panel";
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
  const [toClose, setToClose] = useState<FirewallRule>();
  const { state, rules, required_ports, ssh_ports } = firewall;
  if (state !== FirewallOn && state !== FirewallOff) {
    return (
      <Panel title="Firewall">
        <p className="m-0 max-w-[70ch] p-4">{whyNone(firewall)}</p>
      </Panel>
    );
  }
  const on = state === FirewallOn;
  return (
    <>
      <Panel
        title="Firewall"
        action={
          <span className="flex items-center gap-3">
            <span className={cn(pillClass, on ? "text-ok" : idle)}>{on ? "On" : "Off"}</span>
            <OpenPortButton nodeId={nodeId} />
          </span>
        }
      >
        <p className="m-0 max-w-[70ch] p-4">
          {on
            ? "The Firewall lets in what its rules allow. "
            : "The Firewall is off, so it blocks nothing. Its rules apply once it is on. "}
          {ssh_ports.length > 0 && `SSH listens on port ${ssh_ports.join(", ")}. `}
          <a href={docs.firewallPage}>Learn more</a>
        </p>
      </Panel>
      {required_ports.length > 0 && (
        <Table label="Required ports" head={["Required port", "For", "Firewall", "Actions"]}>
          {required_ports.map((p) => (
            <tr key={`${p.for} ${p.port}`}>
              <Td mono>{p.port}</Td>
              <Td>{requiredFor[p.for] ?? p.for}</Td>
              <Td>
                <span className={cn(pillClass, p.open ? "text-ok" : "text-destructive")}>
                  {p.open ? "Open" : "Closed"}
                </span>
              </Td>
              <Td className="whitespace-normal">
                {!p.by_rule && <OpenRequiredPortButton nodeId={nodeId} required={p} />}
              </Td>
            </tr>
          ))}
        </Table>
      )}
      <Table
        label="Firewall rules"
        head={["Allowed port", "Protocol", "Source", "Note", "Actions"]}
        empty={rules.length === 0 && "The Firewall has no rules."}
      >
        {rules.map((rule) => (
          <RuleRow key={rule.id} rule={rule} onClose={() => setToClose(rule)} />
        ))}
      </Table>
      <CloseRuleDialog nodeId={nodeId} rule={toClose} onClose={() => setToClose(undefined)} />
    </>
  );
}

const requiredFor: Record<string, string> = {
  [RequiredForDomains]: "Domains and their Certificates",
  [RequiredForDashboard]: "The Dashboard",
  [RequiredForAdminTools]: "The databases' admin tools",
};

/**
 * A simple rule in its parts; any other as ufw prints it, across them. One
 * that opens a Required port can't be closed.
 */
function RuleRow({ rule, onClose }: { rule: FirewallRule; onClose: () => void }) {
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
          <Td>
            <span className="font-mono text-code">{rule.port}</span>
            {marks}
          </Td>
          <Td>{protocols[rule.protocol ?? ""]}</Td>
          <Td mono={rule.source !== undefined}>{rule.source ?? "Anyone"}</Td>
        </>
      ) : (
        <Td colSpan={3} className="whitespace-normal">
          <span className="font-mono text-code">{rule.text}</span>
          {marks}
        </Td>
      )}
      <Td muted className="whitespace-normal">
        {rule.note}
      </Td>
      <Td>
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
    case FirewallNotInstalled:
      return "ufw isn't installed on this Node, so it has no Firewall.";
    case FirewallManagedElsewhere:
      return `${manager === "nftables" ? "A custom nftables ruleset" : manager} manages this Node's firewall, so Pantalan leaves it alone. Look at its rules on the Node.`;
    case FirewallUnavailable:
      return "The Firewall isn't available here: Pantalan has no way to read it on this Node.";
    default:
      return `Pantalan answered “${state}”, which this Dashboard doesn't know: reload the page.`;
  }
}
