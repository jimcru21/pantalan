import { useState } from "react";
import { deleteAppURL, useGitHubConnections } from "@/api/github";
import type { GitHubConnection } from "@/api/generated/httpapi";
import { ConnectGitHubButton } from "@/github/ConnectGitHubButton";
import { RemoveConnectionButton } from "@/github/RemoveConnectionButton";
import { SendPushesButton } from "@/github/SendPushesButton";
import { Alert, Table, Td } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { formatUTCDate } from "@/lib/format";
import { Page } from "@/shell/Page";

const link = "font-medium text-primary hover:underline";

/** The GitHub Connections: one row each, with Connect GitHub. */
export function GitHubConnectionsPage() {
  const { data, error } = useGitHubConnections();
  const [removed, setRemoved] = useState<GitHubConnection>();

  return (
    <Page title="GitHub" actions={<ConnectGitHubButton />}>
      {removed && (
        <p
          role="status"
          className="m-0 rounded-sm border bg-card px-3 py-2.5 text-meta shadow-card"
        >
          Removed the GitHub Connection for {removed.account_name}. Its App is still on GitHub:{" "}
          <a href={deleteAppURL(removed)} target="_blank" rel="noreferrer" className={link}>
            Delete the App on GitHub
          </a>
        </p>
      )}
      {!data && !error && <Loading />}
      {error && !data && (
        <div className="rounded-md border bg-card shadow-card">
          <Alert>{error.message}</Alert>
        </div>
      )}
      {data && (
        <Table
          label="GitHub Connections"
          head={["Account", "Type", "Status", "GitHub", "Created", ""]}
          empty={data.length === 0 && "No GitHub Connections yet."}
        >
          {data.map((conn) => (
            <tr key={conn.id}>
              <Td>
                <span className="font-semibold">{conn.account_name}</span>
              </Td>
              <Td>{conn.account_type}</Td>
              <Td muted={conn.installation_id === 0}>
                {conn.installation_id === 0 ? "Not installed" : "Installed"}
              </Td>
              <Td>
                <span className="flex gap-4">
                  <a href={conn.app_url} target="_blank" rel="noreferrer" className={link}>
                    App on GitHub
                  </a>
                  <a href={conn.repositories_url} target="_blank" rel="noreferrer" className={link}>
                    Choose repositories on GitHub
                  </a>
                </span>
              </Td>
              <Td>{formatUTCDate(conn.created_at)}</Td>
              <Td>
                <span className="flex items-start gap-2">
                  <SendPushesButton conn={conn} />
                  <RemoveConnectionButton conn={conn} onRemoved={setRemoved} />
                </span>
              </Td>
            </tr>
          ))}
        </Table>
      )}
    </Page>
  );
}
