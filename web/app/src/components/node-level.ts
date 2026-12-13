import {
  StatusDown,
  StatusOff,
  StatusOK,
  StatusUnreachable,
  StatusWarn,
} from "@/api/generated/httpapi";

/**
 * How each level of the Node's status reads: its word, its dot's colours
 * (grey while off), and its badge's text and tint.
 */
export const nodeLevels: Record<string, { label: string; dot?: string; badge: string }> = {
  [StatusOK]: { label: "Healthy", dot: "bg-ok ring-ok-soft", badge: "text-ok bg-ok-soft" },
  [StatusWarn]: {
    label: "Warning",
    dot: "bg-warn ring-warn-soft",
    badge: "text-warn bg-warn-soft",
  },
  [StatusDown]: {
    label: "Down",
    dot: "bg-destructive ring-destructive-soft",
    badge: "text-destructive bg-destructive-soft",
  },
  [StatusUnreachable]: {
    label: "Can't be reached",
    dot: "bg-destructive ring-destructive-soft",
    badge: "text-destructive bg-destructive-soft",
  },
  [StatusOff]: {
    label: "Unknown",
    badge: "text-muted-foreground bg-secondary before:bg-transparent",
  },
};
