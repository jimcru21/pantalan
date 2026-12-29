import { useRef, useState, type MouseEvent, type ReactNode } from "react";
import type { RecoveryDecision } from "@/api/generated/service";
import { useRecoveryDecision } from "@/api/recovery";
import { Modal } from "@/components/dialog";
import { FormAlert } from "@/components/form";
import { explain } from "@/components/read-error";
import { Button } from "@/components/ui/button";

type Action = RecoveryDecision & {
  label: string;
  accessibleName?: string;
  disabled?: boolean;
  danger?: boolean;
  attestation?: string;
  confirmation?: { title: string; detail: ReactNode; label: string };
};

export function RecoveryActions({ actions, disabled }: { actions: Action[]; disabled?: boolean }) {
  const change = useRecoveryDecision();
  const [selected, setSelected] = useState<Action>();
  const group = useRef<HTMLDivElement>(null);
  const opener = useRef<HTMLElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const busy = change.isPending;
  const confirmation = selected?.confirmation;

  function start(action: Action, event: MouseEvent<HTMLElement>) {
    if (action.confirmation) {
      change.reset();
      opener.current = event.currentTarget;
      setSelected(action);
    } else {
      const { action: name, id, token } = action;
      change.mutate({ action: name, id, token });
    }
  }

  return (
    <div ref={group} tabIndex={-1} className="grid gap-2">
      {!!actions.length && (
        <div className="flex flex-wrap gap-2">
          {actions.map((action) => (
            <Button
              key={action.action}
              variant={action.danger ? "dangerSmall" : "small"}
              aria-label={action.accessibleName}
              disabled={disabled || action.disabled || busy}
              data-agent-confirm={action.attestation}
              onClick={(event) => start(action, event)}
            >
              {action.label}
            </Button>
          ))}
        </div>
      )}
      {!selected && busy && (
        <p className="m-0 text-meta" role="status">
          Saving recovery decision…
        </p>
      )}
      {!selected && change.error && <FormAlert>{explain(change.error)}</FormAlert>}
      <Modal
        open={!!confirmation}
        lazy
        described
        width="lg"
        initialFocus={cancel}
        onClose={() => {
          setSelected(undefined);
          if (opener.current?.isConnected && !opener.current.matches(":disabled"))
            opener.current.focus();
          else group.current?.focus();
        }}
      >
        {({ titleId, descriptionId, close, isOpen }) =>
          confirmation &&
          selected && (
            <div className="grid gap-4 p-5">
              <h2 id={titleId} className="m-0 text-xl font-semibold">
                {confirmation.title}
              </h2>
              <p id={descriptionId} className="m-0 wrap-anywhere">
                {confirmation.detail}
              </p>
              {change.error && <FormAlert>{explain(change.error)}</FormAlert>}
              <div className="flex flex-wrap justify-end gap-2">
                <Button variant="secondary" ref={cancel} onClick={close}>
                  {busy ? "Close" : "Cancel"}
                </Button>
                <Button
                  variant={selected.danger ? "dangerConfirm" : "primary"}
                  disabled={
                    disabled ||
                    busy ||
                    !actions.some(
                      (a) =>
                        a.action === selected.action && a.token === selected.token && !a.disabled,
                    )
                  }
                  data-agent-confirm={confirmation.title}
                  onClick={async () => {
                    const { action, id, token, credentials_reviewed } = selected;
                    try {
                      await change.mutateAsync({ action, id, token, credentials_reviewed });
                      if (isOpen()) close();
                    } catch {
                      // Keep the failed decision in the dialog for review.
                    }
                  }}
                >
                  {busy ? "Applying…" : confirmation.label}
                </Button>
              </div>
            </div>
          )
        }
      </Modal>
    </div>
  );
}
