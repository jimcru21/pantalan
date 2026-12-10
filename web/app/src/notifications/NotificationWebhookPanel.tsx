import { useRef, useState, type FormEvent } from "react";
import {
  useNotificationWebhook,
  useSetNotificationWebhook,
  useTestNotificationWebhook,
} from "@/api/notifications";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";

/**
 * The Notification Webhook: where it sends, by host only (its URL holds a
 * token, so it is never shown again), a field to save a new URL or, left
 * empty, turn it off, and a test message.
 */
export function NotificationWebhookPanel() {
  const host = useNotificationWebhook().data?.host;
  const save = useSetNotificationWebhook();
  const test = useTestNotificationWebhook();
  const [url, setUrl] = useState("");
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(save.error, ["url"]);

  function submit(event: FormEvent) {
    event.preventDefault();
    test.reset();
    save.mutate(
      { url },
      { onSuccess: () => setUrl(""), onError: (err) => focusFieldOf(form.current, err) },
    );
  }

  return (
    <Panel title="Notification Webhook">
      <div className="grid gap-1 border-b px-4 py-3 text-meta text-muted-foreground">
        <p className="m-0">
          Each Notification is also sent to this URL: a Discord or Slack webhook gets a message
          shaped for it, any other URL gets JSON.
        </p>
        {host !== undefined && (
          <p className="m-0 text-foreground">
            {host ? `Sending each Notification to ${host}.` : "No Notification Webhook is set."}
          </p>
        )}
      </div>
      <form ref={form} noValidate onSubmit={submit} className="grid gap-3 px-4 py-3">
        {other && <FormAlert>{other}</FormAlert>}
        <Field
          label="Webhook URL"
          error={byField.url}
          hint={
            host
              ? "The saved URL isn't shown: it holds a token. Save a new one to replace it, or save it empty to turn the webhook off."
              : "An http or https URL."
          }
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
              className={cn(inputClass, "font-mono")}
            />
          )}
        </Field>
        <div className="flex flex-wrap items-center gap-3">
          <button type="submit" disabled={save.isPending} className={buttonClass.primary}>
            {save.isPending && <Spinner />}
            Save
          </button>
          <button
            type="button"
            disabled={!host || test.isPending}
            onClick={() => test.mutate()}
            className={buttonClass.secondary}
          >
            {test.isPending && <Spinner className="mr-2" />}
            Send test message
          </button>
          {test.isSuccess && (
            <span role="status" className="text-meta text-muted-foreground">
              Test message sent.
            </span>
          )}
          {test.error && (
            <span role="alert" className="text-meta text-destructive [overflow-wrap:anywhere]">
              {test.error.message}
            </span>
          )}
        </div>
      </form>
    </Panel>
  );
}
