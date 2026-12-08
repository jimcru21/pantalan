import { useApps } from "@/api/apps";
import { AppsTable } from "@/apps/AppsTable";
import { Alert } from "@/components/panel";
import { Page } from "@/shell/Page";

/**
 * The Apps list: every App with its domain, branch and the status of its
 * latest Deployment, refreshed every 5 s. New Apps start from a Project.
 */
export function AppsPage() {
  const { data, error } = useApps();

  return (
    <Page title="Apps">
      {error && !data && (
        <div className="rounded-lg border bg-card shadow-xs">
          <Alert>{error.message}</Alert>
        </div>
      )}
      {data && <AppsTable apps={data} empty="No Apps yet." />}
    </Page>
  );
}
