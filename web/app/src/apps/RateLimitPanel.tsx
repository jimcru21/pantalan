import { useRef, useState } from "react";
import { useUpdateApp, useUpdatingApp } from "@/api/app-mutations";
import type { App } from "@/api/generated/httpapi";
import { settingsOf, valuesOf } from "@/apps/AppFields";
import { SettingsPanel } from "@/apps/SettingsPanel";
import { Field, inputClass } from "@/components/form";

const fields = [
  { name: "requests_per_second", label: "Requests per second", hint: "Sustained rate per IP." },
  { name: "burst", label: "Burst", hint: "Maximum requests an IP can send at once." },
] as const;
type RateField = (typeof fields)[number]["name"];

export function RateLimitPanel({ app, offline }: { app: App; offline: boolean }) {
  const update = useUpdateApp(app.id);
  const busy = useUpdatingApp(app.id);
  const form = useRef<HTMLFormElement>(null);
  const [draft, setDraft] = useState<({ enabled: boolean } & Record<RateField, string>) | null>(
    null,
  );
  const [invalid, setInvalid] = useState<RateField>();
  const saved = {
    enabled: app.rate_limit != null,
    requests_per_second: String(app.rate_limit?.requests_per_second ?? 20),
    burst: String(app.rate_limit?.burst ?? 60),
  };
  const values = draft ?? saved;
  const dirty =
    values.enabled !== saved.enabled ||
    (values.enabled && fields.some(({ name }) => values[name] !== saved[name]));

  function change(patch: Partial<typeof values>) {
    update.reset();
    setInvalid(undefined);
    setDraft({ ...values, ...patch });
  }

  function submit() {
    const field = values.enabled
      ? fields.find(({ name }) => {
          const value = values[name].trim();
          const number = Number(value);
          return !/^\d+$/.test(value) || !Number.isSafeInteger(number) || number < 1;
        })?.name
      : undefined;
    setInvalid(field);
    if (field) {
      update.reset();
      form.current?.querySelector<HTMLInputElement>(`[name="${field}"]`)?.focus();
      return;
    }
    update.mutate(
      {
        ...settingsOf(valuesOf(app)),
        rate_limit: values.enabled
          ? { requests_per_second: Number(values.requests_per_second), burst: Number(values.burst) }
          : null,
      },
      { onSuccess: () => setDraft(null) },
    );
  }

  return (
    <SettingsPanel
      id="rate-limit"
      title="Rate limit"
      offline={offline}
      pending={update.isPending}
      busy={busy}
      dirty={dirty}
      onDiscard={() => {
        update.reset();
        setInvalid(undefined);
        setDraft(null);
      }}
      error={update.error?.message}
      saved={update.isSuccess && "Saved. No redeploy needed."}
      note="Changes apply immediately to public traffic. When the limit is reached, extra requests get a 429 response."
      form={form}
      onSubmit={submit}
    >
      <p className="m-0 max-w-[70ch] text-meta text-muted-foreground">
        Each client IP shares one limit across all of this App’s public Domains.
      </p>
      <label className="flex w-fit items-center gap-2 text-meta font-medium">
        <input
          type="checkbox"
          checked={values.enabled}
          onChange={(e) => change({ enabled: e.target.checked })}
          className="size-4 accent-primary"
        />
        Enable rate limiting
      </label>
      {values.enabled && (
        <div className="grid gap-4.5 sm:grid-cols-2">
          {fields.map(({ name, label, hint }) => (
            <Field
              key={name}
              label={label}
              hint={hint}
              error={invalid === name ? "Enter a positive whole number." : undefined}
            >
              {(control) => (
                <input
                  {...control}
                  name={name}
                  inputMode="numeric"
                  className={inputClass}
                  value={values[name]}
                  onChange={(e) => change({ [name]: e.target.value })}
                />
              )}
            </Field>
          ))}
        </div>
      )}
    </SettingsPanel>
  );
}
