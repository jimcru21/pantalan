import { useEffect, useState } from "react";
import { Check, Copy } from "lucide-react";
import { buttonClass } from "@/components/form";

/** Copies selectable text without putting the value in the button label when a label is supplied. */
export function CopyButton({ text, label = text }: { text: string; label?: string }) {
  const [feedback, setFeedback] = useState<"Copied" | "Couldn’t copy" | "">("");
  useEffect(() => {
    if (!feedback) return;
    const timer = setTimeout(() => setFeedback(""), 1500);
    return () => clearTimeout(timer);
  }, [feedback]);
  // The Clipboard API exists only over HTTPS or on localhost.
  if (!navigator.clipboard) return null;
  return (
    <>
      <button
        type="button"
        aria-label={`Copy ${label}`}
        title={feedback || `Copy ${label}`}
        onClick={() =>
          navigator.clipboard.writeText(text).then(
            () => setFeedback("Copied"),
            () => setFeedback("Couldn’t copy"),
          )
        }
        className={buttonClass.icon}
      >
        {feedback === "Copied" ? (
          <Check aria-hidden className="size-4 text-ok" />
        ) : (
          <Copy aria-hidden className="size-4" />
        )}
      </button>
      <span role="status" className="sr-only">
        {feedback}
      </span>
    </>
  );
}
