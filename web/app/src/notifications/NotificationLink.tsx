import { Link } from "react-router";
import {
  NotificationBackupFailed,
  NotificationCertificateFailed,
  NotificationDashboardCertificateFailed,
  NotificationNodeStatusWorse,
  NotificationOutOfMemory,
  type Notification,
} from "@/api/generated/domain";

/** The link to the page of what failed: its Database, its App, or the Overview. */
export function NotificationLink({ notification: n }: { notification: Notification }) {
  let to = `/apps/${encodeURIComponent(n.subject.id)}`;
  let name = n.subject.name;
  switch (n.kind) {
    case NotificationBackupFailed:
    case NotificationOutOfMemory:
      to = `/databases/${encodeURIComponent(n.subject.id)}`;
      break;
    case NotificationCertificateFailed:
      to = `/apps/${encodeURIComponent(n.subject.app_id ?? "")}`;
      break;
    case NotificationDashboardCertificateFailed:
    case NotificationNodeStatusWorse:
      to = "/";
      name = "Overview";
  }
  return (
    <Link to={to} className="font-medium">
      Open {name}
    </Link>
  );
}
