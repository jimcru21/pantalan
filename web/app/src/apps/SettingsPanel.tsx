import { useRef, useState, type FormEvent, type ReactNode, type RefObject } from "react";
import { useUpdateApp } from "@/api/app-mutations";
import type { App } from "@/api/generated/httpapi";
import { groupFields, settingsWith, valuesOf, type GroupProps } from "@/apps/AppForm";
import { buttonClass, errorsFor, focusFieldOf, FormAlert } from "@/components/form";
import { Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";

/**
 * A panel of the App's Settings tab: a region named `title`, at the
 * anchor `id`, holding a form of its own with its own Save. An error
 * naming no field shows at its top; `saved` says what a save did. Off
 * while Pantalan can't be reached, its Save off while saving.
 */
export function SettingsPanel({
  id,
  title,
  offline,
  pending,
  error,
  saved,
  note,
  form,
  onSubmit,
  children,
}: {
  id: string;
  title: string;
  offline: boolean;
  pending: boolean;
  error?: string;
  saved?: ReactNode;
  note?: ReactNode;
  form: RefObject<HTMLFormElement | null>;
  onSubmit: (event: FormEvent) => void;
  children: ReactNode;
}) {
  return (
    <Panel id={id} title={title}>
      <form ref={form} aria-label={title} noValidate onSubmit={onSubmit} className="p-4">
        <fieldset disabled={offline} className="grid min-w-0 gap-4.5">
          {error && <FormAlert>{error}</FormAlert>}
          {children}
          {note && <p className="m-0 text-meta text-muted-foreground">{note}</p>}
          <div className="flex items-center gap-2.5">
            <button type="submit" disabled={pending} className={buttonClass.primary}>
              {pending && <Spinner />}
              Save {title}
            </button>
            <p role="status" className="m-0 text-meta text-muted-foreground">
              {saved}
            </p>
          </div>
        </fieldset>
      </form>
    </Panel>
  );
}

/**
 * A SettingsPanel for one of the App form's groups: starts from the App's
 * saved settings and follows them after a save, which sends the App's
 * settings with only this group's changed and never deploys. A refused
 * field shows beside it, keeping what was typed.
 */
export function GroupPanel({
  app,
  group,
  children,
  ...panel
}: {
  app: App;
  group: keyof typeof groupFields;
  id: string;
  title: string;
  offline: boolean;
  note?: ReactNode;
  saved: string;
  children: (fields: GroupProps) => ReactNode;
}) {
  const update = useUpdateApp(app.id);
  const [values, setValues] = useState(() => valuesOf(app));
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(update.error, groupFields[group]);

  function submit(event: FormEvent) {
    event.preventDefault();
    update.mutateAsync(settingsWith(app, group, values)).then(
      (saved) => setValues(valuesOf(saved)),
      (err: unknown) => focusFieldOf(form.current, err),
    );
  }

  return (
    <SettingsPanel
      {...panel}
      form={form}
      onSubmit={submit}
      pending={update.isPending}
      error={other}
      saved={update.isSuccess && panel.saved}
    >
      {children({
        values,
        errors: byField,
        onChange: (change) => {
          update.reset();
          setValues((v) => ({ ...v, ...change }));
        },
      })}
    </SettingsPanel>
  );
}
