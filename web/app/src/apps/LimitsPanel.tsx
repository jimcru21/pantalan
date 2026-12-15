import { useNodeCapacity } from "@/api/databases";
import type { App } from "@/api/generated/httpapi";
import { type Values } from "@/apps/AppFields";
import { GroupPanel } from "@/apps/SettingsPanel";
import { Field, inputClass, type FieldControl } from "@/components/form";
import { Overcommit } from "@/components/overcommit";

const bytes = (mb: string) => (Number(mb) || 0) * 2 ** 20;

/**
 * The Settings tab's Limits: the App's CPU and memory Limits, saved with
 * the rest of its settings as they are. They take effect on the next
 * Deployment; saving doesn't deploy. Warns, without refusing, when the
 * memory Limit would overcommit the Node.
 */
export function LimitsPanel({ app, offline }: { app: App; offline: boolean }) {
  const node = useNodeCapacity(app.project_id).data;
  return (
    <GroupPanel
      app={app}
      group="limits"
      title="Limits"
      offline={offline}
      note={null}
      saved="Saved. They apply from the next Deployment."
    >
      {({ values, onChange, errors }, saved) => {
        const input =
          (name: keyof Values, inputMode: "decimal" | "numeric") => (c: FieldControl) => (
            <input
              {...c}
              name={name}
              inputMode={inputMode}
              placeholder="No limit"
              autoComplete="off"
              className={inputClass}
              value={values[name]}
              onChange={(e) => onChange({ [name]: e.target.value })}
            />
          );
        return (
          <>
            <div className="grid gap-4.5 sm:grid-cols-2">
              <Field
                label="CPU limit"
                error={errors.cpu_limit}
                hint="CPUs, e.g. 0.5. Empty: no limit. Takes effect on the next Deployment."
              >
                {input("cpu_limit", "decimal")}
              </Field>
              <Field
                label="Memory limit (MiB)"
                error={errors.memory_limit_mb}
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
          </>
        );
      }}
    </GroupPanel>
  );
}
