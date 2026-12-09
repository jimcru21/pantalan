import { useId, useRef, useState } from "react";
import { Link } from "react-router";
import type { GitHubConnection } from "@/api/generated/httpapi";
import { githubRepoOf, useGitHubBranches, useGitHubRepositories } from "@/api/github";
import { buttonClass, Field, FormAlert, inputClass, type FieldControl } from "@/components/form";
import { cn } from "@/lib/utils";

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
            value={branch}
            options={branches.data?.map((b) => b.name) ?? []}
            onPick={(name) => onChange({ branch: name })}
          />
        )}
      </Field>
    </>
  );
}

/**
 * A searchable, pick-only combobox: typing filters the options, an exact
 * match or a chosen option picks it, and leaving it shows the picked value
 * again. The list is drawn inside the form, not as a native <datalist>,
 * whose popup the browser misplaces over a modal <dialog> and can't style.
 */
function Pick({
  control,
  name,
  value,
  options,
  onPick,
}: {
  control: FieldControl;
  name: string;
  value: string;
  options: string[];
  onPick: (option: string) => void;
}) {
  const listId = useId();
  const list = useRef<HTMLUListElement>(null);
  const [query, setQuery] = useState(value);
  const [shown, setShown] = useState(value);
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(-1);
  if (value !== shown) {
    // A new pick (or a new repo's default branch) replaces what was typed.
    setShown(value);
    setQuery(value);
  }
  // Untouched, it offers every option; typed into, the ones containing it.
  const typed = query === value ? "" : query.trim().toLowerCase();
  const matches = options.filter((o) => o.toLowerCase().includes(typed));

  const choose = (o: string) => {
    setQuery(o);
    setOpen(false);
    onPick(o);
  };
  const move = (by: number) => {
    const next = matches.length ? (active + by + matches.length) % matches.length : -1;
    setOpen(true);
    setActive(next);
    list.current?.children[next]?.scrollIntoView?.({ block: "nearest" });
  };

  return (
    <div className="relative">
      <input
        {...control}
        name={name}
        role="combobox"
        aria-autocomplete="list"
        aria-expanded={open}
        aria-controls={listId}
        aria-activedescendant={open && active >= 0 ? `${listId}-${active}` : undefined}
        className={inputClass}
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
        value={query}
        onFocus={() => setOpen(true)}
        onClick={() => setOpen(true)}
        onChange={(e) => {
          setQuery(e.target.value);
          setOpen(true);
          setActive(-1);
          const hit = options.find((o) => o.toLowerCase() === e.target.value.trim().toLowerCase());
          if (hit !== undefined) onPick(hit);
        }}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown") move(1);
          else if (e.key === "ArrowUp") move(-1);
          else if (e.key === "Enter" && open && matches[active] !== undefined)
            choose(matches[active]);
          else if (e.key === "Escape" && open) setOpen(false);
          else return;
          // Keeps Enter from submitting the form and Escape from closing the dialog.
          e.preventDefault();
        }}
        onBlur={() => {
          setOpen(false);
          setActive(-1);
          setQuery(value);
        }}
      />
      <ul
        ref={list}
        id={listId}
        role="listbox"
        aria-label={name === "branch" ? "Branches" : "Repositories"}
        hidden={!open || options.length === 0}
        className="absolute inset-x-0 top-full z-10 mt-1 max-h-64 overflow-y-auto rounded-sm border bg-popover p-1 text-popover-foreground shadow-dialog"
      >
        {matches.map((o, i) => (
          <li
            key={o}
            id={`${listId}-${i}`}
            role="option"
            aria-selected={o === value}
            // Keeps focus in the input, so its blur doesn't close the list first.
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => choose(o)}
            onMouseMove={() => setActive(i)}
            className={cn(
              "cursor-pointer truncate rounded-sm px-2.5 py-1.5",
              i === active && "bg-accent text-accent-foreground",
              o === value && "font-semibold",
            )}
          >
            {o}
          </li>
        ))}
        {matches.length === 0 && (
          <li className="px-2.5 py-1.5 text-meta text-muted-foreground">
            No match for “{query.trim()}”
          </li>
        )}
      </ul>
    </div>
  );
}
