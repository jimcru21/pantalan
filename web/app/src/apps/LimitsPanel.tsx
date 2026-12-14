import { useRef, useState, type FormEvent } from "react";
import { useUpdateApp, useUpdatingApp } from "@/api/app-mutations";
import { ApiError } from "@/api/client";
import { useNodeCapacity } from "@/api/databases";
import type { App } from "@/api/generated/httpapi";
import { limitFields, limitOf, settingsWith, valuesOf } from "@/apps/AppForm";
import { SettingsPanel } from "@/apps/SettingsPanel";
import { errorsFor, Field, focusFieldOf, inputClass, type FieldControl } from "@/components/form";
import { Overcommit } from "@/components/overcommit";

type Limits = Record<(typeof limitFields)[number], string>;

const bytes = (mb: string) => (Number(mb) || 0) * 2 ** 20;

/**
 * The Settings tab's Limits: the App's CPU and memory Limits, saved with
 * the rest of its settings as they are. They take effect on the next
 * Deployment; saving doesn't deploy. Warns, without refusing, when the
 * memory Limit would overcommit the Node.
 */
export function LimitsPanel({ app, offline }: { app: App; offline: boolean }) {
  const update = useUpdateApp(app.id);
  const node = useNodeCapacity().data;
  const busy = useUpdatingApp(app.id);
  const saved = valuesOf(app);
  // Null until edited, and again once saved: the App's saved Limits.
  const [edited, setEdited] = useState<Limits | null>(null);
  const values = edited ?? saved;
  // A Limit that isn't a number, refused here: JSON can't carry it.
  const [notNumber, setNotNumber] = useState<ApiError | null>(null);
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(notNumber ?? update.error, limitFields);

  function submit(event: FormEvent) {
    event.preventDefault();
    const field = limitFields.find((f) => Number.isNaN(limitOf(values[f])));
    const refused = field ? new ApiError(400, `${field} must be a number`, undefined, field) : null;
    setNotNumber(refused);
    if (refused) return focusFieldOf(form.current, refused);
    update.mutateAsync(settingsWith(app, "limits", { ...saved, ...values })).then(
      () => setEdited(null),
      (err: unknown) => focusFieldOf(form.current, err),
    );
  }

  const input = (name: keyof Limits, inputMode: "decimal" | "numeric") => (c: FieldControl) => (
    <input
      {...c}
      name={name}
      inputMode={inputMode}
      placeholder="No limit"
      autoComplete="off"
      className={inputClass}
      value={values[name]}
      onChange={(e) => {
        update.reset();
        setEdited({ ...values, [name]: e.target.value });
      }}
    />
  );

  return (
    <SettingsPanel
      id="limits"
      title="Limits"
      offline={offline}
      form={form}
      onSubmit={submit}
      pending={update.isPending}
      busy={busy}
      error={other}
      saved={update.isSuccess && "Saved. They apply from the next Deployment."}
    >
      <div className="grid gap-4.5 sm:grid-cols-2">
        <Field
          label="CPU limit"
          error={byField.cpu_limit}
          hint="CPUs, e.g. 0.5. Empty: no limit. Takes effect on the next Deployment."
        >
          {input("cpu_limit", "decimal")}
        </Field>
        <Field
          label="Memory limit (MiB)"
          error={byField.memory_limit_mb}
          hint="Whole MiB, e.g. 512. Empty: no limit. Takes effect on the next Deployment."
        >
          {input("memory_limit_mb", "numeric")}
        </Field>
      </div>
      <Overcommit
        node={node}
        bytes={bytes(values.memory_limit_mb)}
        current={bytes(saved.memory_limit_mb)}
      />
    </SettingsPanel>
  );
}
