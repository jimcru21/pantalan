import type { ReactNode } from "react";
import { buttonClass } from "@/components/form";

export type StateAction = "stop" | "start" | "restart";

const labels: Record<StateAction, string> = { stop: "Stop", start: "Start", restart: "Restart" };

/**
 * Stop and Restart (or Start) for something that runs, all disabled
 * together; `children` sits after them, and `error` shows under them.
 */
export function StateButtons({
  actions,
  disabled,
  error,
  onAction,
  children,
}: {
  actions: StateAction[];
  disabled: boolean;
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
