import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type ReactElement,
  type ReactNode,
} from "react";
import { useMutation } from "@tanstack/react-query";
import {
  Boxes,
  CircleArrowUp,
  GitBranch,
  Globe,
  KeyRound,
  LayoutDashboard,
  LogOut,
  PanelLeftClose,
  PanelLeftOpen,
  Server,
  Settings,
  ShieldCheck,
  type LucideIcon,
} from "lucide-react";
import { Link, Outlet, useLocation, useNavigate, useNavigation } from "react-router";
import { useLiveNotifications } from "@/api/notifications";
import { signOut as endSession, useSessionCheck } from "@/api/sessions";
import { useUpgrade } from "@/api/upgrade";
import { NotificationBell } from "@/notifications/NotificationBell";
import { RecoveryBanner } from "@/shell/RecoveryBanner";
import { Connection, ConnectionProvider } from "@/shell/Connection";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { useTheme } from "@/use-theme";
import favicon from "@/favicon.svg";

type SignOutGuard = (signOut: () => void) => void;
export type RegisterSignOutGuard = (guard: SignOutGuard) => () => void;

// A sidebar entry: a page link, or a button in the footer.
const navItem = cn(
  "flex min-h-11 items-center gap-2 rounded-sm px-2.5 py-2 whitespace-nowrap text-sidebar-foreground no-underline outline-none",
  // Focus is a ring, not the fill, so it never reads as the current page.
  "hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:ring-2 focus-visible:ring-sidebar-ring focus-visible:ring-inset",
);

const currentItem =
  "aria-[current=page]:bg-sidebar-primary/35 aria-[current=page]:font-semibold aria-[current=page]:text-sidebar-accent-foreground";

// `under`: the addresses, besides `to` itself, whose pages are under the
// entry. Projects stays current on its own pages and on every App's.
const nav: {
  label: string;
  links: { to: string; label: string; icon: LucideIcon; under: string[] }[];
}[] = [
  {
    label: "Work",
    links: [
      { to: "/", label: "Overview", icon: LayoutDashboard, under: [] },
      {
        to: "/projects",
        label: "Projects",
        icon: Boxes,
        under: ["/projects/", "/apps", "/databases"],
      },
      {
        to: "/github-connections",
        label: "GitHub",
        icon: GitBranch,
        under: ["/github-connections/"],
      },
    ],
  },
  {
    label: "Infrastructure",
    links: [
      { to: "/nodes", label: "Nodes", icon: Server, under: ["/nodes/"] },
      { to: "/security", label: "Security", icon: ShieldCheck, under: ["/security/"] },
      { to: "/dns", label: "DNS", icon: Globe, under: [] },
      { to: "/ssh-keys", label: "SSH keys", icon: KeyRound, under: [] },
    ],
  },
];

/**
 * The frame around every signed-in page: a top bar and a sidebar that collapses to
 * an icon rail (remembered across reloads), then the page. Below the small
 * breakpoint it is always the rail, so a phone has room for the page.
 */
