import { useEffect } from "react";
import { useLocation } from "react-router";

/**
 * On a page opened at an anchor (#source), scrolls to the element with
 * that ID and focuses its marked heading or first field, once it has one. `ready`: false
 * while what comes above the anchor still loads and would push it down.
 */
export function useFocusAnchor(ready = true) {
  const { hash, key } = useLocation();
  useEffect(() => {
    const panel = hash && ready ? document.getElementById(decodeURIComponent(hash.slice(1))) : null;
    if (!panel) return;
    panel.scrollIntoView?.({ block: "start" });
    const focusFirst = () => {
      const field = panel.querySelector<HTMLElement>(
        "[data-anchor-focus], :is(input, select, textarea):not([hidden], [type=hidden], :disabled)",
      );
      field?.focus({ preventScroll: true });
      return !!field;
    };
    if (focusFirst()) return;
    // A panel's fields can come after it (the Source waits for the GitHub Connections).
    const watch = new MutationObserver(() => focusFirst() && watch.disconnect());
    watch.observe(panel, { childList: true, subtree: true });
    return () => watch.disconnect();
  }, [hash, key, ready]);
}
