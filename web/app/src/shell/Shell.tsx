import { useState, type ReactElement, type ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import {
  Bell,
  Boxes,
  ChevronLeft,
  GitBranch,
  LayoutDashboard,
  LogOut,
  type LucideIcon,
} from "lucide-react";
import { Link, Outlet, useLocation, useNavigate } from "react-router";
import { StatusOK, StatusWarn, type Node } from "@/api/generated/httpapi";
import { useNode } from "@/api/node";
import { useUnseenNotifications } from "@/api/notifications";
import { signOut as endSession, useSessionCheck } from "@/api/sessions";
import { nodeLevels } from "@/components/node-level";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { useTheme } from "@/use-theme";

// A sidebar entry: a page link, or a button in the footer.
const navItem = cn(
  "flex items-center gap-3 rounded-sm px-3.5 py-2.5 whitespace-nowrap text-sidebar-foreground no-underline outline-none",
  "hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:bg-sidebar-accent focus-visible:text-sidebar-accent-foreground",
);

// `under`: the addresses, besides `to` itself, whose pages are under the
// entry. Projects stays current on its own pages and on every App's.
const nav: { to: string; label: string; icon: LucideIcon; under: string[] }[] = [
  { to: "/", label: "Overview", icon: LayoutDashboard, under: [] },
  { to: "/projects", label: "Projects", icon: Boxes, under: ["/projects/", "/apps"] },
  { to: "/github-connections", label: "GitHub", icon: GitBranch, under: ["/github-connections/"] },
  { to: "/notifications", label: "Notifications", icon: Bell, under: [] },
];

/**
 * The frame around every signed-in page: a dark sidebar that collapses to
 * an icon rail (remembered across reloads), then the page. Below the small
 * breakpoint it is always the rail, so a phone has room for the page.
 */
export function Shell() {
  useSessionCheck();
  const [collapsed, setCollapsed] = useRememberedCollapse();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const { other, switchTheme, name: themeName, Icon: ThemeIcon } = useTheme();
  const node = useNode();
  const unseen = useUnseenNotifications().data?.count ?? 0;
  // Ends the session on the server, so the cookie can't be reused; only
  // then is the Admin signed out.
  const signOut = useMutation({
    mutationFn: endSession,
    onSuccess: () => navigate("/login", { replace: true }),
  });

  return (
    <div
      className={cn(
        "grid min-h-screen grid-cols-[var(--sidebar-width)_minmax(0,1fr)] transition-[grid-template-columns] duration-(--duration-open)",
        collapsed
          ? "[--sidebar-width:4rem]"
          : "[--sidebar-width:13.75rem] max-sm:[--sidebar-width:4rem]",
      )}
    >
      <aside className="sticky top-0 flex h-screen flex-col overflow-hidden border-r border-sidebar-border bg-sidebar text-sidebar-foreground">
        <div className="flex h-14 items-center gap-2.5 px-4 font-extrabold whitespace-nowrap text-sidebar-accent-foreground">
          <span className="grid size-8 flex-none place-items-center rounded-md bg-sidebar-primary text-sidebar-primary-foreground">
            P
          </span>
          <Label collapsed={collapsed}>Pantalan</Label>
        </div>
        <nav aria-label="Dashboard" className="grid gap-0.5 p-2">
          {nav.map(({ to, label, icon: Icon, under }) => {
            const count = to === "/notifications" ? unseen : 0;
            const name = count ? `${label}, ${count} unseen` : label;
            return (
              <RailTip key={to} collapsed={collapsed} tip={name}>
                <Link
                  to={to}
                  aria-label={count ? name : undefined}
                  aria-current={
                    pathname === to || under.some((p) => pathname.startsWith(p))
                      ? "page"
                      : undefined
                  }
                  className={cn(
                    navItem,
                    "relative aria-[current=page]:bg-sidebar-accent aria-[current=page]:text-sidebar-accent-foreground",
                  )}
                >
                  <Icon aria-hidden className="size-4.5 flex-none" />
                  <Label collapsed={collapsed}>{label}</Label>
                  {count > 0 && (
                    // Beside the label; on the rail, on the icon's corner.
                    <span
                      className={cn(
                        "rounded-full bg-sidebar-primary px-1.5 text-xs leading-4.5 font-semibold text-sidebar-primary-foreground",
                        collapsed
                          ? "absolute top-1 left-7"
                          : "ml-auto max-sm:absolute max-sm:top-1 max-sm:left-7",
                      )}
                    >
                      {count}
                    </span>
                  )}
                </Link>
              </RailTip>
            );
          })}
        </nav>
        <div className="mt-auto grid gap-0.5 border-t border-sidebar-border p-2">
          {node.data && <NodeStatus node={node.data} collapsed={collapsed} />}
          <RailTip collapsed={collapsed} tip={themeName}>
            <button
              type="button"
              aria-label={themeName}
              onClick={switchTheme}
              className={cn(navItem, "w-full cursor-pointer text-left")}
            >
              <ThemeIcon aria-hidden className="size-4.5 flex-none" />
              <Label collapsed={collapsed}>
                {other === "light" ? "Light theme" : "Dark theme"}
              </Label>
            </button>
          </RailTip>
          <RailTip collapsed={collapsed} tip="Sign out">
            <button
              type="button"
              disabled={signOut.isPending}
              onClick={() => signOut.mutate()}
              className={cn(navItem, "w-full cursor-pointer text-left")}
            >
              <LogOut aria-hidden className="size-4.5 flex-none" />
              <Label collapsed={collapsed}>Sign out</Label>
            </button>
          </RailTip>
          <button
            type="button"
            aria-expanded={!collapsed}
            aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
            onClick={() => setCollapsed(!collapsed)}
            className={cn(navItem, "w-full cursor-pointer text-left max-sm:hidden")}
          >
            <ChevronLeft
              aria-hidden
              className={cn("size-4.5 flex-none transition-transform", collapsed && "rotate-180")}
            />
            <Label collapsed={collapsed}>Collapse</Label>
          </button>
        </div>
      </aside>
      <div className="min-w-0">
        <Outlet />
      </div>
      {signOut.isError && (
        <div
          role="alert"
          className="fixed right-4 bottom-4 rounded-sm bg-destructive-soft px-3 py-2.5 text-meta text-destructive shadow-dialog"
        >
          Sign-out failed: you are still signed in. Try again.
        </div>
      )}
    </div>
  );
}

// The Node's hostname and status dot, with its count of reasons unless it
// is ok; the reasons are in its name, and its tooltip on the rail.
function NodeStatus({ node, collapsed }: { node: Node; collapsed: boolean }) {
  const { level, reasons } = node.status;
  const host = node.host?.hostname ?? "Node";
  const noun = level === StatusWarn ? "warning" : "problem";
  const count =
    level === StatusOK || reasons.length === 0
      ? ""
      : `${reasons.length} ${noun}${reasons.length === 1 ? "" : "s"}`;
  return (
    <RailTip collapsed={collapsed} tip={[host, ...reasons].join("\n")}>
      <Link
        to="/"
        aria-label={[[host, count].filter(Boolean).join(", "), reasons.join("; ")]
          .filter(Boolean)
          .join(": ")}
        className={navItem}
      >
        <span className="grid size-4.5 flex-none place-items-center">
          <span
            className={cn("size-2 rounded-full", nodeLevels[level]?.dot ?? "bg-sidebar-foreground")}
          />
        </span>
        <Label collapsed={collapsed}>{host}</Label>
        {count && (
          <span className={cn("ml-auto text-xs max-sm:sr-only", collapsed && "sr-only")}>
            {count}
          </span>
        )}
      </Link>
    </RailTip>
  );
}

// A sidebar entry's tooltip, shown only where its label is hidden: on the
// collapsed rail, and below the small breakpoint, where the sidebar is
// always the rail.
function RailTip({
  collapsed,
  tip,
  children,
}: {
  collapsed: boolean;
  tip: ReactNode;
  children: ReactElement;
}) {
  return (
    <Tooltip>
      <TooltipTrigger render={children} />
      <TooltipContent side="right" className={cn("whitespace-pre-line", !collapsed && "sm:hidden")}>
        {tip}
      </TooltipContent>
    </Tooltip>
  );
}

// A sidebar label: hidden from sight on the icon rail (and on a phone), but still the
// accessible name of its link or button.
function Label({ collapsed, children }: { collapsed: boolean; children: string }) {
  return <span className={cn("max-sm:sr-only", collapsed && "sr-only")}>{children}</span>;
}

const collapsedKey = "pantalan.sidebar.collapsed";

function useRememberedCollapse(): [boolean, (collapsed: boolean) => void] {
  const [collapsed, setCollapsed] = useState(() => {
    try {
      return localStorage.getItem(collapsedKey) === "1";
    } catch {
      return false; // storage blocked: start expanded
    }
  });
  return [
    collapsed,
    (next) => {
      setCollapsed(next);
      try {
        localStorage.setItem(collapsedKey, next ? "1" : "0");
      } catch {
        // storage blocked: the choice lasts until the reload
      }
    },
  ];
}
