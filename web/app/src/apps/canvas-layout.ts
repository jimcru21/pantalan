/**
 * The Project canvas's rows: the Apps' IDs, top row first, each row in
 * creation order. An App with no incoming Link is in the top row; any other
 * sits one row below the lowest App that links to it. apps come in creation
 * order. A Link that closes a cycle is set aside for the rows, so the Apps in
 * the cycle keep creation order, top to bottom.
 */
export function rowsOf(apps: { id: string; links: string[] }[]): string[][] {
  const linksOf = new Map(apps.map((a) => [a.id, a.links]));
  // The Links that count for the rows: a depth-first walk in creation order
  // drops each Link back to an App still being walked.
  const linkers = new Map<string, string[]>(apps.map((a) => [a.id, []]));
  const walking = new Set<string>();
  const walked = new Set<string>();
  const walk = (id: string) => {
    walking.add(id);
    for (const to of linksOf.get(id) ?? []) {
      if (!linksOf.has(to) || walking.has(to)) continue;
      linkers.get(to)!.push(id);
      if (!walked.has(to)) walk(to);
    }
    walking.delete(id);
    walked.add(id);
  };
  for (const a of apps) if (!walked.has(a.id)) walk(a.id);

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
