import { useRef, useState, type FormEvent, type ReactNode, type RefObject } from "react";
import { useUpdateApp, useUpdatingApp } from "@/api/app-mutations";
import type { App } from "@/api/generated/httpapi";
import { groupFields, settingsWith, valuesOf, type GroupProps, type Values } from "@/apps/AppForm";
import { buttonClass, errorsFor, focusFieldOf, FormAlert } from "@/components/form";
import { Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";

/**
 * A panel of the App's Settings tab: a region named `title`, at the
 * anchor `id`, holding a form of its own with its own Save. An error
 * naming no field shows at its top; `saved` says what a save did. Off
 * while Pantalan can't be reached, its Save off while saving or while
 * `busy`.
 */
export function SettingsPanel({
  id,
  title,
  offline,
  pending,
  busy,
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
  busy: boolean;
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
            <button type="submit" disabled={pending || busy} className={buttonClass.primary}>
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
 * A SettingsPanel for one of the App form's groups: follows the App's
 * saved settings until edited, and again after a save, which sends the
 * App's settings with only this group's changed and never deploys. Its
 * Save waits while another panel saves the App, so each starts from the
 * other's result. A refused field shows beside it, keeping what was typed.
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
  const busy = useUpdatingApp(app.id);
  // Null until edited, and again once saved: the App's saved settings.
  const [edited, setEdited] = useState<Values | null>(null);
  const values = edited ?? valuesOf(app);
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(update.error, groupFields[group]);

  function submit(event: FormEvent) {
    event.preventDefault();
    update.mutateAsync(settingsWith(app, group, values)).then(
      () => setEdited(null),
      (err: unknown) => focusFieldOf(form.current, err),
    );
  }

  return (
    <SettingsPanel
      {...panel}
      form={form}
      onSubmit={submit}
      pending={update.isPending}
      busy={busy}
      error={other}
      saved={update.isSuccess && panel.saved}
    >
      {children({
        values,
        errors: byField,
        onChange: (change) => {
          update.reset();
          setEdited((v) => ({ ...(v ?? valuesOf(app)), ...change }));
        },
      })}
    </SettingsPanel>
  );
}
