// Applies a saved theme before the first paint. Built on its own into a
// classic <script src> in <head> (vite.config.ts): a module would run only
// after the page is parsed, and the CSP allows no inline script.
import { applyTheme, savedTheme } from "./theme";

applyTheme(savedTheme());
