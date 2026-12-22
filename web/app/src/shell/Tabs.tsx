import { useLayoutEffect, useRef, type ReactNode } from "react";
import { NavLink, useLocation } from "react-router";
import { Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";

/** A tab: its address, its name, and a count of what's inside, if any: null while it loads. */
export type Tab = [to: string, label: string, count?: number | null];

/**
 * A page's tabs, as links named `label`: each tab is an address, so
 * reloading or sharing it lands on the same tab. Counts say what's inside
 * before the click. For Page's `tabs`.
 */
export function Tabs({ label, tabs }: { label: string; tabs: Tab[] }) {
  const strip = useRef<HTMLElement>(null);
  const { pathname } = useLocation();

  useLayoutEffect(() => {
    const nav = strip.current;
    if (!nav || nav.scrollWidth <= nav.clientWidth) return;
    const active = nav.querySelector('[aria-current="page"]');
    if (!active) return;

    // Reveal the current tab on a direct link without scrolling the page off its anchor.
    const { left, right } = nav.getBoundingClientRect();
    const tab = active.getBoundingClientRect();
    const fade = parseFloat(getComputedStyle(nav).paddingRight);
    if (tab.left < left) nav.scrollLeft -= Math.ceil(left - tab.left);
    else if (tab.right > right - fade) nav.scrollLeft += Math.ceil(tab.right - right + fade);
  }, [pathname]);

  return (
    // On a phone the strip scrolls; its right edge fades to say there's more.
    <nav
      ref={strip}
      aria-label={label}
      className="-mx-2 flex gap-1 overflow-x-auto max-sm:scroll-pr-8 max-sm:pr-8 max-sm:[mask-image:linear-gradient(to_right,#000_calc(100%-2rem),transparent)]"
    >
      {tabs.map(([to, label, count]) => (
        <NavLink
          key={to}
          to={to}
          end
          className={({ isActive }) =>
            cn(
              "mx-0 flex items-center gap-1.5 border-b-2 px-3 pt-1.5 pb-2.5 font-medium whitespace-nowrap text-muted-foreground no-underline outline-none hover:text-foreground focus-visible:text-foreground focus-visible:ring-3 focus-visible:ring-ring focus-visible:ring-inset",
              isActive ? "border-primary text-foreground" : "border-transparent",
            )
          }
        >
          {({ isPending }) => (
            <>
              {label}{" "}
              {count !== undefined && (
                <span
                  aria-hidden={count === null}
                  className={cn(
                    "rounded-full bg-secondary px-1.5 text-2xs font-semibold text-muted-foreground tabular-nums",
                    // Drawn, not text: a count still loading isn't part of the tab's name.
                    count === null && "before:content-['…']",
                  )}
                >
                  {count}
                </span>
              )}
              {isPending && (
                <span aria-hidden className="contents">
                  <Spinner />
                </span>
              )}
            </>
          )}
        </NavLink>
      ))}
    </nav>
  );
}

/** A link to another tab of the page, e.g. a panel's "Open Logs". */
export function TabLink({ to, children }: { to: string; children: ReactNode }) {
  return (
    <NavLink
      to={to}
      className="inline-flex items-center text-meta font-medium text-primary no-underline hover:underline max-sm:min-h-6"
    >
      {children}
    </NavLink>
  );
}
