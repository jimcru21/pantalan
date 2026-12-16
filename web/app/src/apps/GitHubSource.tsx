import { Link } from "react-router";
import type { GitHubConnection } from "@/api/generated/httpapi";
import { githubRepoOf, useGitHubBranches, useGitHubRepositories } from "@/api/github";
import { buttonClass, Field, FormAlert, inputClass } from "@/components/form";
import { Pick } from "@/components/pick";

const linkClass = "font-medium text-primary hover:underline";

/**
 * The App form's GitHub tab: one of the Connections, a repo it reads and
 * one of that repo's branches, each searchable. Picking a repo sets the
 * App's repo_url and starts its branch on the repo's default; the App
 * keeps only those two. A saved repo the Connection no longer reads stays
 * as it is.
 */
export function GitHubSource({
  connections,
  connectionId,
  onConnection,
  repoURL,
  branch,
  errors,
  onChange,
  onPasteURL,
}: {
  connections: GitHubConnection[];
  connectionId: string;
  onConnection: (id: string) => void;
  repoURL: string;
  branch: string;
  errors: { repo_url?: string; branch?: string };
  onChange: (source: { repo_url?: string; branch: string }) => void;
  onPasteURL: () => void;
}) {
  const repos = useGitHubRepositories(connectionId);
  const fullName = githubRepoOf(repoURL);
  const repo = repos.data?.find((r) => r.full_name.toLowerCase() === fullName?.toLowerCase());
  const branches = useGitHubBranches(connectionId, repo?.full_name);
  const connection = connections.find((c) => c.id === connectionId);

  if (!connection) {
    return (
      <p className="m-0 text-meta text-muted-foreground">
        No GitHub Connection yet.{" "}
        <Link to="/github-connections" className={linkClass}>
          Connect GitHub
        </Link>
      </p>
    );
  }
  const failed = repos.error ?? branches.error;
  return (
    <>
      <Field label="Connection">
        {(c) => (
          <select
            {...c}
            className={`${inputClass} h-10`}
            value={connectionId}
            onChange={(e) => onConnection(e.target.value)}
          >
            {connections.map((conn) => (
              <option key={conn.id} value={conn.id}>
                {conn.account_name}
              </option>
            ))}
          </select>
        )}
      </Field>
      {failed && (
        <FormAlert className="flex flex-wrap items-center gap-2.5">
          {failed.message}
          <button type="button" className={buttonClass.small} onClick={onPasteURL}>
            Paste a URL instead
          </button>
        </FormAlert>
      )}
      <Field
        label="Repository"
        error={errors.repo_url}
        hint={repos.data && fullName && !repo ? "Not readable by this Connection" : undefined}
      >
        {(c) => (
          <Pick
            control={c}
            name="repo_url"
            listLabel="Repositories"
            value={repo?.full_name ?? fullName ?? ""}
            options={repos.data?.map((r) => r.full_name) ?? []}
            onPick={(name) => {
              const picked = repos.data?.find((r) => r.full_name === name);
              if (picked) onChange({ repo_url: picked.url, branch: picked.default_branch });
            }}
          />
        )}
      </Field>
      <p className="-mt-2 m-0 flex flex-wrap gap-x-4 text-meta">
        {fullName && (
          <a href={repoURL} target="_blank" rel="noreferrer" className={linkClass}>
            View Repository
          </a>
        )}
        <a
          href={connection.repositories_url}
          target="_blank"
          rel="noreferrer"
          className={linkClass}
        >
          Repo not listed? Choose repositories on GitHub
        </a>
      </p>
      <Field label="Branch" error={errors.branch} hint="Pushes to it deploy the App.">
        {(c) => (
          <Pick
            control={c}
            name="branch"
            listLabel="Branches"
            value={branch}
            options={branches.data?.map((b) => b.name) ?? []}
            onPick={(name) => onChange({ branch: name })}
          />
        )}
      </Field>
    </>
  );
}
