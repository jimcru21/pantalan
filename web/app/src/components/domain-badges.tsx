import {
  CertificateFailed,
  CertificateIssued,
  CertificatePending,
  DNSRecordConflict,
  DNSRecordFailed,
  DNSRecordManaged,
  type Certificate,
  type DNSRecordStatus,
} from "@/api/generated/domain";
import { Spinner } from "@/components/spinner";
import { idle, pillClass, spinning } from "@/components/status-pill";
import { formatUTCDate } from "@/lib/format";
import { cn } from "@/lib/utils";

/**
 * How a Domain's Certificate stands; nothing when it gets none. One from
 * Let's Encrypt staging is marked: browsers don't trust it.
 */
export function CertificateBadge({
  certificate,
  staging,
}: {
  certificate: Certificate;
  staging: boolean;
}) {
  // The plain status badge, as every other state on the board.
  const badge = cn(pillClass, "shrink-0");
  switch (certificate.status) {
    case CertificatePending:
      return (
        <span className={cn(badge, spinning, "text-progress")}>
          <Spinner className="size-3" />
          Getting Certificate…
        </span>
      );
    case CertificateIssued:
      return (
        <span className={cn(badge, staging ? "text-warn" : "text-ok")}>
          HTTPS{certificate.expires_at && ` until ${formatUTCDate(certificate.expires_at)}`}
          {staging && ", untrusted by browsers"}
        </span>
      );
    case CertificateFailed:
      return <span className={cn(badge, "text-destructive")}>Certificate failed</span>;
    default:
      return null;
  }
}

/** Who keeps a Domain's DNS record, as a plain status badge. */
export function DNSRecordBadge({ status }: { status: DNSRecordStatus }) {
  const badge = cn(pillClass, "shrink-0");
  switch (status) {
    case DNSRecordManaged:
      return (
        <span className={cn(badge, "text-ok")} title="Pantalan keeps its A record in Cloudflare">
          DNS kept
        </span>
      );
    case DNSRecordFailed:
      return <span className={cn(badge, "text-destructive")}>DNS failed</span>;
    case DNSRecordConflict:
      return <span className={cn(badge, "text-warn")}>DNS conflict</span>;
    default:
      return (
        <span className={cn(badge, idle)} title="You set its DNS record by hand">
          DNS set by hand
        </span>
      );
  }
}
