import { useRef, useState, type FormEvent, type ReactNode } from "react";
import { Link } from "react-router";
import type { ApiError } from "@/api/client";
import { BuildImage } from "@/api/generated/domain";
import type { AppSettings } from "@/api/generated/httpapi";
import {
  BuildTypeField,
  DockerfileFields,
  focusAppField,
  groupFields,
  HealthDisclosure,
  healthError,
  HealthFields,
  healthSettingsOf,
  NameField,
  portError,
  PortField,
  ProjectField,
  settingsOf,
  SourceFields,
  type GroupProps,
  type Values,
} from "@/apps/AppFields";
import { buttonClass, errorsFor, Field, FormAlert, inputClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { SelectedNodeCapacity } from "@/components/selected-node-capacity";

/** The settings the form edits: all but the Limits. */
const { general, source, build, port } = groupFields;
const fields = [...general, ...source, ...build, ...port, ...groupFields["health-check"]];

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
  hasServingDomain = false,
  placement,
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
  hasServingDomain?: boolean;
  placement?: {
    options: { id: string; name: string }[];
    value: string;
    onChange: (id: string) => void;
    placeholder: string;
  };
  onSubmit: (settings: AppSettings) => Promise<unknown>;
  error: Error | null;
  pending: boolean;
}) {
  const [values, setValues] = useState(initial);
  const [invalidPort, setInvalidPort] = useState<string>();
  const [invalidHealth, setInvalidHealth] = useState<ApiError | null>(null);
  const form = useRef<HTMLFormElement>(null);
  // Without the dropdown, an error about project_id shows above the form.
  const { byField, other } = errorsFor(invalidHealth ?? error, [
    ...(movable ? fields : fields.filter((f) => f !== "project_id")),
    ...(placement ? (["node_id"] as const) : []),
  ]);
  const needsNode = placement && !placement.options.some((node) => node.id === placement.value);
  const group: GroupProps = {
    values,
    onChange: (change) => {
      if (change.port !== undefined) setInvalidPort(undefined);
      if (invalidHealth?.field && invalidHealth.field in change) setInvalidHealth(null);
      setValues((v) => ({ ...v, ...change }));
    },
    errors: { ...byField, port: invalidPort ?? byField.port },
  };

  function submit(event: FormEvent) {
    event.preventDefault();
    if (needsNode || pending) return;
    const invalid = portError(values.port);
    setInvalidPort(invalid);
    if (invalid) {
      form.current?.querySelector<HTMLInputElement>('input[name="port"]')?.focus();
      return;
    }
    const refused = healthError(values, initial.http_health_path);
    setInvalidHealth(refused);
    if (refused) return focusAppField(form.current, refused);
    const settings = settingsOf(values);
    if (groupFields["health-check"].some((field) => values[field] !== initial[field])) {
      Object.assign(settings, healthSettingsOf(values));
    }
    onSubmit(settings).catch((err: unknown) => focusAppField(form.current, err));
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
      {placement && (
        <Field label="App Node" error={byField.node_id}>
          {(c) => (
            <select
              {...c}
              name="node_id"
              required
              className={`${inputClass} h-10`}
              value={needsNode ? "" : placement.value}
              onChange={(e) => placement.onChange(e.target.value)}
              disabled={placement.options.length === 0}
            >
              <option value="" disabled>
                {placement.placeholder}
              </option>
              {placement.options.map((node) => (
                <option key={node.id} value={node.id}>
                  {node.name}
                </option>
              ))}
            </select>
          )}
        </Field>
      )}
      {placement && <SelectedNodeCapacity nodeId={placement.value} />}
      <SourceFields {...group} initial={initial} />
      {values.build_type !== BuildImage && <BuildTypeField {...group} />}
      <PortField {...group} />
      <DockerfileFields {...group} />
      <div className="rounded-md border">
        <HealthDisclosure label="Health check">
          <div className="px-4 pb-4">
            <HealthFields {...group} hasServingDomain={hasServingDomain} />
          </div>
        </HealthDisclosure>
      </div>
      {/* Last: moving is rare, and the Source is what an edit is usually for. */}
      {movable && <ProjectField {...group} />}
      {note && <p className="m-0 text-meta text-muted-foreground">{note}</p>}
      <div className="flex gap-2.5">
        <button type="submit" disabled={pending || needsNode} className={buttonClass.primary}>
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
