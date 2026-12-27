// The App's settings as form values, and the groups of fields that edit
// them: put together in the App form, and one per panel in the App's
// Settings tab.
import { ChevronRight } from "lucide-react";
import { useRef, useState, type ComponentProps, type ReactNode } from "react";
import { Link } from "react-router";
import { ApiError } from "@/api/client";
import { BuildDockerfile, BuildImage, BuildRailpack, type App } from "@/api/generated/domain";
import type { AppSettings } from "@/api/generated/httpapi";
import { githubRepoOf, useGitHubConnections } from "@/api/github";
import { useProjects } from "@/api/projects";
import { GitHubSource } from "@/apps/GitHubSource";
import { Field, focusFieldOf, focusRing, inputClass, type FieldControl } from "@/components/form";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { cn } from "@/lib/utils";

/**
 * The settings each group of the form edits, by their API names. The
 * Source's switch sets build_type too: to image, or back to a git build.
 */
export const groupFields = {
  general: ["project_id", "name"],
  source: ["repo_url", "branch", "image", "registry_username", "registry_password"],
  build: ["build_type", "dockerfile_path", "docker_context", "build_stage"],
  port: ["port"],
  "health-check": ["http_health_path", "http_health_timeout_seconds", "http_health_grace_seconds"],
  // Not on the App form: edited only in the Settings tab's Limits panel.
  limits: ["cpu_limit", "memory_limit_mb"],
} as const;
export type Values = Record<(typeof groupFields)[keyof typeof groupFields][number], string>;
type Errors = Partial<Record<keyof Values, string>>;

/** A new App's starting values: branch main, a Dockerfile build, no Project yet. */
export const newApp: Values = {
  project_id: "",
  name: "",
  repo_url: "",
  branch: "main",
  build_type: BuildDockerfile,
  image: "",
  registry_username: "",
  registry_password: "",
  port: "",
  dockerfile_path: "",
  docker_context: "",
  build_stage: "",
  http_health_path: "",
  http_health_timeout_seconds: "",
  http_health_grace_seconds: "",
  cpu_limit: "",
  memory_limit_mb: "",
};

/** An App's settings as the form's starting values. */
export function valuesOf(app: App): Values {
  return {
    project_id: app.project_id,
    name: app.name,
    repo_url: app.repo_url,
    branch: app.branch,
    build_type: app.build_type,
    image: app.image,
    registry_username: app.registry_username,
    // Write-only: the API never returns it, and a blank one keeps the saved one.
    registry_password: "",
    port: app.port ? String(app.port) : "",
    dockerfile_path: app.dockerfile_path,
    docker_context: app.docker_context,
    build_stage: app.build_stage,
    http_health_path: app.http_health_path ?? "",
    http_health_timeout_seconds: secondsDraft(
      app.http_health_timeout_seconds,
      defaultHealthTimeout,
    ),
    http_health_grace_seconds: secondsDraft(app.http_health_grace_seconds, defaultHealthGrace),
    cpu_limit: app.cpu_limit === null ? "" : String(app.cpu_limit),
    memory_limit_mb: app.memory_limit_mb === null ? "" : String(app.memory_limit_mb),
  };
}

/**
 * The App's saved settings with one group's values over them, every other
 * setting as saved: what saving that group alone sends. The Source changes
 * the build type only when it switches to or from an Image.
 */
export function settingsWith(
  app: App,
  group: keyof typeof groupFields,
  values: Values,
): AppSettings {
  const saved = valuesOf(app);
  const next = { ...saved, ...Object.fromEntries(groupFields[group].map((f) => [f, values[f]])) };
  if (group === "source" && (values.build_type === BuildImage || saved.build_type === BuildImage))
    next.build_type = values.build_type;
  return group === "health-check"
    ? { ...settingsOf(next), ...healthSettingsOf(next) }
    : settingsOf(next);
}

/** What each group's fields take: the values, a change to some of them, and errors by field. */
export type GroupProps = {
  values: Values;
  onChange: (change: Partial<Values>) => void;
  errors: Errors;
};

// A Field's control: a text input bound to one setting.
const text =
  ({ values, onChange }: GroupProps, name: keyof Values, extra: ComponentProps<"input"> = {}) =>
  (c: FieldControl) => (
    <input
      {...c}
      {...extra}
      name={name}
      className={inputClass}
      autoCapitalize="none"
      spellCheck={false}
      value={values[name]}
      onChange={(e) => onChange({ [name]: e.target.value })}
    />
  );

