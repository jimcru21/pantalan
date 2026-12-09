import { useEffect, useRef } from "react";
import { Link, useSearchParams } from "react-router";
import { useConnectGitHub } from "@/api/github";
import { buttonClass } from "@/components/form";
import { Alert } from "@/components/panel";
import { Page } from "@/shell/Page";

/**
 * Where GitHub returns once it has created the App: saves the Connection
 * from GitHub's code and state, then sends the Admin on to GitHub to
 * install the App, which returns to /github-connections.
 */
export function GitHubConnectedPage() {
  const [params] = useSearchParams();
  const connect = useConnectGitHub();
  const started = useRef(false);

  useEffect(() => {
    if (started.current) return; // the code is good once
    started.current = true;
    connect.mutate({ code: params.get("code") ?? "", state: params.get("state") ?? "" });
  }, [connect, params]);

  const conn = connect.data;
  return (
    <Page title="Connect GitHub" up={{ to: "/github-connections", label: "GitHub" }}>
      <div className="grid justify-items-start gap-3 rounded-lg border bg-card p-4 shadow-card">
        {connect.isPending && <p className="m-0 text-muted-foreground">Saving the Connection…</p>}
        {connect.error && (
          <>
            <Alert>Couldn't save the GitHub Connection: {connect.error.message}</Alert>
            <Link to="/github-connections" className="font-medium text-primary hover:underline">
              Back to GitHub Connections
            </Link>
          </>
        )}
        {conn && (
          <>
            <p className="m-0">
              GitHub created the App for <span className="font-semibold">{conn.account_name}</span>.
              Install it on GitHub and choose the repos Pantalan can read.
            </p>
            <a href={conn.repositories_url} className={buttonClass.primary}>
              Install on GitHub
            </a>
          </>
        )}
      </div>
    </Page>
  );
}
