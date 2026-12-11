import { formatLocalDateTime, formatUTCDateTime, formatWhen } from "@/lib/format";

/**
 * A time as how long ago (or until) it is, "5m ago", which reads at a
 * glance; hovering gives the local and UTC date and time.
 */
export function Time({ at }: { at: string }) {
  return (
    <time
      dateTime={at}
      title={`${formatLocalDateTime(at)} local, ${formatUTCDateTime(at)} UTC`}
      className="whitespace-nowrap"
    >
      {formatWhen(at)}
    </time>
  );
}
