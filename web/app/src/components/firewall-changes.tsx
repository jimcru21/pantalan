// What changes a Node's Firewall: opening a port, and editing and closing a rule.
import { useRef, useState, type FormEvent, type ReactNode } from "react";
import {
  FirewallBoth,
  FirewallTCP,
  FirewallUDP,
  PantalanNote,
  PantalanSSHNote,
  type FirewallRule,
  type PortRule,
  type RequiredPort,
} from "@/api/generated/domain";
import { useCloseRule, useEditRule, useOpenPort } from "@/api/nodes";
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
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

export const protocols: Record<string, string> = {
  [FirewallTCP]: "TCP",
  [FirewallUDP]: "UDP",
  [FirewallBoth]: "TCP and UDP",
};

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
      {(parts) => (
        <PortForm
          {...parts}
          title="Open port"
          submitLabel={["Open port", "Opening…"]}
          change={open}
          onSubmit={open.mutate}
        />
      )}
    </Dialog>
  );
}

/**
 * Edits `rule`, a simple one, while there is one. It belongs to the panel,
 * not to the rule's row: an edited rule is another row.
 */
export function EditRuleDialog({
  nodeId,
  rule,
  onClose,
}: {
  nodeId: string;
  rule?: FirewallRule;
  onClose: () => void;
}) {
  const edit = useEditRule(nodeId);
  return (
    <Modal
      open={!!rule}
      onClose={() => {
        edit.reset();
        onClose();
      }}
      width="md"
      lazy
    >
      {(parts) =>
        rule && (
          <PortForm
            {...parts}
            title={
              <>
                Edit port <span className="font-mono text-code">{rule.port}</span>
              </>
            }
            submitLabel={["Save", "Saving…"]}
            change={edit}
            onSubmit={(port, then) => edit.mutate({ ruleId: rule.id, port }, then)}
            rule={rule}
          />
        )
      }
    </Modal>
  );
}

