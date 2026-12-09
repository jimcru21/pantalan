import { useSyncExternalStore } from "react";
import { Moon, Sun } from "lucide-react";
import { chooseTheme, currentTheme, subscribe, type Theme } from "@/theme";

/**
 * The theme the page is in, the other one, and a switch to that one, with
 * the toggle's name and icon, which say the theme it switches to.
 */
export function useTheme() {
  const theme = useSyncExternalStore(subscribe, currentTheme);
  const other: Theme = theme === "dark" ? "light" : "dark";
  return {
    theme,
    other,
    switchTheme: () => chooseTheme(other),
    name: `Switch to ${other} theme`,
    Icon: other === "light" ? Sun : Moon,
  };
}
