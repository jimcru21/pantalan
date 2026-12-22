import { Button } from "@ui-sdk/react/button";
import type { Notification } from "@/api/generated/domain";
import { buttonClass } from "@/components/form";

export function ClearNotificationButton({
  notification,
  disabled,
  onClear,
}: {
  notification: Notification;
  disabled: boolean;
  onClear: (ids: string[]) => void;
}) {
  return (
    <Button
      aria-label={`Clear Notification: ${notification.message}`}
      className={buttonClass.dangerSmall}
      data-agent-confirm="Permanently removes this Notification from the Dashboard."
      disabled={disabled}
      onClick={() => onClear([notification.id])}
    >
      Clear
    </Button>
  );
}
