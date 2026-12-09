import { useSyncExternalStore } from "react";
import { chooseTheme, currentTheme, subscribe, type Theme } from "@/theme";

/** The theme the page is in, the other one, and a switch to that one. */
export function useTheme() {
  const theme = useSyncExternalStore(subscribe, currentTheme);
  const other: Theme = theme === "dark" ? "light" : "dark";
  return { theme, other, switchTheme: () => chooseTheme(other) };
}
