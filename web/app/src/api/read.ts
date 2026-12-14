import { useState } from "react";

/**
 * The query, its error kept while it is read again with nothing to show.
 * TanStack clears the error of a query without data as a read starts, so
 * a page that can't read it would flick back to Reading… at every poll.
 */
export function useKeptError<
  Q extends { error: Error | null; isPending: boolean; isFetching: boolean },
>(query: Q): Q {
  const [kept, setKept] = useState<Error | null>(null);
  const error = query.error ?? (query.isPending && query.isFetching ? kept : null);
  if (error !== kept) setKept(error);
  return error === query.error ? query : { ...query, error };
}
