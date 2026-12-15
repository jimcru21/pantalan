import { useRef, useState, type FormEvent, type ReactNode, type RefObject } from "react";
import { useUpdateApp, useUpdatingApp } from "@/api/app-mutations";
import { ApiError } from "@/api/client";
import type { App } from "@/api/generated/httpapi";
import {
  groupFields,
  settingsWith,
  valuesOf,
  type GroupProps,
  type Values,
} from "@/apps/AppFields";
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
 * A SettingsPanel for one of the App form's groups, at the anchor named
 * by it: follows the App's saved settings until edited, and again after a
 * save, which sends the App's settings with only this group's changed and
 * never deploys. Its Save waits while another panel saves the App, so
 * each starts from the other's result. A refused field shows beside it,
 * keeping what was typed; one that isn't a number is refused before
 * sending. `children` gets the fields' props and the saved values.
 */
export function GroupPanel({
  app,
  group,
  note = "Takes effect on the next Deployment. Saving doesn't deploy.",
  saved: savedText = "Saved. It applies from the next Deployment.",
  children,
  ...panel
}: {
  app: App;
  group: keyof typeof groupFields;
  title: string;
  offline: boolean;
  note?: ReactNode;
  saved?: string;
  children: (fields: GroupProps, saved: Values) => ReactNode;
}) {
  const update = useUpdateApp(app.id);
  const busy = useUpdatingApp(app.id);
  const saved = valuesOf(app);
  // Null until edited, and again once saved: the App's saved settings.
  const [edited, setEdited] = useState<Values | null>(null);
  const values = edited ?? saved;
  // A setting that isn't a number (a Limit), refused here: JSON can't carry it.
  const [notNumber, setNotNumber] = useState<ApiError | null>(null);
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(notNumber ?? update.error, groupFields[group]);

  function submit(event: FormEvent) {
    event.preventDefault();
    const settings = settingsWith(app, group, values);
    const field = groupFields[group].find((f) => Number.isNaN(settings[f]));
    const refused = field ? new ApiError(400, `${field} must be a number`, undefined, field) : null;
    setNotNumber(refused);
    if (refused) return focusFieldOf(form.current, refused);
    update.mutateAsync(settings).then(
      () => setEdited(null),
      (err: unknown) => focusFieldOf(form.current, err),
    );
  }

  return (
    <SettingsPanel
      {...panel}
      id={group}
      note={note}
      form={form}
      onSubmit={submit}
      pending={update.isPending}
      busy={busy}
      error={other}
      saved={
        update.isSuccess &&
        (update.data.moved_to_public_ip
          ? `Saved. The App now runs on another App Node: point its Domains' DNS A records at ${update.data.moved_to_public_ip}.`
          : savedText)
      }
    >
      {children(
        {
          values,
          errors: byField,
          onChange: (change) => {
            update.reset();
            setEdited((v) => ({ ...(v ?? saved), ...change }));
          },
        },
        saved,
      )}
    </SettingsPanel>
  );
}
