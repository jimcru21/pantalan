import type { ReactNode } from "react";
import { ChevronRight } from "lucide-react";
import { Link } from "react-router";
import { Loading } from "@/components/spinner";
import { cn } from "@/lib/utils";
import { UpgradeBanner } from "@/shell/UpgradeBanner";

/** A link to another page, by its address and what it's called. */
export type Crumb = { to: string; label: string };

/**
 * A page's frame inside the shell: its heading, then its content. `crumbs`
 * are the pages above this one, outermost first, shown as breadcrumbs ending
 * in this page's title; `up` links to the page above this one instead;
 * `actions` sit at the heading's end (e.g. a "New App" link), `badge`
 * beside the title and `meta` under it. `mono` sets a title a machine
 * named, such as a hostname, in monospace. The inset heading aligns with
 * the page content; `tabs` run along its bottom edge.
 */
export function Page({
  mainId = "main",
  title,
  mono,
  up,
  crumbs,
  breadcrumbAction,
  actions,
  badge,
  meta,
  tabs,
  children,
}: {
  mainId?: string;
  title: ReactNode;
  mono?: boolean;
  up?: Crumb;
  crumbs?: Crumb[];
  breadcrumbAction?: ReactNode;
  actions?: ReactNode;
  badge?: ReactNode;
  meta?: ReactNode;
  tabs?: ReactNode;
  children?: ReactNode;
}) {
  const heading = (
    <div className="grid min-w-0 grid-cols-[minmax(0,1fr)] gap-1">
      {(up || crumbs) && (
        <div className="min-w-0 wrap-anywhere">
          {up && (
            <Link to={up.to} className="text-meta text-muted-foreground hover:text-foreground">
              <span aria-hidden>← </span>
              {up.label}
            </Link>
          )}
          {crumbs && (
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <Breadcrumb crumbs={crumbs} current={title} />
              {breadcrumbAction && (
                <div className="flex @max-[26rem]:basis-full">{breadcrumbAction}</div>
              )}
            </div>
          )}
        </div>
      )}
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <div
          className={cn(
            "flex min-w-0 flex-[1_1_10rem] flex-wrap items-center gap-3",
            actions ? "@max-[40rem]:basis-full" : "@max-[40rem]:basis-0",
          )}
        >
          <h1 className={cn("min-w-0 text-xl font-semibold wrap-anywhere", mono && "font-mono")}>
            {title}
          </h1>
          {badge}
        </div>
        {actions && <div className="flex min-w-0 max-w-full flex-wrap gap-2">{actions}</div>}
      </div>
      {meta}
    </div>
  );
  return (
    <main
      id={mainId}
      tabIndex={-1}
      className="mx-(--page-gutter) grid min-w-0 grid-cols-[minmax(0,1fr)] content-start rounded-lg outline-offset-2 focus:outline-none focus-visible:outline-2 focus-visible:outline-ring"
    >
      <header data-slot="page-header" className="grid grid-cols-[minmax(0,1fr)] gap-4 pt-4">
        {heading}
        {tabs}
      </header>
      {/* Room at the foot for a floating notice (ReadError), so it covers nothing. */}
      <div className="grid min-w-0 grid-cols-[minmax(0,1fr)] content-start gap-5 py-5 has-[[data-floating]]:pb-36 max-sm:py-4 max-sm:has-[[data-floating]]:pb-48">
        <UpgradeBanner />
        {children}
      </div>
    </main>
  );
}

// How tall each page's meta wraps on a phone, as measured there.
const phoneHeights = {
  line: "",
  node: "max-sm:min-h-[2.8125rem]",
  database: "max-sm:min-h-[5.5rem]",
};

/**
 * Holds the meta line's height while what goes in it loads, so the page
 * doesn't move: one line, or as tall as `phone`'s meta wraps on a phone.
 */
export function MetaReserve({ phone = "line" }: { phone?: keyof typeof phoneHeights }) {
  return <div aria-hidden className={cn("min-h-5", phoneHeights[phone])} />;
}

function Breadcrumb({ crumbs, current }: { crumbs: Crumb[]; current: ReactNode }) {
  return (
    <nav aria-label="Breadcrumb" className="min-w-0 text-meta">
      <ol className="m-0 flex list-none flex-wrap items-center gap-x-2 gap-y-0 p-0">
        {crumbs.map((c) => (
          <li key={c.to} className="flex min-w-0 items-center gap-2">
            <Link
              to={c.to}
              className="inline-flex min-h-9 min-w-0 items-center rounded-sm font-medium text-primary underline decoration-current/50 underline-offset-4 hover:decoration-current focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
            >
              {c.label}
            </Link>
            <ChevronRight
              aria-hidden
              className="size-3.5 shrink-0 text-muted-foreground rtl:rotate-180"
            />
          </li>
        ))}
        <li aria-current="page" className="min-w-0 font-semibold">
          {current}
        </li>
      </ol>
    </nav>
  );
}

/**
 * Holds a row of action buttons' place while what they act on loads: as
 * tall as a button, and too wide to share a phone's line with the title,
 * so it wraps there as the buttons do.
 */
export function ActionsReserve() {
  return <div aria-hidden className="h-[2.375rem] w-[22rem] max-w-full" />;
}

export function PagePending({ mainId, title }: { mainId?: string; title: string }) {
  return (
    <Page mainId={mainId} title={title}>
      <Loading what="this page" layout="panel" />
    </Page>
  );
}

/** The page for an address that names nothing: a heading, why, and a way back. */
export function NotFoundPage({
  title,
  back,
  children,
}: {
  title: string;
  back: Crumb;
  children: ReactNode;
}) {
  return (
    <Page title={title}>
      <div className="grid gap-2 rounded-md border bg-card px-4 py-8 text-center shadow-card">
        <p className="m-0 text-muted-foreground">{children}</p>
        <p className="m-0">
          <Link to={back.to}>{back.label}</Link>
        </p>
      </div>
    </Page>
  );
}
