// What changes a Node's Firewall: opening a port, and closing a rule.
import { useRef, useState, type FormEvent } from "react";
import type { FirewallRule, RequiredPort } from "@/api/generated/domain";
import { useCloseRule, useOpenPort } from "@/api/nodes";
import { Dialog, Modal, type DialogParts } from "@/components/dialog";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";

export const protocols: Record<string, string> = { tcp: "TCP", udp: "UDP", both: "TCP and UDP" };

const fields = ["port", "protocol", "source", "note"] as const;

/** Open port: a port or range, its protocol, and optionally a source and a note, in a dialog. */
export function OpenPortButton({ nodeId }: { nodeId: string }) {
  const open = useOpenPort(nodeId);
  return (
    <Dialog
      label="Open port"
      openerClass={buttonClass.small}
      width="md"
      lazy
      onOpen={() => open.reset()}
    >
      {(parts) => <OpenPortForm open={open} {...parts} />}
    </Dialog>
  );
}

function OpenPortForm({
  open,
  titleId,
  close,
}: { open: ReturnType<typeof useOpenPort> } & DialogParts) {
  const form = useRef<HTMLFormElement>(null);
  const [port, setPort] = useState("");
  const [protocol, setProtocol] = useState("tcp");
  const [source, setSource] = useState("");
  const [note, setNote] = useState("");
  const { byField, other } = errorsFor(open.error, fields);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    open.mutate(
      { port, protocol, source, note },
      { onSuccess: close, onError: (err) => focusFieldOf(form.current, err) },
    );
  };

  return (
    <form ref={form} onSubmit={submit} className="grid gap-5 p-5">
      <h2 id={titleId} className="m-0 text-base font-semibold">
        Open port
      </h2>
      {other && <FormAlert>{other}</FormAlert>}
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Port" error={byField.port} hint="One port, or a range such as 6000:6010.">
          {(c) => (
            <input
              {...c}
              name="port"
              required
              autoComplete="off"
              value={port}
              onChange={(e) => setPort(e.target.value)}
              className={cn(inputClass, "font-mono")}
            />
          )}
        </Field>
        <Field label="Protocol" error={byField.protocol}>
          {(c) => (
            <select
              {...c}
              name="protocol"
              value={protocol}
              onChange={(e) => setProtocol(e.target.value)}
              className={inputClass}
            >
              {Object.entries(protocols).map(([value, label]) => (
                <option key={value} value={value}>
                  {label}
                </option>
              ))}
            </select>
          )}
        </Field>
      </div>
      <Field
        label="Source (optional)"
        error={byField.source}
        hint="The IP address or CIDR that can reach it, such as 203.0.113.7 or 10.0.0.0/8. Empty for anyone."
      >
        {(c) => (
          <input
            {...c}
            name="source"
            autoComplete="off"
            spellCheck={false}
            value={source}
            onChange={(e) => setSource(e.target.value)}
            className={cn(inputClass, "font-mono")}
          />
        )}
      </Field>
      <Field
        label="Note (optional)"
        error={byField.note}
        hint="Why it is open, kept with the rule."
      >
        {(c) => (
          <input
            {...c}
            name="note"
            autoComplete="off"
            value={note}
            onChange={(e) => setNote(e.target.value)}
            className={inputClass}
          />
        )}
      </Field>
      <div className="flex justify-end gap-2">
        <button type="button" onClick={close} className={buttonClass.secondary}>
          Cancel
        </button>
        <button type="submit" disabled={open.isPending} className={buttonClass.primary}>
          {open.isPending && <Spinner />}
          {open.isPending ? "Opening…" : "Open port"}
        </button>
      </div>
    </form>
  );
}

/** Opens a Required port no rule opens, at once: to anyone, over TCP. */
export function OpenRequiredPortButton({
  nodeId,
  required,
}: {
  nodeId: string;
  required: RequiredPort;
}) {
  const open = useOpenPort(nodeId);
  // Open though no rule opens it: ufw's default lets it in.
  const label = required.open ? "Add rule" : "Open";
  return (
    <>
      <button
        type="button"
        disabled={open.isPending}
        onClick={() => open.mutate({ port: String(required.port), protocol: "tcp" })}
        aria-label={`${label} for port ${required.port}`}
        className={buttonClass.small}
      >
        {open.isPending && <Spinner />}
        {label}
      </button>
      {open.error && (
        <p role="alert" className="m-0 mt-1.5 text-destructive">
          Couldn't open port {required.port}: {open.error.message}
        </p>
      )}
    </>
  );
}

/** What closing a rule is called: an unusual one has no port to close. */
export const closing = (rule: FirewallRule) => (rule.port ? "Close" : "Remove");

/**
 * Asks before `rule` is closed, while there is one. It belongs to the
 * panel, not to the rule's row: that goes once the rule does.
 */
export function CloseRuleDialog({
  nodeId,
  rule,
  onClose,
}: {
  nodeId: string;
  rule?: FirewallRule;
  onClose: () => void;
}) {
  const remove = useCloseRule(nodeId);
  return (
    <Modal
      open={!!rule}
      onClose={() => {
        remove.reset();
        onClose();
      }}
      width="md"
      described
      lazy
    >
      {({ titleId, descriptionId, close }) =>
        rule && (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              {rule.port ? `Close port ${rule.port}?` : "Remove this rule?"}
            </h2>
            <div id={descriptionId} className="grid gap-3 text-meta">
              {rule.port ? (
                <p className="m-0">
                  The Firewall stops letting {rule.source ?? "anyone"} in on port {rule.port} over{" "}
                  {protocols[rule.protocol ?? ""]}, unless another rule does.
                </p>
              ) : (
                <p className="m-0">
                  ufw deletes <code className="font-mono text-code">{rule.text}</code>. Its other
                  rules then decide about what this one did.
                </p>
              )}
              {rule.ssh && (
                <p className="m-0 rounded-sm bg-warn-soft px-3 py-2.5 text-warn">
                  This rule lets SSH in. Without it, you can't sign in to this Node over SSH unless
                  another rule lets you in. If Pantalan is down too, only your server provider's
                  console gets you back in.
                </p>
              )}
            </div>
            {remove.error && (
              <FormAlert>
                Couldn't {closing(rule).toLowerCase()} it: {remove.error.message}
              </FormAlert>
            )}
            <div className="flex justify-end gap-2">
              <button type="button" onClick={close} className={buttonClass.secondary}>
                Cancel
              </button>
              <button
                type="button"
                disabled={remove.isPending}
                onClick={() => remove.mutate(rule.id, { onSuccess: close })}
                className={buttonClass.dangerConfirm}
              >
                {remove.isPending && <Spinner />}
                {rule.port
                  ? remove.isPending
                    ? "Closing…"
                    : "Close port"
                  : remove.isPending
                    ? "Removing…"
                    : "Remove rule"}
              </button>
            </div>
          </div>
        )
      }
    </Modal>
  );
}
