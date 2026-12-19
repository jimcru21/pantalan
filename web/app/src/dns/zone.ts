/**
 * The name of the zone hostname is in, of zones: the longest that is a
 * suffix of it, as Pantalan picks it; "" when none is.
 */
export function zoneOf(zones: { name: string }[], hostname: string) {
  const h = hostname.trim().toLowerCase();
  return zones
    .map((z) => z.name.toLowerCase())
    .filter((name) => h === name || h.endsWith(`.${name}`))
    .reduce((longest, name) => (name.length > longest.length ? name : longest), "");
}
