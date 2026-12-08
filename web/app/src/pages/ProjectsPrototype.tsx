// PROTOTYPE (throwaway) for the wayfinder ticket "Projects in the sidebar
// and on the Project page". Three variants on /projects and
// /projects/:projectId, switched with ?variant=A|B|C (bottom bar or ←/→).
// Projects are stubbed in memory: the real Apps (GET /api/v1/apps) sit in
// "Default", plus made-up Projects for density. Buttons don't mutate.
import { Link, Navigate, useParams, useSearchParams } from "react-router";
import { useApps } from "@/api/apps";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { buttonClass } from "@/components/form";
import { Table, Td } from "@/components/panel";
import { PrototypeSwitcher } from "@/components/PrototypeSwitcher";
import { cn } from "@/lib/utils";
import { Page } from "@/shell/Page";

type StubApp = { id: string; name: string; domain: string; branch: string; status?: string };
export type StubProject = { id: string; name: string; apps: StubApp[] };

const fake: StubProject[] = [
  {
    id: "shop",
    name: "Shop",
    apps: [
      { id: "x-web", name: "web", domain: "shop.example.com", branch: "main", status: "live" },
      { id: "x-api", name: "api", domain: "api.shop.example.com", branch: "main", status: "live" },
      {
        id: "x-worker",
        name: "worker",
        domain: "worker.shop.internal",
        branch: "main",
        status: "failed",
      },
      {
        id: "x-admin",
        name: "admin",
        domain: "admin.shop.example.com",
        branch: "release",
        status: "building",
      },
    ],
  },
  {
    id: "blog",
    name: "Blog",
    apps: [
      { id: "x-blog", name: "blog", domain: "blog.example.com", branch: "main", status: "live" },
    ],
  },
  { id: "tools", name: "Internal tools", apps: [] },
];

export function useStubProjects(): StubProject[] {
  const { data } = useApps();
  const real = (data ?? []).map((a) => ({
    id: a.id,
    name: a.name,
    domain: a.domain,
    branch: a.branch,
    status: a.latest_deployment?.status,
  }));
  return [{ id: "default", name: "Default", apps: real }, ...fake];
}

export const variants = [
  { key: "A", name: "Projects list, then a Project page" },
  { key: "B", name: "Projects in the sidebar" },
  { key: "C", name: "One page, Apps grouped by Project" },
];

/** Links keep ?variant= so the choice survives navigation. */
function useV() {
  const [p] = useSearchParams();
  const v = p.get("variant") ?? "A";
  return { v, q: `?variant=${v}` };
}

const newAppTo = (p: StubProject) => `/apps/new?project=${p.id}`;

function summary(apps: StubApp[]) {
  const n = (s: string) => apps.filter((a) => a.status === s).length;
  const parts = [
    n("live") && `${n("live")} live`,
    n("failed") && `${n("failed")} failed`,
    apps.length - n("live") - n("failed") && `${apps.length - n("live") - n("failed")} other`,
  ].filter(Boolean);
  return parts.length ? parts.join(" · ") : "No Apps";
}

function AppsTable({ apps, project }: { apps: StubApp[]; project: StubProject }) {
  return (
    <Table
      label="Apps"
      head={["Name", "Domain", "Branch", "Status"]}
      empty={apps.length === 0 && "No Apps in this Project yet."}
    >
      {apps.map((a) => (
        <tr key={a.id}>
          <Td>
            <Link to={`/apps/${encodeURIComponent(a.id)}`} className="font-semibold">
              {a.name}
            </Link>
            <div className="text-2xs text-muted-foreground">
              {project.name.toLowerCase().replace(/[^a-z0-9]+/g, "-")}/{a.name}
            </div>
          </Td>
          <Td mono>{a.domain}</Td>
          <Td mono>{a.branch}</Td>
          <Td>
            <DeploymentStatus status={a.status} />
          </Td>
        </tr>
      ))}
    </Table>
  );
}

function ProjectActions({ p }: { p: StubProject }) {
  return (
    <>
      <Link to={newAppTo(p)} className={buttonClass.primary}>
        New App
      </Link>
      <button type="button" className={buttonClass.secondary}>
        Rename
      </button>
      <button
        type="button"
        className={cn(buttonClass.secondary, p.apps.length && "opacity-50")}
        title={p.apps.length ? "Move or delete its Apps first" : undefined}
      >
        Delete
      </button>
    </>
  );
}

