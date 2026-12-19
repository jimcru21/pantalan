import { useEffect, useMemo, useRef, useState, type ReactElement, type ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import {
  Boxes,
  ChevronLeft,
  GitBranch,
  Globe,
  KeyRound,
  LayoutDashboard,
  LogOut,
  Server,
  Settings,
  ShieldCheck,
  Tag,
  type LucideIcon,
} from "lucide-react";
import { Link, Outlet, useLocation, useNavigate, useNavigation } from "react-router";
import { useLiveNotifications } from "@/api/notifications";
import { signOut as endSession, useSessionCheck } from "@/api/sessions";
import { useUpgrade } from "@/api/upgrade";
import { NotificationBell } from "@/notifications/NotificationBell";
import { Release } from "@/components/release";
import { Connection } from "@/shell/Connection";
import { PagePending } from "@/shell/Page";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { useTheme } from "@/use-theme";
import favicon from "@/favicon.svg";

// A sidebar entry: a page link, or a button in the footer.
const navItem = cn(
  "flex items-center gap-3 rounded-sm px-3.5 py-2.5 whitespace-nowrap text-sidebar-foreground no-underline outline-none",
  // Focus is a ring, not the fill, so it never reads as the current page.
  "hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:ring-2 focus-visible:ring-sidebar-ring focus-visible:ring-inset",
);

const currentItem =
  "aria-[current=page]:bg-sidebar-accent aria-[current=page]:text-sidebar-accent-foreground";

// `under`: the addresses, besides `to` itself, whose pages are under the
// entry. Projects stays current on its own pages and on every App's.
const nav: { to: string; label: string; icon: LucideIcon; under: string[] }[] = [
  { to: "/", label: "Overview", icon: LayoutDashboard, under: [] },
  { to: "/projects", label: "Projects", icon: Boxes, under: ["/projects/", "/apps", "/databases"] },
  { to: "/github-connections", label: "GitHub", icon: GitBranch, under: ["/github-connections/"] },
  { to: "/nodes", label: "Nodes", icon: Server, under: ["/nodes/"] },
  { to: "/security", label: "Security", icon: ShieldCheck, under: [] },
  { to: "/dns", label: "DNS", icon: Globe, under: [] },
  { to: "/ssh-keys", label: "SSH keys", icon: KeyRound, under: [] },
];

/**
 * The frame around every signed-in page: a dark sidebar that collapses to
 * an icon rail (remembered across reloads), then the page. The sidebar
 * also holds Notifications, so there is no bar above the page. Below the small
 * breakpoint it is always the rail, so a phone has room for the page.
 */
export function Shell({ pageKey }: { pageKey: (pathname: string) => string }) {
  useSessionCheck();
  useLiveNotifications();
  const [collapsed, setCollapsed] = useRememberedCollapse();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const navigation = useNavigation();
  const page = useMemo(() => pageKey(pathname), [pathname, pageKey]);
  // Hiding the outlet while a tab loads would blur its focused link.
  const loadingPage =
    navigation.state === "loading" && pageKey(navigation.location.pathname) !== page;
  const mainId = loadingPage ? "pending-main" : "main";
  const { other, switchTheme, name: themeName, Icon: ThemeIcon } = useTheme();
  const upgrade = useUpgrade().data;
  const version =
    upgrade &&
    (upgrade.newer ? `${upgrade.running}, ${upgrade.latest} available` : upgrade.running);
  // On a new page (not a tab of the same one), focus it, so a screen reader
  // starts there and keyboard users don't tab through the sidebar again.
  const lastPage = useRef(page);
  useEffect(() => {
    if (page === lastPage.current) return;
    lastPage.current = page;
    document.getElementById("main")?.focus({ preventScroll: true });
  }, [page]);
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
      <a
        href={`#${mainId}`}
        onClick={(e) => {
          e.preventDefault();
          document.getElementById(mainId)?.focus();
        }}
        className="sr-only rounded-sm bg-card px-3 py-2 font-medium shadow-dialog focus:not-sr-only focus:fixed focus:top-3 focus:left-3 focus:z-50 focus:outline-2 focus:outline-ring"
      >
        Skip to content
      </a>
      <aside className="sticky top-0 flex h-screen flex-col overflow-hidden border-r border-sidebar-border bg-sidebar text-sidebar-foreground">
        <div className="flex h-14 items-center gap-2.5 px-4 font-extrabold whitespace-nowrap text-sidebar-accent-foreground">
          <img src={favicon} alt="" className="size-8 flex-none" />
          <Label collapsed={collapsed}>Pantalan</Label>
        </div>
        <nav aria-label="Dashboard" className="grid gap-0.5 p-2">
          {nav.map(({ to, label, icon: Icon, under }) => (
            <RailTip key={to} collapsed={collapsed} tip={label}>
              <Link
                to={to}
                aria-current={
                  pathname === to || under.some((p) => pathname.startsWith(p)) ? "page" : undefined
                }
                className={cn(navItem, currentItem)}
              >
                <Icon aria-hidden className="size-4.5 flex-none" />
                <Label collapsed={collapsed}>{label}</Label>
              </Link>
            </RailTip>
          ))}
          <NotificationBell
            className={navItem}
            collapsed={collapsed}
            label={<Label collapsed={collapsed}>Notifications</Label>}
          />
        </nav>
        <div className="mt-auto grid gap-0.5 border-t border-sidebar-border p-2">
          <Connection collapsed={collapsed} />
          <RailTip collapsed={collapsed} tip="Settings">
            <Link
              to="/settings"
              aria-current={pathname === "/settings" ? "page" : undefined}
              className={cn(navItem, currentItem)}
            >
              <Settings aria-hidden className="size-4.5 flex-none" />
              <Label collapsed={collapsed}>Settings</Label>
            </Link>
          </RailTip>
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
          {upgrade && (
            <RailTip collapsed={collapsed} tip={`Pantalan ${version}`}>
              <Link
                to="/settings#upgrades"
                aria-label={`Pantalan ${version}`}
                className={cn(navItem, "relative text-xs text-sidebar-foreground/70")}
              >
                <Tag aria-hidden className="size-4.5 flex-none" />
                <Label collapsed={collapsed}>
                  <Release name={upgrade.running} />
                  {upgrade.newer && (
                    <>
                      , <Release name={upgrade.latest} /> available
                    </>
                  )}
                </Label>
                {upgrade?.newer && collapsed && (
                  <span
                    aria-hidden
                    className="newer-release-dot absolute top-2 left-7 size-2 rounded-full bg-primary"
                  />
                )}
              </Link>
            </RailTip>
          )}
        </div>
      </aside>
      <div className="min-w-0">
        {loadingPage && <PagePending mainId={mainId} />}
        <div hidden={loadingPage}>
          <Outlet />
        </div>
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
function Label({ collapsed, children }: { collapsed: boolean; children: ReactNode }) {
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
