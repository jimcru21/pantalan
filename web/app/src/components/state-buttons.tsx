import { Fragment, type ReactNode } from "react";
import { Square } from "lucide-react";
import { buttonClass } from "@/components/form";
import { Spinner } from "@/components/spinner";

export type StateAction = "stop" | "start" | "restart";

const labels: Record<StateAction, string> = { stop: "Stop", start: "Start", restart: "Restart" };

/**
 * Stop and Restart (or Start) for something that runs, all disabled
 * together; the `pending` one, whose request is in flight, shows a
 * spinner. Stop is the danger button, set apart from the rest by a rule. `children` sits after them (but comes first in tab order: it is the main action), and `error` shows under them. The parent must be a flex box.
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
      {/* First to tab to, as the page's main action, but shown after the rest. */}
      {children && <span className="order-1 flex">{children}</span>}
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
          {name === "stop" && (i < actions.length - 1 || children) && (
            <span aria-hidden className="mx-1 h-5 w-px self-center bg-border" />
          )}
        </Fragment>
      ))}
      {error && (
        <p role="alert" className="order-2 m-0 basis-full text-meta text-destructive">
          {error.message}
        </p>
      )}
    </>
  );
}
