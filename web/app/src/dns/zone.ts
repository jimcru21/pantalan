function matchesZone(hostname: string, zone: string) {
  return hostname === zone || hostname.endsWith(`.${zone}`);
}

export function subdomainOf(hostname: string, zone: string) {
  const h = hostname.trim().toLowerCase();
  const name = zone.toLowerCase();
  if (matchesZone(h, name)) {
    return h === name ? "@" : hostname.trimEnd().slice(0, -zone.length - 1);
  }
}

export function matchingZone(zones: { name: string }[], hostname: string) {
  const h = hostname.trim().toLowerCase();
  let longest = "";
  for (const { name } of zones) {
    if (name.length > longest.length && matchesZone(h, name.toLowerCase())) longest = name;
  }
  return longest;
}

/** The most specific matching Zone, lowercased for DNS comparisons. */
export function zoneOf(zones: { name: string }[], hostname: string) {
  return matchingZone(zones, hostname).toLowerCase();
}
