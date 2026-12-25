import { Input } from "@ui-sdk/react/input";
import type { TemplateEnvEntry } from "@/api/generated/domain";
import { Field, FormAlert, inputClass } from "@/components/form";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

export type ExtraEnvDraft = TemplateEnvEntry & { id: string; secret: boolean };

export function TemplateExtraEnv({
  app,
  field,
  rows,
  error,
  disabled,
  onChange,
}: {
  app: string;
  field: string;
  rows: ExtraEnvDraft[];
  error?: string;
  disabled: boolean;
  onChange: (rows: ExtraEnvDraft[]) => void;
}) {
  const add = (secret: boolean) =>
    onChange([...rows, { id: crypto.randomUUID(), name: "", value: "", secret }]);
  const update = (id: string, key: "name" | "value", value: string) =>
    onChange(rows.map((row) => (row.id === id ? { ...row, [key]: value } : row)));
  return (
    <fieldset className="min-w-0 rounded-md border p-3" disabled={disabled}>
      <legend className="px-1 text-meta font-medium">Env vars for {app}</legend>
      <div className="grid gap-3">
        {error && rows.length === 0 && <FormAlert>{error}</FormAlert>}
        {rows.map((entry, index) => {
          const label = `${entry.secret ? "Secret" : "Env var"} ${index + 1}`;
          return (
            <div key={entry.id} className="grid items-start gap-2 sm:grid-cols-[1fr_1fr_auto]">
              <Field label={`${label} name`} error={index === 0 ? error : undefined}>
                {(control) => (
                  <Input
                    {...control}
                    name={index === 0 ? field : undefined}
                    className={cn(inputClass, "font-mono text-code")}
                    value={entry.name}
                    autoComplete="off"
                    spellCheck={false}
                    required
                    onValueChange={(value) => update(entry.id, "name", value)}
                  />
                )}
              </Field>
              <Field label={`${label} value`}>
                {(control) => (
                  <Input
                    {...control}
                    className={inputClass}
                    type={entry.secret ? "password" : "text"}
                    value={entry.value}
                    autoComplete={entry.secret ? "new-password" : "off"}
                    spellCheck={false}
                    required={entry.secret}
                    onValueChange={(value) => update(entry.id, "value", value)}
                  />
                )}
              </Field>
              <Button
                variant="small"
                aria-label={`Remove ${label.toLowerCase()}`}
                className="justify-self-start sm:mt-6"
                onClick={() => onChange(rows.filter(({ id }) => id !== entry.id))}
              >
                Remove
              </Button>
            </div>
          );
        })}
        <div className="flex flex-wrap gap-2">
          <Button variant="secondary" onClick={() => add(false)}>
            Add Env var
          </Button>
          <Button variant="secondary" onClick={() => add(true)}>
            Add secret
          </Button>
        </div>
      </div>
    </fieldset>
  );
}
