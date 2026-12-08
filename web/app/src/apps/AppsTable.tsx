import { Link } from "react-router";
import type { AppListItem } from "@/api/generated/httpapi";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { Table, Td } from "@/components/panel";

/** Apps with their domain, branch and the status of their latest Deployment. */
export function AppsTable({ apps, empty }: { apps: AppListItem[]; empty: string }) {
  return (
    <Table
      label="Apps"
      head={["Name", "Domain", "Branch", "Status"]}
      empty={apps.length === 0 && empty}
    >
      {apps.map((app) => (
        <tr key={app.id}>
          <Td>
            <Link to={`/apps/${encodeURIComponent(app.id)}`} className="font-semibold">
              {app.name}
            </Link>
          </Td>
          <Td mono>{app.domain}</Td>
          <Td mono>{app.branch}</Td>
          <Td>
            <DeploymentStatus status={app.latest_deployment?.status} />
          </Td>
        </tr>
      ))}
    </Table>
  );
}
