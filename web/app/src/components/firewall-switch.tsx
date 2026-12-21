// The switch that turns a Node's Firewall on and off, asking first.
import { useRef, useState } from "react";
import { Switch, SwitchThumb } from "@ui-sdk/react/switch";
import {
  FirewallNotInstalled,
  DockerProtectionActive,
  FirewallOn,
  RequiredForAdminTools,
  RequiredForDashboard,
  RequiredForDomains,
  type Firewall,
} from "@/api/generated/domain";
import type { UseMutationResult } from "@tanstack/react-query";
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
  firewall,
  describedBy,
  turn,
}: {
  firewall: Firewall;
  describedBy: string;
  turn: UseMutationResult<void, Error, boolean>;
}) {
  const control = useRef<HTMLButtonElement>(null);
  const [turnTo, setTurnTo] = useState<"on" | "off">();
  const on = firewall.state === FirewallOn;
  return (
    <>
      <Switch
        ref={control}
        aria-label="Firewall"
        aria-describedby={firewall.cant_turn_on ? describedBy : undefined}
        checked={on}
        disabled={turn.isPending || firewall.turning_on || (!on && !!firewall.cant_turn_on)}
        onCheckedChange={(checked, details) => {
          details.cancel();
          turn.reset();
          setTurnTo(checked ? "on" : "off");
        }}
        className="inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full bg-muted-foreground/60 p-0.5 focus-visible:ring-3 focus-visible:ring-ring disabled:cursor-default disabled:opacity-60 data-checked:bg-primary"
      >
        <SwitchThumb className="size-4 rounded-full bg-card transition-transform data-checked:translate-x-4 motion-reduce:transition-none" />
      </Switch>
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
            <h2 id={titleId} className="m-0 text-sm font-semibold">
              Turn the Firewall {turnTo}?
            </h2>
            <div id={descriptionId} className="grid gap-3 text-meta">
              {turnTo === "on" ? (
                <StaysReachable firewall={firewall} />
              ) : (
                <BecomesReachable
                  dockerProtected={firewall.docker_protection?.state === DockerProtectionActive}
                />
              )}
            </div>
            {turnTo === "off" && turn.error && (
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
                onClick={() => {
                  if (turnTo === "on") {
                    close();
                    turn.mutate(true);
                  } else {
                    turn.mutate(false, { onSuccess: close });
                  }
                }}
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

function BecomesReachable({ dockerProtected }: { dockerProtected: boolean }) {
  return (
    <>
      <p className="m-0 rounded-sm bg-warn-soft px-3 py-2.5 text-warn">
        {dockerProtected
          ? "Host ports may become reachable by anyone. Docker published port protection stays on."
          : "Every port something listens on at this Node becomes reachable by anyone, unless your server provider's own firewall blocks it."}
      </p>
      <p className="m-0">Its rules are kept, and apply again once you turn it back on.</p>
    </>
  );
}

/** What can still be reached once the Firewall is on, by what it opens first and its rules. */
function StaysReachable({ firewall }: { firewall: Firewall }) {
  const { state, rules, required_ports, ssh_ports, ssh_to_open, published_containers } = firewall;
  const requiredAllow = (p: (typeof required_ports)[number]) => ({
    what: String(p.port),
    who: `TCP, anyone: ${requiredFor[p.for] ?? p.for}`,
  });
  const added = [
    ...required_ports.filter((p) => !p.by_rule).map(requiredAllow),
    ...ssh_to_open.map((p) => ({ what: String(p), who: "TCP, anyone: SSH" })),
  ];
  const existing = [
    ...required_ports.filter((p) => p.by_rule).map(requiredAllow),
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
      {(added.length > 0 || existing.length > 0) && (
        <div className="grid max-h-60 gap-3 overflow-y-auto">
          {(
            [
              ["Rules Pantalan will add", added],
              ["Existing rules that allow traffic", existing],
            ] as const
          ).map(([label, entries]) =>
            entries.length ? (
              <div key={label} className="grid gap-1">
                <h3 className="m-0 font-semibold">{label}</h3>
                <ul className="m-0 grid gap-1 pl-5">
                  {entries.map(({ what, who }) => (
                    <li key={`${what} ${who}`}>
                      <span className="font-mono text-code">{what}</span> {who}
                    </li>
                  ))}
                </ul>
              </div>
            ) : null,
          )}
        </div>
      )}
      <p className="m-0">
        {firewall.default_allows
          ? "ufw's default on this Node lets in every other port too, unless a rule blocks it."
          : "The Firewall blocks incoming traffic not allowed by its rules."}
        {published_containers.length > 0 &&
          firewall.docker_protection?.state !== DockerProtectionActive && (
            <>
              {" "}
              The ports Docker publishes stay reachable whatever the Firewall says:{" "}
              <span className="font-mono text-code">
                {published_containers.map((c) => c.name).join(", ")}
              </span>
              .
            </>
          )}
      </p>
      {!sshForAnyone && (
        <p className="m-0 rounded-sm bg-warn-soft px-3 py-2.5 text-warn">
          {ssh_ports.length > 0 ? (
            <>
              SSH listens on port{" "}
              <span className="font-mono text-code">{ssh_ports.join(", ")}</span>, and your own
              rules decide who it lets in. Check that they let you in.
            </>
          ) : (
            "No SSH server was found, so no port is opened for one. If you sign in to this Node some other way, open its port first."
          )}
        </p>
      )}
    </>
  );
}
