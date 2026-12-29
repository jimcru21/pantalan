import { useEffect, useRef, useState } from "react";
import { isRetryLater } from "@/api/client";
import { useCountdown } from "@/use-countdown";

// Keep credentials and one-time responses out of the QueryClient mutation cache.
export function useAuthAction() {
  const active = useRef<AbortController | null>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<Error>();
  const [wait, startWait] = useCountdown();
  useEffect(() => () => active.current?.abort(), []);

  function run<T>(
    send: (signal: AbortSignal) => Promise<T>,
    onSuccess: (value: T) => void,
    onError?: (error: Error) => void,
  ) {
    if (active.current || wait > 0) return;
    const controller = new AbortController();
    active.current = controller;
    setError(undefined);
    setPending(true);
    void send(controller.signal)
      .then((value) => {
        if (!controller.signal.aborted) onSuccess(value);
      })
      .catch((cause: unknown) => {
        if (controller.signal.aborted) return;
        const error = cause instanceof Error ? cause : new Error("Request failed.");
        setError(error);
        if (isRetryLater(error) && (error.status === 429 || error.retryAfter !== undefined)) {
          startWait(error.retryAfter || (error.status === 429 ? 60 : 5));
        }
        onError?.(error);
      })
      .finally(() => {
        active.current = null;
        if (!controller.signal.aborted) setPending(false);
      });
  }

  return { run, pending, error, wait, clearError: () => setError(undefined) };
}
