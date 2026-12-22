import { Checkbox, CheckboxIndicator } from "@ui-sdk/react/checkbox";
import { Check } from "lucide-react";
import { useId, useRef, useState } from "react";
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
  const banDescription = useId();
  const [draft, setDraft] = useState<
    ({ enabled: boolean; ip_bans: boolean } & Record<RateField, string>) | null
  >(null);
  const [invalid, setInvalid] = useState<RateField>();
  const saved = {
    enabled: app.rate_limit != null,
    ip_bans: app.ip_bans,
    requests_per_second: String(app.rate_limit?.requests_per_second ?? 20),
    burst: String(app.rate_limit?.burst ?? 60),
  };
  const values = draft ?? saved;
  const dirty =
    values.enabled !== saved.enabled ||
    (values.enabled &&
      (values.ip_bans !== saved.ip_bans ||
        fields.some(({ name }) => values[name] !== saved[name])));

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
        ip_bans: values.enabled && values.ip_bans,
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
      {values.enabled && (
        <div className="grid gap-1">
          <label className="flex w-fit items-center gap-2 text-meta font-medium">
            <Checkbox
              checked={values.ip_bans}
              onCheckedChange={(checked) => change({ ip_bans: checked === true })}
              aria-describedby={banDescription}
              className="grid size-4 place-items-center rounded-sm border border-input outline-none focus-visible:ring-2 focus-visible:ring-ring data-checked:border-primary data-checked:bg-primary data-checked:text-primary-foreground"
            >
              <CheckboxIndicator>
                <Check className="size-3" aria-hidden="true" />
              </CheckboxIndicator>
            </Checkbox>
            Enable App IP bans
          </label>
          <p id={banDescription} className="m-0 max-w-[70ch] text-meta text-muted-foreground">
            Ban an IP for 10 minutes after 30 rate-limit rejections in one minute. This affects only
            this App’s public Domains. Turning off IP bans clears them without changing the rate
            limit.
          </p>
        </div>
      )}
    </SettingsPanel>
  );
}
