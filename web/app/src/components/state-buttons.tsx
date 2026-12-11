import type { ReactNode } from "react";
import { buttonClass } from "@/components/form";
import { Spinner } from "@/components/spinner";

export type StateAction = "stop" | "start" | "restart";

const labels: Record<StateAction, string> = { stop: "Stop", start: "Start", restart: "Restart" };

/**
 * Stop and Restart (or Start) for something that runs, all disabled
 * together; the `pending` one, whose request is in flight, shows a
 * spinner. `children` sits after them, and `error` shows under them.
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
      {actions.map((name) => (
        <button
          key={name}
          type="button"
          className={buttonClass.secondary}
          disabled={disabled}
          onClick={() => onAction(name)}
        >
          {pending === name && <Spinner />}
          {labels[name]}
        </button>
      ))}
      {children}
      {error && (
        <p role="alert" className="m-0 basis-full text-meta text-destructive">
          {error.message}
        </p>
      )}
    </>
  );
}
