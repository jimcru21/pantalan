import {
  StatusDown,
  StatusOff,
  StatusOK,
  StatusSettingUp,
  StatusUnreachable,
  StatusWarn,
} from "@/api/generated/httpapi";

/**
 * How each level of the Node's status reads: its word, its dot's colours
 * (grey while off), its badge's text colour, and the tint behind the badge
 * in a page header. Setting up shows a spinner in place of the dot.
 */
export const nodeLevels: Record<
  string,
  { label: string; dot?: string; badge: string; tint: string; busy?: boolean }
> = {
  [StatusOK]: { label: "Healthy", dot: "bg-ok ring-ok-soft", badge: "text-ok", tint: "bg-ok-soft" },
  [StatusWarn]: {
    label: "Warning",
    dot: "bg-warn ring-warn-soft",
    badge: "text-warn",
    tint: "bg-warn-soft",
  },
  [StatusDown]: {
    label: "Down",
    dot: "bg-destructive ring-destructive-soft",
    badge: "text-destructive",
    tint: "bg-destructive-soft",
  },
  [StatusUnreachable]: {
    label: "Can't be reached",
    dot: "bg-destructive ring-destructive-soft",
    badge: "text-destructive",
    tint: "bg-destructive-soft",
  },
  [StatusSettingUp]: {
    label: "Setting up",
    badge: "text-progress",
    tint: "bg-progress-soft",
    busy: true,
  },
  [StatusOff]: {
    label: "Unknown",
    badge: "text-muted-foreground before:bg-transparent",
    tint: "bg-secondary",
  },
};
