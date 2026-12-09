import { useState } from "react";
import { Check, Copy } from "lucide-react";
import { buttonClass } from "@/components/form";

/** Copies its text on click and shows a check mark for a moment after. */
export function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  // The Clipboard API exists only over HTTPS or on localhost.
  if (!navigator.clipboard) return null;
  return (
    <button
      type="button"
      aria-label={`Copy ${text}`}
      title={copied ? "Copied" : "Copy"}
      onClick={() =>
        navigator.clipboard.writeText(text).then(() => {
          setCopied(true);
          setTimeout(() => setCopied(false), 1500);
        })
      }
      className={buttonClass.icon}
    >
      {copied ? (
        <Check aria-hidden className="size-4 text-ok" />
      ) : (
        <Copy aria-hidden className="size-4" />
      )}
    </button>
  );
}
