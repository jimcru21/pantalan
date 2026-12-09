import { useSetWebhookURL } from "@/api/github";
import type { GitHubConnection } from "@/api/generated/httpapi";
import { buttonClass, FormAlert } from "@/components/form";
import { Spinner } from "@/components/spinner";

/**
 * Points the Connection's App's webhook at the Dashboard the Admin is
 * using, for when the Dashboard has moved (an IP address to a domain).
 */
export function SendPushesButton({ conn }: { conn: GitHubConnection }) {
  const send = useSetWebhookURL(conn.id);
  const origin = window.location.origin;

  return (
    <span className="grid justify-items-start gap-1.5">
      <button
        type="button"
        onClick={() => send.mutate({ dashboard_url: origin })}
        disabled={send.isPending}
        className={`${buttonClass.small} disabled:cursor-default disabled:opacity-70`}
      >
        {send.isPending && <Spinner />}
        {send.isPending ? "Sending…" : "Send pushes to this address"}
      </button>
      {send.isSuccess && (
        <span role="status" className="text-meta text-muted-foreground">
          Pushes now go to {origin}
        </span>
      )}
      {send.error && <FormAlert>{send.error.message}</FormAlert>}
    </span>
  );
}
