import type { ReactNode } from "react";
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
 * named, such as a hostname, in monospace. With no `title` yet, the
 * heading holds "…", read out as reading `loading` (e.g. "the App"), so
 * no stand-in word reads as its name. The heading is always a band
 * across the page, so every page starts the same way; `tabs` run along
 * its bottom edge.
 */
export function Page({
  mainId = "main",
  title,
  loading,
  mono,
  up,
  crumbs,
  actions,
  badge,
  meta,
  tabs,
  children,
}: {
  mainId?: string;
  title?: string;
  loading?: string;
  mono?: boolean;
  up?: Crumb;
  crumbs?: Crumb[];
  actions?: ReactNode;
  badge?: ReactNode;
  meta?: ReactNode;
  tabs?: ReactNode;
  children?: ReactNode;
}) {
  const simpleHeading = !up && !crumbs && !badge && !meta && !tabs;
  // Reserve the shell's bell at the top, not beside the full-width metadata.
  const heading = (
    <div className="grid min-w-0 grid-cols-[minmax(0,1fr)] gap-1">
      {(up || crumbs) && (
        <div className="min-w-0 pe-14 wrap-anywhere @min-[32rem]:pe-44">
          {up && (
            <Link to={up.to} className="text-meta text-muted-foreground hover:text-foreground">
              <span aria-hidden>← </span>
              {up.label}
            </Link>
          )}
          {crumbs && <Breadcrumb crumbs={crumbs} current={title ?? "…"} />}
        </div>
      )}
      <div
        className={cn(
          "gap-2 @min-[32rem]:gap-3 @min-[32rem]:pe-44",
          simpleHeading
            ? "flex flex-wrap items-center justify-between pe-14"
            : "grid @min-[32rem]:flex @min-[32rem]:flex-wrap @min-[32rem]:items-center @min-[32rem]:justify-between",
        )}
      >
        <div
          className={cn(
            "flex min-w-0 flex-wrap items-center gap-3",
            !simpleHeading && "@max-[32rem]:min-h-11 @max-[32rem]:pe-14",
          )}
        >
          <h1 className={cn("min-w-0 text-xl font-semibold wrap-anywhere", mono && "font-mono")}>
            {title ?? (
              <>
                <span aria-hidden className="text-muted-foreground">
                  …
                </span>
                <span className="sr-only">Reading {loading ?? "this page"}</span>
              </>
            )}
          </h1>
          {badge}
        </div>
        {actions && <div className="flex min-w-0 flex-wrap gap-2">{actions}</div>}
      </div>
      {meta}
    </div>
  );
  return (
    <main
      id={mainId}
      tabIndex={-1}
      className="grid min-w-0 grid-cols-[minmax(0,1fr)] content-start -outline-offset-2 focus:outline-none focus-visible:outline-2 focus-visible:outline-ring"
    >
      <div
        className={cn(
          "grid grid-cols-[minmax(0,1fr)] gap-4 border-b bg-card px-6 pt-5 max-sm:px-4",
          !tabs && "pb-5",
        )}
      >
        {heading}
        {tabs}
      </div>
      {/* Room at the foot for a floating notice (ReadError), so it covers nothing. */}
      <div className="grid min-w-0 grid-cols-[minmax(0,1fr)] content-start gap-5 p-6 has-[[data-floating]]:pb-36 max-sm:p-4 max-sm:has-[[data-floating]]:pb-48">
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
  app: "max-sm:min-h-[5.8125rem]",
};

/**
 * Holds the meta line's height while what goes in it loads, so the page
 * doesn't move: one line, or as tall as `phone`'s meta wraps on a phone.
 */
export function MetaReserve({ phone = "line" }: { phone?: keyof typeof phoneHeights }) {
  return <div aria-hidden className={cn("min-h-5", phoneHeights[phone])} />;
}

function Breadcrumb({ crumbs, current }: { crumbs: Crumb[]; current: string }) {
  return (
    <nav aria-label="Breadcrumb" className="text-meta">
      <ol className="m-0 flex list-none flex-wrap gap-1.5 p-0">
        {crumbs.map((c) => (
          <li key={c.to} className="flex items-center gap-1.5 text-muted-foreground">
            <Link
              to={c.to}
              className="inline-flex items-center text-muted-foreground no-underline hover:text-foreground max-sm:min-h-6"
            >
              {c.label}
            </Link>
            <span aria-hidden>/</span>
          </li>
        ))}
        <li aria-current="page">{current}</li>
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

export function PagePending({ mainId }: { mainId?: string }) {
  return (
    <Page mainId={mainId}>
      <Loading what="this page" />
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
