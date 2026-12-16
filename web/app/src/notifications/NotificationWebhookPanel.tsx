import { useRef, useState, type FormEvent } from "react";
import {
  useNotificationWebhook,
  useSetNotificationWebhook,
  useTestNotificationWebhook,
} from "@/api/notifications";
import { Dialog } from "@/components/dialog";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Panel } from "@/components/panel";
import { ReadError } from "@/components/read-error";
import { Loading, Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";

/**
 * The Notification Webhook: where it sends, by host only (its URL holds a
 * token, so it is never shown again), a test message, a new URL, and
 * Turn off, which asks first: a webhook is how failures reach an Admin
 * who isn't watching the Dashboard.
 */
export function NotificationWebhookPanel() {
  const query = useNotificationWebhook();
  const host = query.data?.host;
  const save = useSetNotificationWebhook();
  const test = useTestNotificationWebhook();
  const [editing, setEditing] = useState(false);
  const [url, setUrl] = useState("");
  const [empty, setEmpty] = useState(false);
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(save.error, ["url"]);

  function submit(event: FormEvent) {
    event.preventDefault();
    test.reset();
    save.reset();
    // Saved empty, a set webhook would turn off: that is Turn off's, which asks.
    if (host && !url.trim()) {
      setEmpty(true);
      (form.current?.elements.namedItem("url") as HTMLElement | null)?.focus();
      return;
    }
    setEmpty(false);
    save.mutate(
      { url },
      {
        onSuccess: () => {
          setUrl("");
          setEditing(false);
        },
        onError: (err) => focusFieldOf(form.current, err),
      },
    );
  }

  function cancel() {
    save.reset();
    setUrl("");
    setEmpty(false);
    setEditing(false);
  }

  return (
    <Panel id="webhook" title="Notification Webhook">
      <p className="m-0 max-w-[70ch] px-4 pt-3 text-meta text-muted-foreground">
        Each Notification is also sent to this URL: a Discord or Slack webhook gets a message shaped
        for it, any other URL gets JSON.
      </p>
      {host === undefined ? (
        <div className="px-4 py-3">
          {query.error ? (
            <ReadError query={query} what="the Notification Webhook" />
          ) : (
            <Loading what="the Notification Webhook" />
          )}
        </div>
      ) : host && !editing ? (
        <div className="grid gap-3 px-4 py-3">
          <p className="m-0">
            Sending each Notification to <span className="font-mono text-code">{host}</span>.
          </p>
          {save.isSuccess && (
            <p role="status" className="m-0 text-meta text-muted-foreground">
              Saved. Send a test message to check it.
            </p>
          )}
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              disabled={test.isPending}
              onClick={() => test.mutate()}
              className={buttonClass.secondary}
            >
              {test.isPending && <Spinner />}
              Send test message
            </button>
            <button
              type="button"
              onClick={() => {
                test.reset();
                save.reset();
                setEditing(true);
              }}
              className={buttonClass.secondary}
            >
              Change URL
            </button>
            <TurnOff host={host} />
          </div>
          {test.isSuccess && (
            <p role="status" className="m-0 text-meta text-muted-foreground">
              Test message sent.
            </p>
          )}
          {test.error && (
            <p role="alert" className="m-0 text-meta text-destructive [overflow-wrap:anywhere]">
              {test.error.message}
            </p>
          )}
        </div>
      ) : (
        <form ref={form} noValidate onSubmit={submit} className="grid max-w-2xl gap-3 px-4 py-3">
          {!host && <p className="m-0">No Notification Webhook is set.</p>}
          {other && <FormAlert>{other}</FormAlert>}
          <Field
            label={host ? "New webhook URL" : "Webhook URL"}
            error={empty ? "Enter the new URL. To stop sending, use Turn off." : byField.url}
            hint={host ? "The saved URL isn't shown: it holds a token." : "An http or https URL."}
          >
            {(c) => (
              <input
                {...c}
                name="url"
                type="url"
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                placeholder="https://discord.com/api/webhooks/…"
                autoComplete="off"
                spellCheck={false}
                autoFocus={editing}
                className={cn(inputClass, "font-mono")}
              />
            )}
          </Field>
          <div className="flex flex-wrap gap-2">
            <button type="submit" disabled={save.isPending} className={buttonClass.primary}>
              {save.isPending && <Spinner />}
              Save
            </button>
            {editing && (
              <button type="button" onClick={cancel} className={buttonClass.secondary}>
                Cancel
              </button>
            )}
          </div>
        </form>
      )}
    </Panel>
  );
}

/** Turns the webhook off after asking: Notifications then show only in the Dashboard. */
function TurnOff({ host }: { host: string }) {
  const save = useSetNotificationWebhook();
  return (
    <Dialog
      label="Turn off"
      openerClass={cn(buttonClass.danger, "ms-auto")}
      width="sm"
      described
      onOpen={() => save.reset()}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Turn off the Notification Webhook?
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            Notifications stop going to <span className="font-mono text-code">{host}</span>. They
            still show in the Dashboard.
          </p>
          {save.error && <FormAlert>Couldn't turn it off: {save.error.message}</FormAlert>}
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              onClick={() => save.mutate({ url: "" }, { onSuccess: close })}
              disabled={save.isPending}
              className={buttonClass.dangerConfirm}
            >
              {save.isPending && <Spinner />}
              Turn off
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}