/** The form of a port to open, or of `rule`, whose Required port stays open to anyone. */
function PortForm({
  title,
  submitLabel,
  change,
  onSubmit,
  rule,
  titleId,
  close,
}: {
  title: ReactNode;
  submitLabel: [idle: string, pending: string];
  change: { error: Error | null; isPending: boolean };
  onSubmit: (
    port: PortRule,
    then: { onSuccess: () => void; onError: (err: Error) => void },
  ) => void;
  rule?: FirewallRule;
} & DialogParts) {
  const form = useRef<HTMLFormElement>(null);
  const [port, setPort] = useState(rule?.port ?? "");
  const [protocol, setProtocol] = useState(rule?.protocol ?? FirewallTCP);
  const [source, setSource] = useState(rule?.source ?? "");
  // Pantalan's own notes are refused: an edited rule is the Admin's.
  const pantalans = rule?.note === PantalanNote || rule?.note === PantalanSSHNote;
  const [note, setNote] = useState(pantalans ? "" : (rule?.note ?? ""));
  const { byField, other } = errorsFor(change.error, fields);
  const required = !!rule?.required;
  const limitsSSH =
    rule?.ssh &&
    (port.trim() !== rule.port ||
      protocol === FirewallUDP ||
      (source.trim() !== "" && source.trim() !== rule.source));

  const submit = (e: FormEvent) => {
    e.preventDefault();
    onSubmit(
      { port, protocol, source, note },
      { onSuccess: close, onError: (err) => focusFieldOf(form.current, err) },
    );
  };

  return (
    <form ref={form} onSubmit={submit} className="grid gap-5 p-5">
      <h2 id={titleId} className="m-0 text-sm font-semibold">
        {title}
      </h2>
      {other && <FormAlert>{other}</FormAlert>}
      <div className="grid gap-4 sm:grid-cols-2">
        <Field
          label="Port"
          error={byField.port}
          hint={
            required
              ? "Pantalan needs to keep this port reachable, so its port and source can't be changed here."
              : "One port, or a range such as 6000:6010."
          }
        >
          {(c) => (
            <input
              {...c}
              name="port"
              required
              readOnly={required}
              autoComplete="off"
              value={port}
              onChange={(e) => setPort(e.target.value)}
              className={cn(inputClass, "font-mono text-code")}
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
              {Object.entries(protocols)
                .filter(([value]) => !required || value !== FirewallUDP)
                .map(([value, label]) => (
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
        hint="Leave blank to allow traffic from anyone. To restrict this rule, enter an IP address or CIDR, such as 203.0.113.7 or 10.0.0.0/8."
      >
        {(c) => (
          <input
            {...c}
            name="source"
            readOnly={required}
            autoComplete="off"
            spellCheck={false}
            value={source}
            onChange={(e) => setSource(e.target.value)}
            className={cn(inputClass, "font-mono text-code")}
          />
        )}
      </Field>
      <Field
        label="Note (optional)"
        error={byField.note}
        hint={
          pantalans
            ? `Why it is open, kept with the rule. Saving takes ${rule.note} away: the rule is then yours, not Pantalan's.`
            : "Why it is open, kept with the rule."
        }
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
      <div role="status" className="empty:hidden">
        {limitsSSH && (
          <SSHWarning>
            This rule lets SSH in. Once it is changed, you can sign in to this Node over SSH only as
            the new one allows, unless another rule lets you in.
          </SSHWarning>
        )}
      </div>
      <div className="flex justify-end gap-2">
        <button type="button" onClick={close} className={buttonClass.secondary}>
          Cancel
        </button>
        <button type="submit" disabled={change.isPending} className={buttonClass.primary}>
          {change.isPending && <Spinner />}
          {submitLabel[change.isPending ? 1 : 0]}
        </button>
      </div>
    </form>
  );
}

/** The warning before SSH is closed or limited, which `children` says. */
function SSHWarning({ children }: { children: ReactNode }) {
  return (
    <p className="m-0 rounded-sm bg-warn-soft px-3 py-2.5 text-meta text-warn">
      {children} If Pantalan is down too, only your server provider's console gets you back in.
    </p>
  );
}

/** Reviews an explicit TCP allow rule before adding it. */
export function OpenRequiredPortButton({
  nodeId,
  required,
}: {
  nodeId: string;
  required: RequiredPort;
}) {
  const open = useOpenPort(nodeId);
  // Open though no rule opens it: ufw's default lets it in.
  const label = required.open ? "Add explicit allow" : "Allow TCP from anyone";
  const port = <span className="font-mono text-code">{required.port}</span>;
  return (
    <Dialog
      label={label}
      openerLabel={`${label} for port ${required.port}`}
      openerClass={cn(buttonClass.small, "@max-[36rem]:min-h-11")}
      openerDisabled={open.isPending}
      onOpen={open.reset}
      width="sm"
      lazy
      described
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-sm font-semibold">
            Add a Firewall rule for port {port}?
          </h2>
          <div id={descriptionId} className="grid gap-2 text-meta">
            <p className="m-0">
              When the Firewall is on, this rule allows TCP to port {port} from any source.
            </p>
            <p className="m-0">
              {required.open
                ? "The default policy already allows this traffic. This rule makes the allowance explicit."
                : "This allows more than a rule limited to specific source addresses. It doesn’t test whether outside connections work."}
            </p>
          </div>
          {open.error && (
            <FormAlert>
              Couldn’t open port {port}: {open.error.message}
            </FormAlert>
          )}
          <div className="flex flex-wrap justify-end gap-2">
            <Button variant="secondary" onClick={close}>
              {open.isPending ? "Close" : "Cancel"}
            </Button>
            <Button
              disabled={open.isPending}
              data-agent-confirm={`Adds a Firewall rule allowing TCP to port ${required.port} from any source.`}
              onClick={() =>
                open.mutate(
                  { port: String(required.port), protocol: FirewallTCP },
                  { onSuccess: close },
                )
              }
            >
              {open.isPending && <Spinner />}Add TCP allow rule
            </Button>
          </div>
        </div>
      )}
    </Dialog>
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
            <h2 id={titleId} className="m-0 text-sm font-semibold">
              {rule.port ? (
                <>
                  Close port <span className="font-mono text-code">{rule.port}</span>?
                </>
              ) : (
                "Remove this rule?"
              )}
            </h2>
            <div id={descriptionId} className="grid gap-3 text-meta">
              {rule.port ? (
                <p className="m-0">
                  The Firewall stops letting{" "}
                  {rule.source ? (
                    <span className="font-mono text-code">{rule.source}</span>
                  ) : (
                    "anyone"
                  )}{" "}
                  in on port <span className="font-mono text-code">{rule.port}</span> over{" "}
                  {protocols[rule.protocol ?? ""]}, unless another rule does.
                </p>
              ) : (
                <p className="m-0">
                  ufw deletes <code className="font-mono text-code">{rule.text}</code>. Its other
                  rules then decide about what this one did.
                </p>
              )}
              {rule.ssh && (
                <SSHWarning>
                  This rule lets SSH in. Without it, you can't sign in to this Node over SSH unless
                  another rule lets you in.
                </SSHWarning>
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
