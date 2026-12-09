/**
 * The Dashboard's theme: dark unless the Admin chose light in this browser.
 * The choice is the `data-theme` attribute on <html>, which the stylesheet
 * and Tailwind's dark: variant follow. theme-head.ts applies a saved choice
 * before the first paint; the app applies it again when it starts. No React
 * here: the head script bundles this file.
 */
export type Theme = "dark" | "light";

const key = "pantalan.theme";
const listeners = new Set<() => void>();

export function savedTheme(): Theme {
  try {
    return localStorage.getItem(key) === "light" ? "light" : "dark";
  } catch {
    return "dark"; // storage blocked
  }
}

export function applyTheme(theme: Theme) {
  document.documentElement.dataset.theme = theme;
  for (const listener of listeners) listener();
}

export function chooseTheme(theme: Theme) {
  applyTheme(theme);
  try {
    localStorage.setItem(key, theme);
  } catch {
    // storage blocked: the choice lasts until the reload
  }
}

export function currentTheme(): Theme {
  return document.documentElement.dataset.theme === "light" ? "light" : "dark";
}

export function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}
