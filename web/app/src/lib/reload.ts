/** Loads the page again: a module of its own, so tests can stand in for it (jsdom can't reload). */
export function reloadPage() {
  window.location.reload();
}
