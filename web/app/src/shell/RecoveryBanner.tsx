import { TriangleAlert } from "lucide-react";
import { Link } from "react-router";
import { useRecovery } from "@/api/recovery";
import { buttonClass } from "@/components/form";

export function RecoveryBanner() {
  const { data } = useRecovery();
  if (!data?.recovery_mode) return null;
  const state = data.checklist?.state;
  return (
    <aside
      aria-label="Recovery Mode"
      className="mx-(--page-gutter) flex flex-wrap items-center justify-between gap-2 rounded-md border bg-warn-soft px-4 py-2 text-warn"
    >
      <p className="m-0 flex items-start gap-2 text-meta">
        <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden />
        <span>
          <strong>Recovery Mode.</strong>{" "}
          {state?.complete
            ? "Restart Pantalan to resume normal operation."
            : state?.partially_complete
              ? "Partial completion saved. Unresolved resources are still blocked."
              : "Automatic changes are suspended. Review the restored installation."}
        </span>
      </p>
      <Link to="/recovery" className={buttonClass.small}>
        Open recovery checklist
      </Link>
    </aside>
  );
}
