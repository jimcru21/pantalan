// Display formats for the API's raw values (bytes, ratios, seconds, RFC
// 3339 times), in the browser's locale through Intl.

import { BuildImage, type Deployment } from "@/api/generated/domain";

const percent = new Intl.NumberFormat(undefined, { style: "percent", maximumFractionDigits: 0 });
const percentTenths = new Intl.NumberFormat(undefined, {
  style: "percent",
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});
const oneDecimal = new Intl.NumberFormat(undefined, {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});
const twoDecimals = new Intl.NumberFormat(undefined, {
  minimumFractionDigits: 2,
  maximumFractionDigits: 2,
});
const integer = new Intl.NumberFormat(undefined, { maximumFractionDigits: 0 });

/** What a hidden secret shows in its place: fixed length, so it says nothing about the value's. */
export const secretMask = "••••••••";

/**
 * A commit or an image digest as its first 7 characters, after any
 * "sha256:": "sha256:9f86d08…" is "9f86d08".
 */
export function formatRevision(revision: string): string {
  return revision.replace(/^sha256:/, "").slice(0, 7);
}

/** What a Deployment resolved, by the Source it ran: an Image's digest or a commit. */
export function revisionLabel(d: Deployment): "Digest" | "Commit" {
  return d.build_type === BuildImage ? "Digest" : "Commit";
}

/** A ratio as a whole percentage: 0.3 is "30%". */
export function formatPercent(ratio: number): string {
  return percent.format(ratio);
}

/** A ratio as a percentage with one decimal: 0.125 is "12.5%". */
export function formatPercentTenths(ratio: number): string {
  return percentTenths.format(ratio);
}

/** A load average: "0.42". */
export function formatLoad(load: number): string {
  return twoDecimals.format(load);
}

/** A count: "1,024". */
export function formatCount(n: number): string {
  return integer.format(n);
}

// Binary units, largest first. Intl has no unit for these (its "gigabyte"
// is decimal), so the number is Intl's and the unit is ours.
const byteUnits: [string, number][] = [
  ["TiB", 2 ** 40],
  ["GiB", 2 ** 30],
  ["MiB", 2 ** 20],
  ["KiB", 2 ** 10],
];

function unitFor(bytes: number): [string, number] {
  return byteUnits.find(([, size]) => bytes >= size) ?? ["B", 1];
}

/** Bytes in their own binary unit with one decimal: "25.0 GiB", "512 B". */
export function formatBytes(bytes: number): string {
  const [name, size] = unitFor(bytes);
  if (size === 1) return `${integer.format(bytes)} B`;
  return `${oneDecimal.format(bytes / size)} ${name}`;
}

/** Part and whole in the whole's unit: "6.0 of 8.0 GiB". */
export function formatBytesOf(part: number, whole: number): string {
  const [name, size] = unitFor(whole);
  return `${oneDecimal.format(part / size)} of ${oneDecimal.format(whole / size)} ${name}`;
}

const duration = new Intl.DurationFormat(undefined, { style: "narrow", minutesDisplay: "always" });

/** Days, hours and minutes, leaving out zero units: "12d 4h 17m", "3m". */
export function formatUptime(seconds: number): string {
  const minutes = Math.floor(seconds / 60);
  return duration.format({
    days: Math.floor(minutes / (24 * 60)),
    hours: Math.floor(minutes / 60) % 24,
    minutes: minutes % 60,
  });
}

const utcTime = new Intl.DateTimeFormat(undefined, {
  timeZone: "UTC",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});
const localTime = new Intl.DateTimeFormat(undefined, {
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});
const utcDate = new Intl.DateTimeFormat(undefined, { timeZone: "UTC", dateStyle: "medium" });

/** An RFC 3339 time as the UTC time of day: "10:15:30". */
export function formatUTCTime(rfc3339: string): string {
  return utcTime.format(new Date(rfc3339));
}

/** An RFC 3339 time as the browser's local time of day: "11:15:30". */
export function formatLocalTime(rfc3339: string): string {
  return localTime.format(new Date(rfc3339));
}

/** An RFC 3339 time as its UTC date: "Oct 20, 2026". */
export function formatUTCDate(rfc3339: string): string {
  return utcDate.format(new Date(rfc3339));
}

const utcDateTime = new Intl.DateTimeFormat(undefined, {
  timeZone: "UTC",
  dateStyle: "medium",
  timeStyle: "medium",
  hourCycle: "h23",
});

/** An RFC 3339 time as its UTC date and time: "Oct 20, 2026, 10:15:30". */
export function formatUTCDateTime(rfc3339: string): string {
  return utcDateTime.format(new Date(rfc3339));
}

/** An RFC 3339 time as the browser's local date and time: "Oct 20, 2026, 11:15:30". */
export function formatLocalDateTime(rfc3339: string): string {
  return localDateTime.format(new Date(rfc3339));
}

const localDateTime = new Intl.DateTimeFormat(undefined, {
  dateStyle: "medium",
  timeStyle: "medium",
  hourCycle: "h23",
});

const relative = new Intl.RelativeTimeFormat(undefined, { style: "narrow" });

/** How long until an RFC 3339 time, like formatAge: "in 5m"; a past time is formatAge's. */
export function formatWhen(rfc3339: string, now = Date.now()): string {
  const s = Math.floor((Date.parse(rfc3339) - now) / 1000);
  if (s <= 0) return formatAge(rfc3339, now);
  if (s < 60) return relative.format(s, "second");
  if (s < 3600) return relative.format(Math.floor(s / 60), "minute");
  if (s < 86400) return relative.format(Math.floor(s / 3600), "hour");
  return relative.format(Math.floor(s / 86400), "day");
}

/** How long ago an RFC 3339 time was, in its largest whole unit: "2h ago", "5m ago". */
export function formatAge(rfc3339: string, now = Date.now()): string {
  const s = Math.max(0, Math.floor((now - Date.parse(rfc3339)) / 1000));
  if (s < 60) return relative.format(-s, "second");
  if (s < 3600) return relative.format(-Math.floor(s / 60), "minute");
  if (s < 86400) return relative.format(-Math.floor(s / 3600), "hour");
  return relative.format(-Math.floor(s / 86400), "day");
}

const shortDuration = new Intl.DurationFormat(undefined, { style: "narrow" });

/** When a Deployment started (left queued), or when it was queued if it hasn't or never did. */
export function startedAt(d: { created_at: string; started_at?: string }): string {
  return d.started_at || d.created_at;
}

/**
 * How long a finished Deployment took, from startedAt. Undefined until it
 * finishes.
 */
export function formatTook(d: { created_at: string; started_at?: string; finished_at?: string }) {
  if (!d.finished_at) return undefined;
  return formatDuration((Date.parse(d.finished_at) - Date.parse(startedAt(d))) / 1000);
}

/** A short span in minutes and seconds, leaving out zero units: "1m 30s", "4s". */
export function formatDuration(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  return (
    shortDuration.format({
      hours: Math.floor(s / 3600),
      minutes: Math.floor(s / 60) % 60,
      seconds: s % 60,
    }) || "0s"
  );
}
