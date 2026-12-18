// The switch that turns a Node's Firewall on and off, asking first.
import { useRef, useState } from "react";
import {
  FirewallNotInstalled,
  FirewallOn,
  RequiredForAdminTools,
  RequiredForDashboard,
  RequiredForDomains,
  type Firewall,
} from "@/api/generated/domain";
import { useTurnFirewall } from "@/api/nodes";
import { Modal } from "@/components/dialog";
import { protocols } from "@/components/firewall-changes";
import { buttonClass, FormAlert } from "@/components/form";
import { Spinner } from "@/components/spinner";

/** What each Required port is for, as the API names it. */
export const requiredFor: Record<string, string> = {
  [RequiredForDomains]: "Domains and their Certificates",
  [RequiredForDashboard]: "The Dashboard",
  [RequiredForAdminTools]: "The databases' admin tools",
};

/** Flips only once the Firewall has: `describedBy` is the id of what says why it can't be flipped. */
export function FirewallSwitch({
  nodeId,
  firewall,
  describedBy,
}: {
  nodeId: string;
  firewall: Firewall;
  describedBy: string;
}) {
  const turn = useTurnFirewall(nodeId);
  const control = useRef<HTMLInputElement>(null);
  const [turnTo, setTurnTo] = useState<"on" | "off">();
  const on = firewall.state === FirewallOn;
  return (
    <>
      <input
        ref={control}
        type="checkbox"
        role="switch"
        aria-label="Firewall"
        aria-describedby={firewall.cant_turn_on ? describedBy : undefined}
        checked={on}
        disabled={firewall.turning_on || (!on && !!firewall.cant_turn_on)}
        onChange={() => {
          turn.reset();
          setTurnTo(on ? "off" : "on");
        }}
        className="relative h-4.5 w-8 shrink-0 cursor-pointer appearance-none rounded-full bg-muted-foreground/40 outline-none before:absolute before:top-0.5 before:left-0.5 before:size-3.5 before:rounded-full before:bg-card before:transition-transform checked:bg-ok checked:before:translate-x-3.5 focus-visible:ring-3 focus-visible:ring-ring disabled:cursor-default disabled:opacity-60 motion-reduce:before:transition-none"
      />
      <Modal
        open={!!turnTo}
        onClose={() => {
          setTurnTo(undefined);
          control.current?.focus();
        }}
        width="md"
        described
        lazy
      >
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              Turn the Firewall {turnTo}?
            </h2>
            <div id={descriptionId} className="grid gap-3 text-meta">
              {turnTo === "on" ? <StaysReachable firewall={firewall} /> : <BecomesReachable />}
            </div>
            {turn.error && (
              <FormAlert>
                Couldn't turn it {turnTo}: {turn.error.message}
              </FormAlert>
            )}
            <div className="flex justify-end gap-2">
              <button type="button" onClick={close} className={buttonClass.secondary}>
                Cancel
              </button>
              <button
                type="button"
                disabled={turn.isPending}
                onClick={() => turn.mutate(turnTo === "on", { onSuccess: close })}
                className={turnTo === "on" ? buttonClass.primary : buttonClass.dangerConfirm}
              >
                {turn.isPending && <Spinner />}
                {turn.isPending ? "Turning" : "Turn"} {turnTo}
                {turn.isPending && "…"}
              </button>
            </div>
          </div>
        )}
      </Modal>
    </>
  );
}

function BecomesReachable() {
  return (
    <>
      <p className="m-0 rounded-sm bg-warn-soft px-3 py-2.5 text-warn">
        Every port something listens on at this Node becomes reachable by anyone, unless your server
        provider's own firewall blocks it.
      </p>
      <p className="m-0">Its rules are kept, and apply again once you turn it back on.</p>
    </>
  );
}

/** What can still be reached once the Firewall is on, by what it opens first and its rules. */
function StaysReachable({ firewall }: { firewall: Firewall }) {
  const { state, rules, required_ports, ssh_ports, ssh_to_open, published_containers } = firewall;
  const open = [
    ...required_ports.map((p) => ({
      what: String(p.port),
      who: `TCP, anyone: ${requiredFor[p.for] ?? p.for}`,
    })),
    ...ssh_to_open.map((p) => ({ what: String(p), who: "TCP, anyone: SSH" })),
    ...rules
      // One port's rule that is Required is listed above already.
      .filter((r) => !(r.required && r.port && !r.port.includes(":")))
      .filter((r) => r.port || /^(allow|limit) (?!out )/.test(r.text))
      .map((r) =>
        r.port
          ? {
              what: r.port,
              who: `${protocols[r.protocol ?? ""]}, ${r.source ?? "anyone"}${r.ssh ? ": SSH" : ""}`,
            }
          : { what: r.text, who: r.ssh ? "SSH" : "" },
      ),
  ];
  const sshForAnyone = ssh_to_open.length > 0 || rules.some((r) => r.ssh && r.port && !r.source);
  return (
    <>
      {state === FirewallNotInstalled && (
        <p className="m-0">Pantalan installs ufw first, which can take a few minutes.</p>
      )}
      {open.length > 0 && (
        <>
          <p className="m-0">These stay reachable:</p>
          <ul className="m-0 grid max-h-60 gap-1 overflow-y-auto pl-5">
            {open.map(({ what, who }) => (
              <li key={`${what} ${who}`}>
                <span className="font-mono text-code">{what}</span> {who}
              </li>
            ))}
          </ul>
        </>
      )}
      <p className="m-0">
        {firewall.default_allows
          ? "ufw's default on this Node lets in every other port too, unless a rule blocks it."
          : "Every other port on this Node is blocked."}
        {published_containers.length > 0 &&
          ` The ports Docker publishes stay reachable whatever the Firewall says: ${published_containers.map((c) => c.name).join(", ")}.`}
      </p>
      {!sshForAnyone && (
        <p className="m-0 rounded-sm bg-warn-soft px-3 py-2.5 text-warn">
          {ssh_ports.length > 0
            ? `SSH listens on port ${ssh_ports.join(", ")}, and your own rules decide who it lets in. Check that they let you in.`
            : "No SSH server was found, so no port is opened for one. If you sign in to this Node some other way, open its port first."}
        </p>
      )}
    </>
  );
}