// ---- A: a Projects table, then a Project page with its Apps -------------
function ListA({ projects, q }: { projects: StubProject[]; q: string }) {
  return (
    <Page
      title="Projects"
      actions={
        <button type="button" className={buttonClass.primary}>
          New Project
        </button>
      }
    >
      <Table label="Projects" head={["Name", "Apps", "Status"]}>
        {projects.map((p) => (
          <tr key={p.id}>
            <Td>
              <Link to={`/projects/${p.id}${q}`} className="font-semibold">
                {p.name}
              </Link>
            </Td>
            <Td>{p.apps.length}</Td>
            <Td muted>{summary(p.apps)}</Td>
          </tr>
        ))}
      </Table>
    </Page>
  );
}
function ProjectA({ p, q }: { p: StubProject; q: string }) {
  return (
    <Page
      title={p.name}
      up={{ to: `/projects${q}`, label: "All Projects" }}
      actions={<ProjectActions p={p} />}
    >
      <AppsTable apps={p.apps} project={p} />
    </Page>
  );
}

// ---- B: the sidebar lists Projects (see Shell); the page shows App cards --
function ProjectB({ p }: { p: StubProject }) {
  return (
    <Page title={p.name} actions={<ProjectActions p={p} />}>
      {p.apps.length === 0 ? (
        <div className="grid place-items-center gap-3 rounded-lg border border-dashed px-4 py-16 text-muted-foreground">
          No Apps in this Project yet.
          <Link to={newAppTo(p)} className={buttonClass.primary}>
            Deploy the first App
          </Link>
        </div>
      ) : (
        <div className="grid grid-cols-[repeat(auto-fill,minmax(16rem,1fr))] gap-3">
          {p.apps.map((a) => (
            <Link
              key={a.id}
              to={`/apps/${encodeURIComponent(a.id)}`}
              className="grid gap-2 rounded-lg border bg-card p-4 text-foreground no-underline shadow-xs hover:border-primary"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="font-semibold">{a.name}</span>
                <DeploymentStatus status={a.status} />
              </div>
              <span className="font-mono text-meta text-muted-foreground">{a.domain}</span>
              <span className="text-2xs text-muted-foreground">branch {a.branch}</span>
            </Link>
          ))}
        </div>
      )}
    </Page>
  );
}

// ---- C: no Project page; every Project is a section of one page ----------
function AllC({ projects, focus }: { projects: StubProject[]; focus?: string }) {
  return (
    <Page
      title="Projects"
      actions={
        <button type="button" className={buttonClass.primary}>
          New Project
        </button>
      }
    >
      {projects.map((p) => (
        <section
          key={p.id}
          id={p.id}
          aria-label={p.name}
          className={cn(
            "rounded-lg border bg-card shadow-xs",
            focus === p.id && "ring-2 ring-primary",
          )}
        >
          <header className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2.5">
            <div className="flex items-baseline gap-2">
              <h2 className="m-0 text-base font-semibold">{p.name}</h2>
              <span className="text-meta text-muted-foreground">{summary(p.apps)}</span>
            </div>
            <div className="flex gap-1.5">
              <Link to={newAppTo(p)} className={buttonClass.small}>
                + App
              </Link>
              <button type="button" className={buttonClass.small}>
                Rename
              </button>
              <button
                type="button"
                className={cn(buttonClass.small, p.apps.length && "opacity-50")}
              >
                Delete
              </button>
            </div>
          </header>
          {p.apps.length === 0 ? (
            <p className="m-0 px-4 py-3 text-meta text-muted-foreground">No Apps yet.</p>
          ) : (
            <ul className="m-0 list-none divide-y p-0">
              {p.apps.map((a) => (
                <li
                  key={a.id}
                  className="grid grid-cols-[10rem_minmax(0,1fr)_6rem_auto] items-center gap-3 px-4 py-2"
                >
                  <Link to={`/apps/${encodeURIComponent(a.id)}`} className="font-semibold">
                    {a.name}
                  </Link>
                  <span className="truncate font-mono text-meta">{a.domain}</span>
                  <span className="font-mono text-meta text-muted-foreground">{a.branch}</span>
                  <DeploymentStatus status={a.status} />
                </li>
              ))}
            </ul>
          )}
        </section>
      ))}
    </Page>
  );
}

export function ProjectsPrototype() {
  const projects = useStubProjects();
  const { projectId } = useParams();
  const { v, q } = useV();
  const p = projects.find((x) => x.id === projectId);
  let body;
  if (v === "C") body = <AllC projects={projects} focus={projectId} />;
  else if (v === "B")
    body = p ? <ProjectB p={p} /> : <Navigate to={`/projects/${projects[0]!.id}${q}`} replace />;
  else body = p ? <ProjectA p={p} q={q} /> : <ListA projects={projects} q={q} />;
  return (
    <>
      {body}
      <PrototypeSwitcher variants={variants} />
    </>
  );
}
