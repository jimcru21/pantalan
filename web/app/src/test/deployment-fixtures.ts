// A stubbed server for one App's Deployments: deploy, list, read one, and
// a hand on each Deployment's status so a test can move it along.
import type { Deployment, DeploymentStatus, Project } from "@/api/generated/domain";
import type { App, ContainerStats } from "@/api/generated/httpapi";
import { anApp, aProject, appWithDeployments } from "./fixtures";
import { json, type Api } from "./network";

export type DeploymentsServer = {
  /** The handlers: GET the App, its Project and its usage, GET/POST its Deployments, GET, redeploy and cancel one Deployment. */
  api: Api;
  /** The App's Deployments, oldest first (the order they were deployed). */
  deployments: Deployment[];
  /** Moves a Deployment on, as the Deployer would. */
  set(id: string, fields: Partial<Deployment> & { status: DeploymentStatus }): void;
  /**
   * Holds the answer to the next deploy until the returned function is
   * called (the Deployment is recorded at once, as the server does).
   */
  holdNextDeploy(): () => void;
};

/**
 * The Deployments of `app`, starting with `existing` (oldest first). A
 * deploy records a queued Deployment `dep-<n>` of the ref asked for, or
 * the App's branch.
 */
export function deploymentsServer(
  app: App = anApp(),
  existing: Deployment[] = [],
): DeploymentsServer {
  const deployments = [...existing];
  const base = `/api/v1/apps/${app.id}`;
  const held: Promise<void>[] = [];
  let deploys = 0;
  const api: Api = {
    [`GET ${base}`]: () => {
      const current = appWithDeployments(app, [...deployments].reverse());
      const newest = current.deployment_summary?.recent[0];
      current.state = current.deployment_summary?.live
        ? app.state === "stopped"
          ? "stopped"
          : "running"
        : !newest || newest.status === "cancelled"
          ? "not_deployed"
          : newest.status === "failed"
            ? "failed"
            : "deploying";
      return json<App>(current);
    },
    [`GET /api/v1/projects/${app.project_id}`]: () =>
      json<Project>(aProject({ id: app.project_id })),
    [`GET ${base}/deployments`]: () => json<Deployment[]>([...deployments].reverse()),
    [`GET ${base}/stats`]: () =>
      json<ContainerStats>({ memory_used: 100 * 2 ** 20, memory_limit: 256 * 2 ** 20 }),
    [`POST ${base}/deployments`]: async (req) => {
      const text = await req.clone().text();
      const ref = (text && (JSON.parse(text) as { ref?: string }).ref) || app.branch;
      return deploy(ref);
    },
  };
  for (const dep of existing) addRead(dep.id);

  async function deploy(ref: string, rollbackOf?: string) {
    deploys++;
    const dep: Deployment = {
      id: `dep-${deploys}`,
      app_id: app.id,
      ref,
      commit: "",
      image: "",
      status: "queued",
      build_type: app.build_type,
      created_at: new Date(Date.UTC(2026, 10, 9, 12, 0, deploys)).toISOString(),
      rollback_of: rollbackOf,
    };
    deployments.push(dep);
    addRead(dep.id);
    await held.shift();
    return json<Deployment>(dep, { status: 202 });
  }

  // Reading a Deployment, redeploying its commit (refused, as the server
  // does, when it never resolved one) and cancelling it (refused past
  // building).
  function addRead(id: string) {
    const find = () => deployments.find((d) => d.id === id);
    api[`GET ${base}/deployments/${id}`] = () => {
      const dep = find();
      return dep ? json<Deployment>(dep) : json({ error: "not found" }, { status: 404 });
    };
    api[`POST ${base}/deployments/${id}/redeploy`] = () => {
      const dep = find();
      if (!dep) return json({ error: "not found" }, { status: 404 });
      if (!dep.commit)
        return json(
          {
            error: `conflict: Deployment ${id} never resolved a commit, so there is no commit to redeploy`,
          },
          { status: 409 },
        );
      return deploy(dep.commit);
    };
    api[`POST ${base}/deployments/${id}/rollback`] = () => {
      const dep = find();
      if (!dep?.rollback_available)
        return json({ error: "Not an eligible rollback target" }, { status: 409 });
      return deploy(dep.commit, dep.id);
    };
    api[`POST ${base}/deployments/${id}/cancel`] = () => {
      const i = deployments.findIndex((d) => d.id === id);
      const dep = deployments[i];
      if (!dep) return json({ error: "not found" }, { status: 404 });
      if (dep.status !== "queued" && dep.status !== "building")
        return json(
          { error: `conflict: the Deployment is already ${dep.status}` },
          { status: 409 },
        );
      const cancelled: Deployment = {
        ...dep,
        status: "cancelled",
        finished_at: "2026-11-09T12:05:00Z",
      };
      deployments[i] = cancelled;
      return json<Deployment>(cancelled);
    };
  }

  return {
    api,
    deployments,
    set(id, fields) {
      const i = deployments.findIndex((d) => d.id === id);
      const dep = deployments[i];
      if (!dep) throw new Error(`no Deployment ${id}`);
      deployments[i] = { ...dep, ...fields };
    },
    holdNextDeploy() {
      let release = () => {};
      held.push(new Promise<void>((resolve) => (release = resolve)));
      return release;
    },
  };
}

/** What a Deployment's page gets for an ID the App has no Deployment by: the API's 404. */
export function unknownDeploymentApi(appId: string, id: string): Api {
  return {
    [`GET /api/v1/apps/${appId}/deployments/${id}`]: () =>
      json({ error: `deployment ${id} of app ${appId}: not found` }, { status: 404 }),
  };
}
