/**
 * The Project canvas's columns: the Apps' IDs, left column first, each
 * column in creation order. An App with no incoming Link is in the left
 * column; any other sits one column right of the rightmost App that links to
 * it. apps come in creation order. A Link that closes a cycle is set aside
 * for the columns, so the Apps in the cycle keep creation order, left to right.
 */
export function columnsOf(apps: { id: string; links: string[] }[]): string[][] {
  const linksOf = new Map(apps.map((a) => [a.id, a.links]));
  const order = new Map(apps.map((a, i) => [a.id, i]));
  // The Apps each App reaches by following Links.
  const reach = (from: string) => {
    const seen = new Set<string>();
    const walk = (id: string) => {
      for (const to of linksOf.get(id) ?? []) {
        if (linksOf.has(to) && !seen.has(to)) {
          seen.add(to);
          walk(to);
        }
      }
    };
    walk(from);
    return seen;
  };
  const reaches = new Map(apps.map((a) => [a.id, reach(a.id)]));
  // The Links that count for the columns: all but those back to an App created
  // no later that reaches this one, which close a cycle.
  const linkers = new Map<string, string[]>(apps.map((a) => [a.id, []]));
  for (const a of apps) {
    for (const to of a.links) {
      if (!linksOf.has(to)) continue;
      if (order.get(to)! <= order.get(a.id)! && reaches.get(to)!.has(a.id)) continue;
      linkers.get(to)!.push(a.id);
    }
  }

  const column = new Map<string, number>();
  const columnOf = (id: string): number => {
    let c = column.get(id);
    if (c === undefined) {
      c = Math.max(-1, ...linkers.get(id)!.map(columnOf)) + 1;
      column.set(id, c);
    }
    return c;
  };
  const columns: string[][] = [];
  for (const a of apps) (columns[columnOf(a.id)] ??= []).push(a.id);
  return columns;
}
