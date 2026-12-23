import { Fragment, type ReactNode } from "react";
import { Square } from "lucide-react";
import { buttonClass } from "@/components/form";
import { Spinner } from "@/components/spinner";

export type StateAction = "stop" | "start" | "restart";

const labels: Record<StateAction, string> = { stop: "Stop", start: "Start", restart: "Restart" };

/**
 * Stop and Restart (or Start) for something that runs, all disabled
 * together; the `pending` one, whose request is in flight, shows a
 * spinner. The main action comes first, and a rule sets Stop apart from
 * Restart. Errors show below the actions. The parent must be a flex box.
 */
export function StateButtons({
  actions,
  disabled,
  pending,
  error,
  onAction,
  children,
}: {
  actions: StateAction[];
  disabled: boolean;
  pending?: StateAction;
  error: Error | null;
  onAction: (action: StateAction) => void;
  children?: ReactNode;
}) {
  return (
    <>
      {children}
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        {actions.map((name, i) => (
          <Fragment key={name}>
            <button
              type="button"
              className={name === "stop" ? buttonClass.danger : buttonClass.secondary}
              disabled={disabled}
              onClick={() => onAction(name)}
            >
              {pending === name ? (
                <Spinner />
              ) : (
                name === "stop" && <Square aria-hidden className="size-3.5" />
              )}
              {labels[name]}
            </button>
            {name === "stop" && i < actions.length - 1 && (
              <span aria-hidden className="mx-1 h-5 w-px self-center bg-border" />
            )}
          </Fragment>
        ))}
      </div>
      {error && (
        <p role="alert" className="m-0 basis-full text-meta text-destructive">
          {error.message}
        </p>
      )}
    </>
  );
}
