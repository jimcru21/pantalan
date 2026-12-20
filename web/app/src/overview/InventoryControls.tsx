import type { UseQueryResult } from "@tanstack/react-query";
import {
  Pagination,
  PaginationItem,
  PaginationList,
  PaginationNext,
  PaginationPrevious,
} from "@ui-sdk/react/pagination";
import type { ReactNode } from "react";
import type { NodeContainerPage, NodeImagePage } from "@/api/generated/httpapi";
import { buttonClass, Field, inputClass } from "@/components/form";
import { ReadError, staleSince } from "@/components/read-error";
import { formatCount } from "@/lib/format";
import { cn } from "@/lib/utils";

export function InventoryFilters({
  searchLabel,
  search,
  onSearch,
  children,
}: {
  searchLabel: string;
  search: string;
  onSearch: (q: string) => void;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-wrap items-end gap-3">
      <form
        className="flex min-w-0 max-w-90 flex-[1_1_16rem] items-end gap-2"
        onSubmit={(event) => {
          event.preventDefault();
          onSearch(String(new FormData(event.currentTarget).get("q") ?? "").trim());
        }}
      >
        <div className="min-w-0 flex-1">
          <Field label={searchLabel}>
            {(field) => (
              <input
                {...field}
                type="search"
                name="q"
                defaultValue={search}
                className={inputClass}
              />
            )}
          </Field>
        </div>
        <button type="submit" className={buttonClass.secondary}>
          Search
        </button>
      </form>
      {children}
    </div>
  );
}

export function InventorySelect({
  label,
  value,
  onChange,
  options,
}: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  options: [value: string, label: string][];
}) {
  return (
    <Field label={label}>
      {(field) => (
        <select
          {...field}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          className={inputClass}
        >
          {options.map(([value, label]) => (
            <option key={value} value={value}>
              {label}
            </option>
          ))}
        </select>
      )}
    </Field>
  );
}

const pageButton = cn(
  buttonClass.small,
  "aria-disabled:cursor-default aria-disabled:opacity-60 aria-disabled:hover:bg-card",
);

export function InventoryResults({
  label,
  query,
  every,
  onPageChange,
  unavailable,
  children,
}: {
  label: "Containers" | "Images";
  query: Pick<
    UseQueryResult<NodeContainerPage | NodeImagePage>,
    "data" | "dataUpdatedAt" | "error" | "isFetching" | "refetch"
  >;
  every: string;
  onPageChange: (page: number) => void;
  unavailable: ReactNode;
  children: ReactNode;
}) {
  const data = unavailable ? undefined : query.data;
  const pageCount = data ? Math.max(1, Math.ceil(data.total / data.page_size)) : 1;
  return (
    <>
      <Pagination
        aria-label={`${label} pagination`}
        className="flex flex-wrap items-center justify-between gap-2"
        page={data?.page ?? 1}
        pageCount={pageCount}
        disabled={!data}
        onPageChange={onPageChange}
      >
        <span role="status" className="text-meta text-muted-foreground">
          {data &&
            (data.total === 0
              ? "0 results"
              : `Page ${formatCount(data.page)} of ${formatCount(pageCount)} · ${formatCount(data.total)} ${data.total === 1 ? "result" : "results"}`)}
        </span>
        <PaginationList className="m-0 flex list-none gap-2 p-0">
          <PaginationItem>
            <PaginationPrevious className={pageButton}>Previous page</PaginationPrevious>
          </PaginationItem>
          <PaginationItem>
            <PaginationNext className={pageButton}>Next page</PaginationNext>
          </PaginationItem>
        </PaginationList>
      </Pagination>
      {unavailable || (
        <>
          <ReadError query={query} what={`the ${label.toLowerCase()}`} every={every} part />
          {(!query.error || data) && (
            <div className={cn("grid min-w-0", staleSince(query) && "[&_tbody]:grayscale")}>
              {children}
            </div>
          )}
        </>
      )}
    </>
  );
}
