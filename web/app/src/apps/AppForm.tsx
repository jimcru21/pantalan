import { useRef, useState, type ComponentProps, type FormEvent, type ReactNode } from "react";
import { Link } from "react-router";
import { BuildDockerfile, BuildImage, BuildRailpack, type App } from "@/api/generated/domain";
import type { AppSettings } from "@/api/generated/httpapi";
import { githubRepoOf, useGitHubConnections } from "@/api/github";
import { useProjects } from "@/api/projects";
import { GitHubSource } from "@/apps/GitHubSource";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
  type FieldControl,
} from "@/components/form";
import { Spinner } from "@/components/spinner";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";

/**
 * The settings each group of the form edits, by their API names. The
 * Source's switch sets build_type too: to image, or back to a git build.
 */
export const groupFields = {
  general: ["project_id", "name"],
  source: ["repo_url", "branch", "image", "registry_username", "registry_password"],
  build: ["build_type", "dockerfile_path", "docker_context", "build_stage"],
  port: ["port"],
} as const;
/** The settings the form edits. */
const fields = Object.values(groupFields).flat();
/** The Limits, kept in the values but edited only in the Settings tab's Limits panel. */
export const limitFields = ["cpu_limit", "memory_limit_mb"] as const;
export type Values = Record<(typeof fields)[number] | (typeof limitFields)[number], string>;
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
  group: keyof typeof groupFields | "limits",
  values: Values,
): AppSettings {
  const saved = valuesOf(app);
  const owned = group === "limits" ? limitFields : groupFields[group];
  const next = { ...saved, ...Object.fromEntries(owned.map((f) => [f, values[f]])) };
  if (group === "source" && (values.build_type === BuildImage || saved.build_type === BuildImage))
    next.build_type = values.build_type;
  return settingsOf(next);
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
      hint="Moving the App, or renaming it, moves its live container to the new network or name at once."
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
      <TabsList aria-label="Source">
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
              <Link to="/github-connections" className="font-medium text-primary hover:underline">
                GitHub Connection
              </Link>
              .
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
          values.build_type === BuildRailpack
            ? "Builds from the repository root. The build sees the App's env vars, as build secrets."
            : undefined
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

/**
 * The create and edit form for an App's settings: its groups put together.
 * `onSubmit` sends them; when it fails, `error` is shown beside the field
 * it names (or above the form) and every value typed stays. `movable` adds
 * a Project dropdown, to move the App; otherwise the page's Project is the
 * App's. `bare` drops the form's own card, for a dialog that is one;
 * `onCancel`, when given, makes Cancel a button calling it instead of a
 * link to `cancelTo`. An edit sends the App's Limits back unchanged.
 */
export function AppForm({
  initial,
  submitLabel,
  cancelTo = "",
  onCancel,
  bare = false,
  note,
  movable = false,
  onSubmit,
  error,
  pending,
}: {
  initial: Values;
  submitLabel: string;
  cancelTo?: string;
  onCancel?: () => void;
  bare?: boolean;
  note?: ReactNode;
  movable?: boolean;
  onSubmit: (settings: AppSettings) => Promise<unknown>;
  error: Error | null;
  pending: boolean;
}) {
  const [values, setValues] = useState(initial);
  const form = useRef<HTMLFormElement>(null);
  // Without the dropdown, an error about project_id shows above the form.
  const { byField, other } = errorsFor(
    error,
    movable ? fields : fields.filter((f) => f !== "project_id"),
  );
  const group: GroupProps = {
    values,
    onChange: (change) => setValues((v) => ({ ...v, ...change })),
    errors: byField,
  };

  function submit(event: FormEvent) {
    event.preventDefault();
    onSubmit(settingsOf(values)).catch((err: unknown) => focusFieldOf(form.current, err));
  }

  return (
    <form
      ref={form}
      noValidate
      onSubmit={submit}
      className={
        bare ? "grid gap-4.5" : "grid max-w-2xl gap-4.5 rounded-md border bg-card p-5 shadow-card"
      }
    >
      {other && <FormAlert>{other}</FormAlert>}
      <NameField {...group} />
      <SourceFields {...group} initial={initial} />
      {values.build_type !== BuildImage && <BuildTypeField {...group} />}
      <PortField {...group} />
      <DockerfileFields {...group} />
      {/* Last: moving is rare, and the Source is what an edit is usually for. */}
      {movable && <ProjectField {...group} />}
      {note && <p className="m-0 text-meta text-muted-foreground">{note}</p>}
      <div className="flex gap-2.5">
        <button type="submit" disabled={pending} className={buttonClass.primary}>
          {pending && <Spinner />}
          {submitLabel}
        </button>
        {onCancel ? (
          <button type="button" onClick={onCancel} className={buttonClass.secondary}>
            Cancel
          </button>
        ) : (
          <Link to={cancelTo} className={buttonClass.secondary}>
            Cancel
          </Link>
        )}
      </div>
    </form>
  );
}

// A Limit as the API takes it: absent when empty, for none; NaN when it
// isn't a number, which submit refuses before sending.
export function limitOf(value: string): number | undefined {
  if (value.trim() === "") return undefined;
  const n = Number(value);
  return Number.isFinite(n) ? n : NaN;
}

// The values as the API's settings. An empty port, or one that isn't a
// number, is sent as 0: detect it. Empty Limits are none.
export function settingsOf(values: Values): AppSettings {
  const port = Number(values.port.trim());
  return {
    project_id: values.project_id,
    name: values.name,
    repo_url: values.repo_url,
    branch: values.branch,
    build_type: values.build_type,
    image: values.image,
    registry_username: values.registry_username,
    registry_password: values.registry_password,
    port: values.port.trim() !== "" && Number.isFinite(port) ? port : 0,
    dockerfile_path: values.dockerfile_path,
    docker_context: values.docker_context,
    build_stage: values.build_stage,
    cpu_limit: limitOf(values.cpu_limit),
    memory_limit_mb: limitOf(values.memory_limit_mb),
  };
}
