import type { ReactNode } from "react";
import { Link } from "react-router";
import { cn } from "@/lib/utils";

/** A link to another page, by its address and what it's called. */
export type Crumb = { to: string; label: string };

/**
 * A page's frame inside the shell: its heading, then its content. `crumbs`
 * are the pages above this one, outermost first, shown as breadcrumbs ending
 * in this page's title; `up` links to the page above this one instead;
 * `actions` sit at the heading's end (e.g. a "New App" link), `badge`
 * beside the title and `meta` under it. `mono` sets a title a machine
 * named, such as a hostname, in monospace. The heading is always a band
 * across the page, so every page starts the same way; `tabs` run along
 * its bottom edge.
 */
export function Page({
  title,
  mono,
  up,
  crumbs,
  actions,
  badge,
  meta,
  tabs,
  children,
}: {
  title: string;
  mono?: boolean;
  up?: Crumb;
  crumbs?: Crumb[];
  actions?: ReactNode;
  badge?: ReactNode;
  meta?: ReactNode;
  tabs?: ReactNode;
  children?: ReactNode;
}) {
  const heading = (
    <div className="grid min-w-0 grid-cols-[minmax(0,1fr)] gap-1">
      {up && (
        <Link to={up.to} className="text-meta text-muted-foreground hover:text-foreground">
          <span aria-hidden>← </span>
          {up.label}
        </Link>
      )}
      {crumbs && <Breadcrumb crumbs={crumbs} current={title} />}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 flex-wrap items-center gap-3">
          <h1 className={cn("text-xl font-semibold", mono && "font-mono")}>{title}</h1>
          {badge}
        </div>
        {actions && <div className="flex flex-wrap gap-2">{actions}</div>}
      </div>
      {meta}
    </div>
  );
  return (
    <main
      id="main"
      tabIndex={-1}
      className="grid min-w-0 grid-cols-[minmax(0,1fr)] content-start outline-none"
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
      <div className="grid min-w-0 grid-cols-[minmax(0,1fr)] content-start gap-5 p-6 max-sm:p-4">
        {children}
      </div>
    </main>
  );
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
          <Link to={back.to} className="font-medium text-primary hover:underline">
            {back.label}
          </Link>
        </p>
      </div>
    </Page>
  );
}
