import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { NavLink, useLocation } from "react-router";
import { Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";

/** A tab has an address and name; a count of null reserves space while loading. */
export type Tab = [to: string, label: string, count?: number | null, matchChildren?: boolean];

/**
 * A page's tabs, as links named `label`: each tab is an address, so
 * reloading or sharing it lands on the same tab. Counts say what's inside
 * before the click. For Page's `tabs`.
 */
export function Tabs({ label, tabs }: { label: string; tabs: Tab[] }) {
  const strip = useRef<HTMLElement>(null);
  const [lastTab, setLastTab] = useState<HTMLAnchorElement | null>(null);
  const [more, setMore] = useState(false);
  const { pathname } = useLocation();

  useEffect(() => {
    if (!lastTab || typeof IntersectionObserver === "undefined") return;
    // At the scroll limit, fractional pixels can still clip the last tab's edge.
    const visible = 0.98;
    const observer = new IntersectionObserver(
      ([entry]) => {
        if (entry) setMore(entry.intersectionRatio < visible);
      },
      { root: strip.current, threshold: visible },
    );
    observer.observe(lastTab);
    return () => observer.disconnect();
  }, [lastTab]);

  useLayoutEffect(() => {
    const nav = strip.current;
    if (!nav || nav.scrollWidth <= nav.clientWidth) return;
    const active = nav.querySelector('[aria-current="page"]');
    if (!active) return;

    // Reveal the current tab on a direct link without scrolling the page off its anchor.
    const { left, right } = nav.getBoundingClientRect();
    const tab = active.getBoundingClientRect();
    const fade = parseFloat(getComputedStyle(nav).scrollPaddingRight) || 0;
    if (tab.left < left) nav.scrollLeft -= Math.ceil(left - tab.left);
    else if (tab.right > right - fade) nav.scrollLeft += Math.ceil(tab.right - right + fade);
  }, [pathname]);

  return (
    <nav
      ref={strip}
      aria-label={label}
      data-more={more || undefined}
      className="-mx-2 flex gap-1 overflow-x-auto max-sm:scroll-pe-8 max-sm:data-more:not-focus-within:[mask-image:linear-gradient(to_right,#000_calc(100%-2rem),transparent)] max-sm:rtl:data-more:not-focus-within:[mask-image:linear-gradient(to_left,#000_calc(100%-2rem),transparent)]"
    >
      {tabs.map(([to, label, count, matchChildren], i) => (
        <NavLink
          key={to}
          ref={i === tabs.length - 1 ? setLastTab : undefined}
          to={to}
          end={!matchChildren}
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
