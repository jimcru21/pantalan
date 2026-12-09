import { StatusDown, StatusOff, StatusOK, StatusWarn } from "@/api/generated/httpapi";

/** How each level of the Node's status reads: its word, and its dot's colours (grey while off). */
export const nodeLevels: Record<string, { label: string; dot?: string }> = {
  [StatusOK]: { label: "Ok", dot: "bg-ok ring-ok-soft" },
  [StatusWarn]: { label: "Warning", dot: "bg-warn ring-warn-soft" },
  [StatusDown]: { label: "Down", dot: "bg-destructive ring-destructive-soft" },
  [StatusOff]: { label: "Unknown" },
};
