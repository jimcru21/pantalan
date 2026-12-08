# How Dokploy and Railway model a Project

Date: 2026-12-08
Question: GitHub issue jimcru21/pantalan#94, "How Dokploy and Railway model a Project".
Sources pinned: Dokploy source at commit [`5c7ae73`](https://github.com/Dokploy/dokploy/tree/5c7ae73db3158d4d5b352751fecf0f820994d138) (branch `canary`, 2026-12-08); Dokploy docs and Railway docs as served on 2026-12-08.

## Answer in brief

Both products make the Project the container that every service must belong to, and since 2025 (Dokploy) or earlier (Railway) both put an Environment layer between the Project and its services, each project getting a default `production` environment. They differ on what membership means. In Railway a project (more exactly, one environment of a project) is a network boundary: its services share a private WireGuard network and reach each other as `<service>.railway.internal`, while services in other projects cannot reach them. Railway's shared variables are scoped per project environment and are referenced explicitly (`${{shared.KEY}}`, `${{Service.KEY}}`). In Dokploy a project is an organisational and access-control grouping, not a network: by default every service on a server joins one overlay network, `dokploy-network`, and can reach every other service on that server by name, whatever its project. Dokploy's project and environment variables are also used only through explicit references (`${{project.KEY}}`, `${{environment.KEY}}`); the code does not inject them on its own, although one docs page says they are inherited. Domains belong to a service in both products, not to the project. When a project still has services, Railway deletes everything with it, while Dokploy's dashboard refuses to delete it (the API does not check). Dokploy can move a service to an environment in another project. Railway's docs describe no way to do that. Dokploy has had Projects since its first commit, so it never had projectless services to migrate. The closest analogue is its 2025 Environments migration: it created a `production` environment for every existing project, pointed every service at it, then dropped the services' `projectId` column.

## Dokploy

### What a Project contains and what members share

**Containment (code).** A `project` row has `projectId`, `name`, `description`, `createdAt`, `organizationId`, an encrypted `env` text blob and `assignedTo` ([project.ts schema](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/project.ts#L11-L26)). Services do not point at the project directly. They point at an `environment` (`environmentId`, `name`, `description`, `env`, `projectId` with `ON DELETE cascade`, `isDefault`), and an environment has many applications, compose stacks and databases (libsql, mariadb, mongo, mysql, postgres, redis) ([environment.ts schema](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/environment.ts#L16-L33)). So the hierarchy is Organization → Project → Environment → Service.

**Containment (docs).** The docs describe the same four levels and call a project "a logical grouping of related services" and "the primary unit for access control" ([Multi-Tenancy](https://docs.dokploy.com/docs/core/multi-tenancy)).

**Private network / reach by name (code).** At deploy time an application's Swarm networks are `dokploy-network` (unless the service is set to detach from it) plus any user-created overlay networks attached to it ([resolveServiceNetworks](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/services/network.ts#L363-L388)). The project and environment play no part in that choice. User-created networks belong to an organization and optionally a server, not to a project ([network.ts schema](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/network.ts#L18-L47)). The compose builder warns when "another app on dokploy-network also has a service called" the same name, because "calls to … can reach the wrong app" ([compose builder](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/utils/builders/compose.ts#L89-L103)).

**Private network (docs).** "By default every service Dokploy deploys joins a shared overlay network called `dokploy-network` … every service on a server can reach every other one by name". You get isolation by creating networks and detaching a service from `dokploy-network` ([Networks](https://docs.dokploy.com/docs/core/networks)). *Docs conflict:* the Multi-Tenancy page says "Services in different environments are completely isolated from each other" ([Multi-Tenancy](https://docs.dokploy.com/docs/core/multi-tenancy)). That is not true of the network: the code above puts services of every project and environment on the same `dokploy-network`.

**Shared variables (code).** Projects and environments each keep a dotenv-style `env` blob. `prepareEnvironmentVariables(serviceEnv, projectEnv, environmentEnv)` parses all three, but it returns only the **service's** variables, after replacing the references `${{project.KEY}}`, `${{environment.KEY}}` and `${{KEY}}` (self) inside them. An unknown reference throws ([utils.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/utils/docker/utils.ts#L472-L535)). So a project variable reaches a service only when the service names it, and the namespaces are separate, so an environment value does not override a project value.

**Shared variables (docs).** The Environment Variables page matches the code: define the key at project level, then write `DATABASE_URL=${{project.DATABASE_URL}}` in each service ([Variables](https://docs.dokploy.com/docs/core/variables)). *Docs conflict:* the Multi-Tenancy page says project variables "are inherited by all services within" and that "Environment-level variables take precedence over project-level variables" ([Multi-Tenancy](https://docs.dokploy.com/docs/core/multi-tenancy)). The code shows neither automatic inheritance nor that precedence.

**Domains.** A `domain` row belongs to an `applicationId` or a `composeId` (or a preview deployment), each with `ON DELETE cascade`. It has no project or environment column ([domain.ts schema](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/domain.ts#L31-L50)). The docs list Domains among the things "each service gets its own" ([Multi-Tenancy](https://docs.dokploy.com/docs/core/multi-tenancy)). On project import, "A domain already used on the target instance is imported disabled" ([Export and Import](https://docs.dokploy.com/docs/core/project-export-import)).

**Other project-level things.** Member access is granted per project and per environment ([Multi-Tenancy](https://docs.dokploy.com/docs/core/multi-tenancy); migration [0109](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/drizzle/0109_remarkable_sauron.sql) adds `member.accessedEnvironments`). A project can be exported to an encrypted file and imported into another instance. The import "always creates a new project", and the file does not carry resources "shared across projects: servers, registries, Git providers and S3 destinations" ([Export and Import](https://docs.dokploy.com/docs/core/project-export-import)). The server a service runs on is chosen per service, not per project (implied by the import picking a Server for the services, same page).

### Create, rename, delete, move

- **Create.** `project.create` inserts the project and then always calls `createProductionEnvironment`, so every new project starts with one environment named `production` with `isDefault: true` ([services/project.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/services/project.ts#L20-L51); [services/environment.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/services/environment.ts#L396-L416); [router](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/project.ts#L88-L131)). Docs: "Go to the Dashboard. Click Create Project. Enter a name and optional description" ([Multi-Tenancy](https://docs.dokploy.com/docs/core/multi-tenancy)).
- **Rename.** `project.update` takes optional `name`, `description`, `env` ([schema](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/project.ts#L70-L75); [router](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/project.ts#L766-L813)). The same dialog is used for create and update ("Add a"/"Update" project) ([handle-project.tsx](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/projects/handle-project.tsx#L170-L178)). Service Docker names (`appName`) are separate columns on each service, so a project rename does not rename containers. *(Inference from the schema; no rename side effects found in `updateProjectById`.)*
- **Delete with services still present.**
  - *UI:* the delete dialog checks every environment for applications, compose, libsql, mariadb, mongo, mysql, postgres and redis. If any exist it shows "You have active services, please delete them first" and disables the Delete button ([show.tsx empty check](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/projects/show.tsx#L290-L302); [delete dialog](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/projects/show.tsx#L425-L490)).
  - *API:* `project.remove` checks the organization, permission and sensitive-action verification and then calls `deleteProject` ([router](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/project.ts#L738-L765)). That function is a single `DELETE FROM project` ([services/project.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/services/project.ts#L211-L219)). Nothing in that path checks for services or removes Docker services. The database cascade (project → environment → service rows, then domains) removes the rows. *Could not confirm* what happens to the running Swarm services when the API is called directly. The code path above does not stop them.
  - *Environments:* the default environment cannot be deleted ("You cannot delete the default environment") ([router](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/environment.ts#L168-L213); [service](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/services/environment.ts#L284-L290)).
- **Move a service to another Project.** Yes. Each service router has a `move` mutation taking `targetEnvironmentId` that just updates the service's `environmentId` ([application.move](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/application.ts#L1154-L1189); [compose.move](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/compose.ts#L804-L830); [postgres.move](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/postgres.ts#L491-L521); also mongo, mysql, mariadb, redis, libsql). The environment page has a bulk "Move Services" dialog: "Select the target project and environment". With no other project it says "No other projects available. Create a new project first to move services." ([environment page](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/routes/dashboard/project/%24projectId/environment/%24environmentId/index.tsx#L969-L1091)). Separately, "Transfer a Service" moves a service to another **server** ([docs](https://docs.dokploy.com/docs/core/transfer-service)).
- **Duplicate.** `project.duplicate` copies an environment's selected services into a new project or, with `duplicateInSameProject`, into the same project ([router](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/project.ts#L814-L840)).

### Services that existed before Projects

- **Projects were there from the start.** The first migration in the initial commit ("feat: initial commit", 2024-04-29) creates the `project` table, and `application`, `postgres`, `mysql`, `mariadb`, `mongo` and `redis` each get a `projectId text NOT NULL` with an `ON DELETE cascade` foreign key ([0000 at initial commit](https://github.com/Dokploy/dokploy/blob/be56ba046cb3b2b8676d5f8020cf56844d601730/drizzle/0000_reflective_puck.sql); same file today: [project table](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/drizzle/0000_reflective_puck.sql#L168-L174), [application FK](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/drizzle/0000_reflective_puck.sql#L369-L369)). So there was never a projectless service and no default-project backfill. *(No migration among 0000–0212 inserts a default project; checked by grepping every `apps/dokploy/drizzle/*.sql` for `project`.)*
- **Closest analogue: Environments (v0.25.0, Sept 2025).** PR [#2499](https://github.com/Dokploy/dokploy/pull/2499) ("environment/folder/group features on projects", merged 2025-09-05) added migration [`0107_loud_kang.sql`](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/drizzle/0107_loud_kang.sql) (commit [11b0e21](https://github.com/Dokploy/dokploy/commit/11b0e21728f04ce3a3127a13fdf6432fe9af46b9)). In order, the migration:
  1. creates `environment` with `projectId … ON DELETE cascade`;
  2. inserts one `'production'` / `'Production environment'` row for every existing project that lacks one;
  3. adds a nullable `environmentId` to all seven service tables and sets it to the project's `production` environment;
  4. drops the old `projectId` foreign keys, sets `environmentId NOT NULL` with `ON DELETE cascade`, and drops the services' `projectId` columns.
  [0108](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/drizzle/0108_lazy_next_avengers.sql) then adds `environment.env`. The [v0.25.0 release notes](https://github.com/Dokploy/dokploy/releases/tag/v0.25.0) say: "within each project, you can define multiple environments. By default, a production environment will be pre-configured."
- **Later fix-up.** [`0132_clean_layla_miller.sql`](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/drizzle/0132_clean_layla_miller.sql) (commit [99aa34f](https://github.com/Dokploy/dokploy/commit/99aa34f27e39937b71995c6f45f6a330128e065d), Dec 2025) added `environment.isDefault` and ran `UPDATE … SET "isDefault" = true WHERE "name" = 'production'`, which marks the migrated environments as undeletable defaults. Creating a new environment called `production` is rejected ([router](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/environment.ts#L53-L57)).

### Dashboard navigation

- **Sidebar (code).** The sidebar is a fixed list: Home, Projects, Overview, Monitoring, Schedules, Sandboxes, Traefik File System, Docker, Requests, plus settings entries (Web Server, Profile, Sessions, Remote Servers, Deployments, Users, Audit Logs, …) ([side.tsx](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/layouts/side.tsx#L170-L236)). It does not list individual projects. An organization switcher sits at the top ([Multi-Tenancy](https://docs.dokploy.com/docs/core/multi-tenancy)).
- **Projects page.** Project cards show a service count and a menu (export, delete, …), with "Create Project" and "Import project" ([show.tsx](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/projects/show.tsx#L425-L490); [handle-project.tsx](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/projects/handle-project.tsx#L170-L178)). Clicking a card goes to `/dashboard/project/$projectId/environment/$environmentId` for the default environment, or the first one the user can access ([show.tsx](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/projects/show.tsx#L318-L335)). There is no project page separate from the environment page.
- **Project (environment) page.** The header shows the project name, an environment selector, an environment-variables button and a "Project Environment" button (project-level variables). It lists the environment's services with live status, bulk actions (including Move) and a **Create Service** dropdown: Application, Database, Compose, Template, AI Assistant, Import ([environment page](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/routes/dashboard/project/%24projectId/environment/%24environmentId/index.tsx#L763-L830)). With no services it shows "No services added yet. Click on Create Service." ([line](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/routes/dashboard/project/%24projectId/environment/%24environmentId/index.tsx#L1344-L1344)). Docs: "Inside a project you see every service with its live status" ([Interface Overview](https://docs.dokploy.com/docs/core/interface-overview)).
- **Cross-project view.** The sidebar's Overview page lists every service, backup, domain and deployment in the organization, filterable by project ([Overview](https://docs.dokploy.com/docs/core/services-overview)).

## Railway

Railway is closed source. Everything below comes from its official docs. Nothing could be checked against code.

### What a Project contains and what members share

- **Containment.** "Projects are containers for environments and services in Railway" ([Projects](https://docs.railway.com/projects)). "A project represents a capsule for composing infrastructure … an application stack, a service group, or even a collection of service groups" ([The Basics](https://docs.railway.com/platform/the-basics)). "All projects in Railway are created with a `production` environment by default", and "All changes made to a service are scoped to a single environment" ([Environments](https://docs.railway.com/environments)). Members, visibility, transfer and the activity feed are project-level ([Projects](https://docs.railway.com/projects)).
- **Private network / reach by name.** "Services within a project are automatically joined to a private network scoped to that project" ([The Basics](https://docs.railway.com/platform/the-basics)). More exactly, the network is per environment of a project. "Private networks are isolated at the project and environment level: Services in **different projects** cannot communicate … Services in **different environments** … cannot communicate … Each environment has its own isolated network namespace" ([How it works](https://docs.railway.com/networking/private-networking/how-it-works)). A service is reachable at `<service-name>.railway.internal` ([Private networking](https://docs.railway.com/networking/private-networking)), and is exposed as `RAILWAY_PRIVATE_DOMAIN` ([Variables reference](https://docs.railway.com/variables/reference)).
- **Shared / referenced variables.** Shared variables "reduce duplication of variables across multiple services within the same project". They are defined under Project Settings → Shared Variables per **environment** and used as `${{shared.KEY}}`. Adding one to a service "creates a Reference Variable in the service" ([Variables](https://docs.railway.com/variables)). A service can reference another service's variable with `${{SERVICE_NAME.VAR}}` ([Variables](https://docs.railway.com/variables); [Reference](https://docs.railway.com/variables/reference)). Service variables "are not shared across the project by default" ([The Basics](https://docs.railway.com/platform/the-basics)). "Shared variables are also defined per environment" ([Isolate staging and production](https://docs.railway.com/guides/isolate-staging-production)). Railway injects `RAILWAY_PROJECT_NAME`, `RAILWAY_PROJECT_ID`, `RAILWAY_ENVIRONMENT_NAME`, `RAILWAY_SERVICE_NAME` and others into every deployment ([Reference](https://docs.railway.com/variables/reference)).
- **Domains.** Domains are configured on a service (Settings → Networking → Public Networking: "Generate Domain" or "+ Custom Domain") ([Working with domains](https://docs.railway.com/networking/domains/working-with-domains)). There is "One Railway-provided domain per service" and "Multiple custom domains can be added per service" ([CLI domain](https://docs.railway.com/cli/domain)). Because service changes are per environment, domains are per service per environment. PR environments get domains only if the base environment's services use Railway-provided domains ([Environments](https://docs.railway.com/environments)). No project-level domain is documented.

### Create, rename, delete, move

- **Create.** Dashboard → **New Project** → GitHub repo, Empty project, Docker image or template ([Quick start](https://docs.railway.com/quick-start)). CLI: `railway init` ([llms index](https://docs.railway.com/llms.txt)). In the new (beta) dashboard, **New** is a single command box for a repo, image, database or template ([Express Release](https://docs.railway.com/platform/express-release)).
- **Rename.** "A project's name and description can be changed from the General tab within a project's settings" ([Projects](https://docs.railway.com/projects)).
- **Delete.** "Deleting a project will delete all services, environments, and deployments associated with the project" (Danger tab) ([Projects](https://docs.railway.com/projects)). CLI `railway delete`: "All services, deployments, and data within the project will be deleted", and the action "is permanent" ([CLI delete](https://docs.railway.com/cli/delete)). A non-empty project is not blocked. Individual services are deleted from the same Danger area ([Services](https://docs.railway.com/services); [The Basics](https://docs.railway.com/platform/the-basics)).
- **Move a service to another project.** *Not documented.* Searching the full docs corpus ([llms-full.txt](https://docs.railway.com/llms-full.txt)) found no move-service-between-projects feature. What is documented: moving a whole **project** between workspaces or users ("Transfer Project") ([Projects](https://docs.railway.com/projects)), syncing services between **environments** of one project ([Environments](https://docs.railway.com/environments)), and duplicating a service ([Variables](https://docs.railway.com/variables), "Sealed variables are not copied when duplicating a service").

### Services that existed before Projects

Not applicable as far as the docs show: every service is created inside a project ([Services](https://docs.railway.com/services): "clicking the `New` button … of your project canvas"). Railway's docs do not describe the history of its data model. Two related historical notes: "As of January 2024, forked environments have been deprecated in favor of Isolated Environments with the ability to Sync", with old forks kept ([Environments](https://docs.railway.com/environments)). Environments created after October 16, 2025 resolve private DNS to IPv4 and IPv6, while "Legacy environments" resolve to IPv6 only, so old environments kept their old behaviour rather than being migrated ([How it works](https://docs.railway.com/networking/private-networking/how-it-works)).

### Dashboard navigation

- **Dashboard.** "Your main entrypoint to Railway where all your projects are shown in the order they were last opened" ([The Basics](https://docs.railway.com/platform/the-basics)).
- **Project page.** The **project canvas**: "the default view for a project. Within it, a user can manage services and environments or select a service to view its configuration". Project settings are under a Settings button at the top right ([Projects](https://docs.railway.com/projects)). The environment is switched from a drop-down in the top navigation ([Environments](https://docs.railway.com/environments)).
- **New service.** "Create a service by clicking the `New` button in the top right corner of your project canvas, or by typing new service from the command palette" ([Services](https://docs.railway.com/services)).
- **Sidebar (new dashboard, beta).** "The main navigation has been moved to a sidebar on the left side … **New**, **Dashboard**, **Agents** and **Projects**, **Templates**, **Usage**, **People** and **Settings**. In a project, the sidebar changes to show that project's pages, such as **Agents**, **Architecture**, **Observability**, **Automations**, **Sandboxes** and **Settings**." You can hover a project in the sidebar to start an agent in it ([Express Release](https://docs.railway.com/platform/express-release)). The classic dashboard's navigation is not described in the docs beyond the dashboard and canvas pages above.

## Comparison

| Aspect | Dokploy (code at 5c7ae73) | Railway (docs) |
|---|---|---|
| Hierarchy | Organization → Project → Environment → Service | Workspace → Project → Environment → Service |
| Default environment | `production`, `isDefault`, cannot be deleted | `production` created by default |
| Network boundary | None at project level; all services on a server share `dokploy-network` unless detached; custom networks per org/server | Per project environment; other projects and environments cannot reach it |
| Reach by name | Docker service name on `dokploy-network` (server-wide); name clashes across apps are warned about | `<service>.railway.internal` within the project environment |
| Project-wide variables | Project `env` + environment `env`, used only by reference `${{project.K}}` / `${{environment.K}}` | Shared variables per environment, `${{shared.K}}`; cross-service `${{Svc.K}}` |
| Cross-service variable reference | Not supported (only project/environment/self namespaces) | Supported |
| Domains | Per service (application/compose); none at project level | Per service (per environment); none at project level |
| Delete non-empty project | UI blocks; API deletes rows by cascade, no Docker cleanup in path | Deletes all services, environments, deployments |
| Move service to another project | Yes (`move` → target environment, any project) | Not documented |
| Pre-existing services migration | None needed (projects from day one); 2025 Environments migration backfilled `production` | Not documented |
| Sidebar | Fixed sections; "Projects" is one entry | New: global items + project pages when inside a project |
| "New service" entry | "Create Service" dropdown on the project/environment page | "New" button on the project canvas / command palette |

## Implications for Pantalan (facts the decision needs)

Pantalan terms: Project, App (= Dokploy application / Railway service), Node, Admin, Deployment, Dashboard.

- In both products every App-equivalent must belong to a Project (through an Environment). Neither has projectless services today.
- Whether a Project is a network boundary is a real choice point. Railway makes it one (per environment). Dokploy does not: by default all services on a Docker server share one network and can reach each other by name, and isolation is opt-in through user-created networks.
- Both products keep project-level variables as a separate store that an App opts into with an explicit reference syntax. Neither copies them into every App's environment. Dokploy's code resolves `${{project.KEY}}` and throws on an unknown key at deploy time.
- Domains attach to the App in both products, never to the Project.
- On deleting a non-empty Project the products differ: Railway cascades, while Dokploy's dashboard requires the services to be deleted first.
- Dokploy supports moving an App between Projects as a simple reassignment of its parent row (environment). Railway documents moving only whole projects (between workspaces).
- Dokploy's one structural migration (adding Environments) created a default child named `production` for every existing parent, re-pointed all services at it, and later flagged it `isDefault` and undeletable. It is the closest precedent for putting existing Apps into a default Project.
- Both dashboards treat the Project page as the service list, with "new service" started from inside it. Dokploy's project page is really the default environment's page. Neither lists Apps outside a Project except Dokploy's organization-wide Overview page.
- In Dokploy the Node is chosen per service, not per project: a project can span servers, and network reachability is per server.

## Could not confirm

- Dokploy: what happens to running Docker Swarm services when `project.remove` is called through the API on a non-empty project. The code path deletes only database rows, and no cleanup hook was found.
- Dokploy: whether the stale docs claims (automatic inheritance of project variables; "completely isolated" environments) match some older release. The current code contradicts both.
- Railway: whether a service can be moved between projects (not in the docs; the API was not checked).
- Railway: whether renaming a service changes its `*.railway.internal` name (not stated in the pages read).
- Railway: the history of Railway's data model (whether Projects predate everything, any default-project migration). The docs do not cover it.
- Railway: the classic (non-beta) dashboard's sidebar contents. Only the new dashboard's sidebar is documented.

## Sources

Dokploy docs
- https://docs.dokploy.com/docs/core/multi-tenancy
- https://docs.dokploy.com/docs/core/variables
- https://docs.dokploy.com/docs/core/networks
- https://docs.dokploy.com/docs/core/interface-overview
- https://docs.dokploy.com/docs/core/services-overview
- https://docs.dokploy.com/docs/core/project-export-import
- https://docs.dokploy.com/docs/core/transfer-service

Dokploy source (commit 5c7ae73db3158d4d5b352751fecf0f820994d138)
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/project.ts#L11-L26
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/environment.ts#L16-L33
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/domain.ts#L31-L50
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/network.ts#L18-L47
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/services/project.ts#L20-L51
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/services/project.ts#L211-L219
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/services/environment.ts#L396-L416
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/services/environment.ts#L284-L290
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/project.ts#L88-L131
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/project.ts#L738-L765
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/project.ts#L766-L813
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/project.ts#L814-L840
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/environment.ts#L168-L213
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/application.ts#L1154-L1189
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/compose.ts#L804-L830
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/postgres.ts#L491-L521
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/utils/docker/utils.ts#L472-L535
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/services/network.ts#L363-L388
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/utils/builders/compose.ts#L89-L103
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/layouts/side.tsx#L170-L236
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/projects/show.tsx#L290-L302
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/projects/show.tsx#L425-L490
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/projects/show.tsx#L318-L335
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/projects/handle-project.tsx#L170-L178
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/routes/dashboard/project/%24projectId/environment/%24environmentId/index.tsx#L763-L830
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/routes/dashboard/project/%24projectId/environment/%24environmentId/index.tsx#L969-L1091
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/drizzle/0000_reflective_puck.sql#L168-L174
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/drizzle/0107_loud_kang.sql
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/drizzle/0108_lazy_next_avengers.sql
- https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/drizzle/0132_clean_layla_miller.sql

Dokploy history
- https://github.com/Dokploy/dokploy/blob/be56ba046cb3b2b8676d5f8020cf56844d601730/drizzle/0000_reflective_puck.sql
- https://github.com/Dokploy/dokploy/commit/11b0e21728f04ce3a3127a13fdf6432fe9af46b9
- https://github.com/Dokploy/dokploy/commit/99aa34f27e39937b71995c6f45f6a330128e065d
- https://github.com/Dokploy/dokploy/pull/2499
- https://github.com/Dokploy/dokploy/releases/tag/v0.25.0

Railway docs
- https://docs.railway.com/projects
- https://docs.railway.com/platform/the-basics
- https://docs.railway.com/services
- https://docs.railway.com/environments
- https://docs.railway.com/variables
- https://docs.railway.com/variables/reference
- https://docs.railway.com/guides/isolate-staging-production
- https://docs.railway.com/networking/private-networking
- https://docs.railway.com/networking/private-networking/how-it-works
- https://docs.railway.com/networking/domains/working-with-domains
- https://docs.railway.com/cli/domain
- https://docs.railway.com/cli/delete
- https://docs.railway.com/quick-start
- https://docs.railway.com/platform/express-release
- https://docs.railway.com/llms-full.txt