/** General: the App's Name. */
export function NameField(p: GroupProps) {
  return (
    <Field label="Name" error={p.errors.name}>
      {text(p, "name", { autoComplete: "off" })}
    </Field>
  );
}

/** General: the App's Project, to move it. */
export function ProjectField({ values, onChange, errors }: GroupProps) {
  const projects = useProjects();
  return (
    <Field
      label="Project"
      error={errors.project_id}
      hint="Changing Projects switches private access. The App Node, Volumes, and Domains stay as they are."
    >
      {(c) => (
        <select
          {...c}
          name="project_id"
          className={`${inputClass} h-10`}
          value={values.project_id}
          onChange={(e) => onChange({ project_id: e.target.value })}
        >
          {(
            projects.data ?? [
              {
                id: values.project_id,
                name: projects.error ? "Couldn't read the Projects" : "Reading the Projects…",
              },
            ]
          ).map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </select>
      )}
    </Field>
  );
}

/**
 * Source: GitHub, a git URL or a Docker image, from `initial`, the
 * settings it started from. Switching to the Docker image tab sets the
 * image build type; leaving it goes back to the git build type before.
 */
export function SourceFields(p: GroupProps & { initial: Values }) {
  const { values, onChange, errors: byField, initial } = p;
  const connections = useGitHubConnections();
  const [tab, setTab] = useState<string>();
  const [connection, setConnection] = useState<string>();
  // A new App starts on GitHub when there is a Connection; a saved one,
  // when a Connection covers its repo's owner, or on Docker image when
  // it has an Image. Until the Connections load, no git tab is open.
  const owner = githubRepoOf(initial.repo_url)?.split("/")[0]?.toLowerCase();
  const covering = connections.data?.find((c) =>
    initial.repo_url ? c.account_name.toLowerCase() === owner : true,
  );
  const source =
    tab ??
    (initial.build_type === BuildImage
      ? "image"
      : connections.isPending
        ? ""
        : covering
          ? "github"
          : "url");
  const connectionId = connection ?? covering?.id ?? connections.data?.[0]?.id ?? "";

  const gitBuild = useRef(initial.build_type === BuildImage ? BuildDockerfile : initial.build_type);
  function pickSource(next: string) {
    setTab(next);
    if (values.build_type !== BuildImage) gitBuild.current = values.build_type;
    onChange({ build_type: next === "image" ? BuildImage : gitBuild.current });
  }

  return (
    <Tabs value={source} onValueChange={(next) => next && pickSource(next)} className="gap-3">
      <TabsList
        aria-label="Source"
        className="max-w-full flex-wrap gap-y-1 group-data-horizontal/tabs:h-auto [&>[role=tab]]:h-7"
      >
        <TabsTrigger value="github">GitHub</TabsTrigger>
        <TabsTrigger value="url">Git URL</TabsTrigger>
        <TabsTrigger value="image">Docker image</TabsTrigger>
      </TabsList>
      <TabsContent value="github" className="grid gap-4.5">
        <GitHubSource
          connections={connections.data ?? []}
          connectionId={connectionId}
          onConnection={setConnection}
          repoURL={values.repo_url}
          branch={values.branch}
          errors={byField}
          onChange={onChange}
          onPasteURL={() => pickSource("url")}
        />
      </TabsContent>
      <TabsContent value="url" className="grid gap-4.5">
        <Field
          label="Repository"
          error={byField.repo_url}
          hint={
            <>
              The git URL to clone, e.g. https://github.com/you/app.git. Private GitHub repos need a{" "}
              <Link to="/github-connections">GitHub Connection</Link>.
            </>
          }
        >
          {text(p, "repo_url", { inputMode: "url", autoComplete: "off" })}
        </Field>
        <div className="grid gap-4.5 sm:grid-cols-2">
          <Field label="Branch" error={byField.branch} hint="Pushes to it deploy the App.">
            {text(p, "branch")}
          </Field>
        </div>
      </TabsContent>
      <TabsContent value="image" className="grid gap-4.5">
        <Field
          label="Image"
          error={byField.image}
          hint="The image to pull, e.g. nginx:1.27 or ghcr.io/you/app:latest. Include the registry unless it is on Docker Hub."
        >
          {text(p, "image", { autoComplete: "off" })}
        </Field>
        <div className="grid gap-4.5 sm:grid-cols-2">
          <Field
            label="Username"
            error={byField.registry_username}
            hint="For a private image: the registry login. Leave empty to pull anonymously."
          >
            {text(p, "registry_username", { autoComplete: "off" })}
          </Field>
          <Field
            label="Password"
            error={byField.registry_password}
            hint={
              initial.registry_username
                ? "Never shown again. Leave it empty to keep the saved one."
                : "A password or access token. Never shown again."
            }
          >
            {text(p, "registry_password", { type: "password", autoComplete: "new-password" })}
          </Field>
        </div>
      </TabsContent>
    </Tabs>
  );
}

/** Build: the build type, for a git Source. */
export function BuildTypeField({ values, onChange, errors }: GroupProps) {
  return (
    <div className="grid gap-4.5 sm:grid-cols-2">
      <Field
        label="Build type"
        error={errors.build_type}
        hint={
          values.build_type === BuildRailpack ? (
            "Builds from the repository root. The build sees the App's env vars, as build secrets."
          ) : (
            <>
              The build sees the App's env vars as build secrets. Read one with{" "}
              <code>RUN --mount=type=secret,id=NAME,env=NAME</code>, after{" "}
              <code>ARG PANTALAN_ENV_HASH</code> so a changed value rebuilds that step.
            </>
          )
        }
      >
        {(c) => (
          <select
            {...c}
            name="build_type"
            // A native select sizes its line box differently: match the inputs' height.
            className={`${inputClass} h-10`}
            value={values.build_type}
            onChange={(e) => onChange({ build_type: e.target.value })}
          >
            <option value={BuildDockerfile}>Dockerfile</option>
            <option value={BuildRailpack}>Railpack</option>
          </select>
        )}
      </Field>
    </div>
  );
}

/** Build: a Dockerfile build's path, context and stage; nothing for another build type. */
export function DockerfileFields(p: GroupProps) {
  if (p.values.build_type !== BuildDockerfile) return null;
  return (
    <div className="grid gap-4.5 sm:grid-cols-3">
      <Field
        label="Dockerfile path"
        error={p.errors.dockerfile_path}
        hint="In the repository. Empty: Dockerfile."
      >
        {text(p, "dockerfile_path", { placeholder: "Dockerfile" })}
      </Field>
      <Field
        label="Docker context"
        error={p.errors.docker_context}
        hint="Empty: the Dockerfile's folder. . is the repository root."
      >
        {text(p, "docker_context")}
      </Field>
      <Field label="Build stage" error={p.errors.build_stage} hint="Empty: the last stage.">
        {text(p, "build_stage")}
      </Field>
    </div>
  );
}

/** Port: the port the App listens on, empty to detect it. */
export function PortField(p: GroupProps) {
  return (
    <div className="grid gap-4.5 sm:grid-cols-2">
      <Field
        label="Port"
        error={p.errors.port}
        hint="Leave empty to detect it: the PORT env var, else the image's one exposed port, else 3000."
      >
        {text(p, "port", { inputMode: "numeric", placeholder: "Detect automatically" })}
      </Field>
    </div>
  );
}

const defaultHealthTimeout = 60;
const defaultHealthGrace = 0;

const healthTimings = [
  {
    name: "http_health_timeout_seconds",
    label: "Timeout (seconds)",
    min: 1,
    max: 600,
    defaultValue: defaultHealthTimeout,
    hint: "1–600 seconds to keep checking after the grace period.",
  },
  {
    name: "http_health_grace_seconds",
    label: "Startup grace period (seconds)",
    min: 0,
    max: 300,
    defaultValue: defaultHealthGrace,
    hint: "0–300 seconds of grace. Checks start right away and can succeed during grace.",
  },
] as const;

function secondsDraft(value: number | undefined, defaultValue: number) {
  return value === undefined || value === defaultValue ? "" : String(value);
}

export function healthSettingsOf(values: Values) {
  return {
    http_health_path: values.http_health_path,
    http_health_timeout_seconds: Number(values.http_health_timeout_seconds || defaultHealthTimeout),
    http_health_grace_seconds: Number(values.http_health_grace_seconds || defaultHealthGrace),
  };
}

export function healthError(values: Values, savedPath: string) {
  const path = values.http_health_path;
  if (
    path &&
    path !== savedPath &&
    (path.length > 1024 ||
      !path.startsWith("/") ||
      path.startsWith("//") ||
      /[^a-zA-Z0-9._~/-]/.test(path))
  ) {
    return new ApiError(
      400,
      "Enter a path up to 1,024 characters starting with one /, using only letters A–Z, digits, or . _ ~ / -. Leave it empty to use the ordinary check.",
      undefined,
      "http_health_path",
    );
  }
  for (const { name, min, max } of healthTimings) {
    const value = values[name];
    if (value && (/[^0-9]/.test(value) || Number(value) < min || Number(value) > max)) {
      return new ApiError(
        400,
        `Enter a whole number from ${min} to ${max}, or leave it empty to use the default.`,
        undefined,
        name,
      );
    }
  }
  return null;
}

export function focusAppField(form: HTMLFormElement | null, error: unknown) {
  if (error instanceof ApiError && error.field) {
    const control = form?.elements.namedItem(error.field);
    if (control instanceof HTMLElement) {
      const disclosure = control.closest("details");
      if (disclosure) disclosure.open = true;
    }
  }
  focusFieldOf(form, error);
}

export function HealthDisclosure({ label, children }: { label: string; children: ReactNode }) {
  return (
    <details className="group">
      <summary
        className={cn(
          focusRing,
          "flex cursor-pointer list-none items-center gap-2 rounded-sm px-4 py-3 font-medium hover:bg-secondary focus-visible:-outline-offset-2 [&::-webkit-details-marker]:hidden",
        )}
      >
        <ChevronRight
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground group-open:rotate-90"
        />
        {label}
      </summary>
      {children}
    </details>
  );
}

export function HealthFields(p: GroupProps & { hasServingDomain: boolean }) {
  const inactive = !p.values.http_health_path && !p.hasServingDomain;
  return (
    <div className="grid gap-4">
      <Field
        label="Readiness path"
        error={p.errors.http_health_path}
        hint="A path such as /ready or / requires an HTTP 2xx response without redirects. Leave it empty to use the ordinary check."
      >
        {text(p, "http_health_path", { placeholder: "No custom path" })}
      </Field>
      {!p.values.http_health_path && (
        <p className="m-0 text-meta text-muted-foreground">
          {inactive
            ? "With no readiness path or serving Domain, the App must stay running for five seconds instead of passing an HTTP check. Timing settings are saved but inactive. Redirects don't count as serving Domains."
            : "A serving Domain enables HTTP checks even when switched off. Redirects don't count as serving Domains."}
        </p>
      )}
      <div className="grid gap-4 sm:grid-cols-2">
        {healthTimings.map(({ name, label, defaultValue, hint }) => (
          <Field key={name} label={label} error={p.errors[name]} hint={hint}>
            {text(p, name, { inputMode: "numeric", placeholder: String(defaultValue) })}
          </Field>
        ))}
      </div>
    </div>
  );
}

// A Limit as the API takes it: absent when empty, for none; NaN when it
// isn't a number, which submit refuses before sending.
function limitOf(value: string): number | undefined {
  if (value.trim() === "") return undefined;
  const n = Number(value);
  return Number.isFinite(n) ? n : NaN;
}

export function portError(value: string) {
  const port = value.trim();
  const number = Number(port);
  if (port && (!/^\d+$/.test(port) || number < 1 || number > 65535))
    return "Enter a whole number from 1 to 65535, or leave Port empty to detect it.";
}

// The values as the API's settings, after validating Port. Empty Port
// means detect it (0); empty Limits mean no limit.
export function settingsOf(values: Values): AppSettings {
  return {
    project_id: values.project_id,
    name: values.name,
    repo_url: values.repo_url,
    branch: values.branch,
    build_type: values.build_type,
    image: values.image,
    registry_username: values.registry_username,
    registry_password: values.registry_password,
    port: Number(values.port.trim()),
    dockerfile_path: values.dockerfile_path,
    docker_context: values.docker_context,
    build_stage: values.build_stage,
    cpu_limit: limitOf(values.cpu_limit),
    memory_limit_mb: limitOf(values.memory_limit_mb),
  };
}