export function Shell({
  pageFor,
}: {
  pageFor: (pathname: string) => {
    key: string;
    title: string;
    Pending: ComponentType<{ mainId?: string; title: string }>;
  };
}) {
  useSessionCheck();
  useLiveNotifications();
  const [collapsed, setCollapsed] = useRememberedCollapse();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const navigation = useNavigation();
  const page = useMemo(() => pageFor(pathname).key, [pathname, pageFor]);
  const next = navigation.state === "loading" ? pageFor(navigation.location.pathname) : null;
  // Hiding the outlet while a tab loads would blur its focused link.
  const pending = next && next.key !== page ? next : null;
  const mainId = pending ? "pending-main" : "main";
  const { other, switchTheme, name: themeName, Icon: ThemeIcon } = useTheme();
  const entry = cn(navItem, "max-sm:justify-center", collapsed && "justify-center");
  const updateAvailable = useUpgrade().data?.newer;
  // On a new page (not a tab of the same one), focus it, so a screen reader
  // starts there and keyboard users don't tab through the sidebar again.
  const lastPage = useRef(page);
  useEffect(() => {
    if (page === lastPage.current) return;
    lastPage.current = page;
    document.getElementById("main")?.focus({ preventScroll: true });
  }, [page]);
  const signOutGuard = useRef<SignOutGuard | null>(null);
  const registerSignOutGuard = useCallback((guard: SignOutGuard) => {
    signOutGuard.current = guard;
    return () => {
      signOutGuard.current = null;
    };
  }, []);
  // Ends the session on the server, so the cookie can't be reused; only
  // then is the Admin signed out.
  const signOut = useMutation({
    mutationFn: endSession,
    onSuccess: () => navigate("/login", { replace: true }),
  });

  return (
    <div
      className={cn(
        "grid min-h-dvh grid-cols-[var(--sidebar-width)_minmax(0,1fr)] transition-[grid-template-columns] duration-(--duration-open) motion-reduce:transition-none",
        collapsed
          ? "[--sidebar-width:4rem]"
          : "[--sidebar-width:14.5rem] max-sm:[--sidebar-width:4rem]",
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
      <aside
        id="dashboard-sidebar"
        className="sticky top-(--shell-inset) ms-(--shell-inset) my-(--shell-inset) flex h-[calc(100dvh-var(--shell-inset)*2)] flex-col overflow-y-auto overscroll-contain rounded-lg border border-sidebar-border bg-sidebar text-sidebar-foreground"
      >
        <div
          className={cn(
            "flex min-h-(--top-bar-height) shrink-0 items-center justify-between gap-2 border-b border-sidebar-border px-3 max-sm:justify-center max-sm:px-0",
            collapsed && "sm:flex-col sm:gap-1 sm:px-0 sm:py-2",
          )}
        >
          <div className="flex items-center gap-2.5 font-extrabold text-sidebar-accent-foreground">
            <img src={favicon} alt="" className="size-8 flex-none" />
            <Label collapsed={collapsed}>Pantalan</Label>
          </div>
          <button
            type="button"
            aria-controls="dashboard-sidebar"
            aria-expanded={!collapsed}
            aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
            onClick={() => setCollapsed(!collapsed)}
            className={cn(
              navItem,
              "size-11 max-w-full shrink-0 cursor-pointer justify-center p-0 max-sm:hidden",
            )}
          >
            {collapsed ? (
              <PanelLeftOpen aria-hidden className="size-4.5" />
            ) : (
              <PanelLeftClose aria-hidden className="size-4.5" />
            )}
          </button>
        </div>
        <nav
          aria-label="Dashboard"
          className={cn("grid gap-4 px-2 py-3 max-sm:px-1", collapsed && "sm:px-1")}
        >
          {nav.map(({ label, links }) => (
            <div key={label}>
              <p
                aria-hidden
                className={cn(
                  "mb-1 px-2.5 text-xs font-semibold max-sm:hidden",
                  collapsed && "hidden",
                )}
              >
                {label}
              </p>
              <ul aria-label={label} className="grid gap-0.5">
                {links.map(({ to, label, icon: Icon, under }) => (
                  <li key={to}>
                    <RailTip collapsed={collapsed} tip={label}>
                      <Link
                        to={to}
                        aria-current={
                          pathname === to || under.some((p) => pathname.startsWith(p))
                            ? "page"
                            : undefined
                        }
                        className={cn(entry, currentItem)}
                      >
                        <Icon aria-hidden className="size-4.5 flex-none" />
                        <Label collapsed={collapsed}>{label}</Label>
                      </Link>
                    </RailTip>
                  </li>
                ))}
              </ul>
            </div>
          ))}
        </nav>
        <div
          className={cn(
            "mt-auto grid shrink-0 gap-0.5 border-t border-sidebar-border p-2 max-sm:px-1",
            collapsed && "sm:px-1",
          )}
        >
          <RailTip collapsed={collapsed} tip="Settings">
            <Link
              to="/settings"
              aria-current={
                pathname === "/settings" || pathname.startsWith("/settings/") ? "page" : undefined
              }
              className={cn(entry, currentItem)}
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
              className={cn(entry, "w-full cursor-pointer text-left")}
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
              onClick={() => {
                const guard = signOutGuard.current;
                if (guard) guard(() => signOut.mutate());
                else signOut.mutate();
              }}
              className={cn(entry, "w-full cursor-pointer text-left")}
            >
              <LogOut aria-hidden className="size-4.5 flex-none" />
              <Label collapsed={collapsed}>Sign out</Label>
            </button>
          </RailTip>
          {updateAvailable && (
            <RailTip collapsed={collapsed} tip="Update available">
              <Link to="/settings#upgrades" className={entry}>
                <CircleArrowUp aria-hidden className="size-4.5 flex-none" />
                <Label collapsed={collapsed}>Update available</Label>
              </Link>
            </RailTip>
          )}
          <ConnectionProvider>
            <Connection collapsed={collapsed} className={entry} />
          </ConnectionProvider>
        </div>
      </aside>
      <div className="@container min-w-0">
        <header
          id="dashboard-header"
          className="sticky top-(--shell-inset) z-30 mx-(--page-gutter) my-(--shell-inset) flex h-(--top-bar-height) items-center justify-end rounded-lg border bg-card px-2"
        >
          <NotificationBell />
        </header>
        <RecoveryBanner />
        {pending && <pending.Pending mainId={mainId} title={pending.title} />}
        <div hidden={!!pending}>
          <Outlet context={registerSignOutGuard} />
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
  return <span className={cn("truncate max-sm:sr-only", collapsed && "sr-only")}>{children}</span>;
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
