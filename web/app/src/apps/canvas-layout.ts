/**
 * The Project canvas's rows: the Apps' IDs, top row first, each row in
 * creation order. An App with no incoming Link is in the top row; any other
 * sits one row below the lowest App that links to it. apps come in creation
 * order. A Link that closes a cycle is set aside for the rows, so the Apps in
 * the cycle keep creation order, top to bottom.
 */
export function rowsOf(apps: { id: string; links: string[] }[]): string[][] {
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
  // The Links that count for the rows: all but those back to an App created
  // no later that reaches this one, which close a cycle.
  const linkers = new Map<string, string[]>(apps.map((a) => [a.id, []]));
  for (const a of apps) {
    for (const to of a.links) {
      if (!linksOf.has(to)) continue;
      if (order.get(to)! <= order.get(a.id)! && reaches.get(to)!.has(a.id)) continue;
      linkers.get(to)!.push(a.id);
    }
  }

  const row = new Map<string, number>();
  const rowOf = (id: string): number => {
    let r = row.get(id);
    if (r === undefined) {
      r = Math.max(-1, ...linkers.get(id)!.map(rowOf)) + 1;
      row.set(id, r);
    }
    return r;
  };
  const rows: string[][] = [];
  for (const a of apps) (rows[rowOf(a.id)] ??= []).push(a.id);
  return rows;
}
