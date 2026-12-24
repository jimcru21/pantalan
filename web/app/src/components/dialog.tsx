import { useEffect, useId, useRef, useState, type ReactNode, type RefObject } from "react";
import { cn } from "@/lib/utils";

const widths = {
  sm: "w-[min(28rem,calc(100vw-2rem))]",
  md: "w-[min(32rem,calc(100vw-2rem))]",
  // Tall enough to need scrolling on a short screen.
  lg: "max-h-[calc(100dvh-2rem)] w-[min(42rem,calc(100vw-2rem))] overflow-y-auto",
  // Two panes side by side.
  xl: "max-h-[calc(100dvh-2rem)] w-[min(56rem,calc(100vw-2rem))] overflow-y-auto",
  // A log as tall and wide as the window allows.
  log: "max-h-[calc(100dvh-2rem)] w-[min(72rem,calc(100vw-2rem))] overflow-y-auto",
};

/** What a dialog's body needs: ids for its title and description, and a way to close it. */
export type DialogParts = {
  titleId: string;
  descriptionId: string;
  close: () => void;
  isOpen: () => boolean;
};

/**
 * A button that opens a modal dialog. The body comes from `children`,
 * which must give its title `titleId` (and its description
 * `descriptionId` when `described`). `onOpen` runs first, to reset what
 * the last opening left behind; `initialFocus` gets focus once it shows.
 * `lazy` mounts the body only while open. Closing returns focus to the
 * button.
 *
 * It is a native <dialog> opened with showModal(): the browser keeps
 * focus inside it, makes the page behind it inert, closes it on Escape
 * and gives it the dialog role, and it injects no <style>, which the
 * CSP would block (Radix Dialog does).
 */
export function Dialog({
  label,
  openerClass,
  openerTitle,
  openerLabel,
  openerDisabled,
  onOpen,
  ...modal
}: {
  label: ReactNode;
  openerClass: string;
  openerTitle?: string;
  /** The opener's accessible name, when its visible label alone is ambiguous (two "Remove"s). */
  openerLabel?: string;
  openerDisabled?: boolean;
  onOpen?: () => void;
} & Omit<ModalProps, "open" | "onClose">) {
  const opener = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);

  return (
    <>
      <button
        ref={opener}
        type="button"
        onClick={() => {
          onOpen?.();
          setOpen(true);
        }}
        title={openerTitle}
        aria-label={openerLabel}
        disabled={openerDisabled}
        className={openerClass}
      >
        {label}
      </button>
      <Modal
        {...modal}
        open={open}
        onClose={() => {
          setOpen(false);
          opener.current?.focus();
        }}
      />
    </>
  );
}

type ModalProps = {
  open: boolean;
  onClose: () => void;
  width: keyof typeof widths;
  described?: boolean;
  lazy?: boolean;
  initialFocus?: RefObject<HTMLElement | null>;
  children: (parts: DialogParts) => ReactNode;
};

/**
 * Dialog's modal without its button, for a parent that opens it some
 * other way (a menu): it shows while `open`, and `onClose` runs when it
 * closes, where the parent sets `open` false and moves focus back.
 */
export function Modal({
  open,
  onClose,
  width,
  described,
  lazy,
  initialFocus,
  children,
}: ModalProps) {
  // State, not a ref: the body's close and isOpen read it during render.
  const [dialog, setDialog] = useState<HTMLDialogElement | null>(null);
  const titleId = useId();
  const descriptionId = useId();

  // After the body has rendered, so a lazy body is there to focus.
  useEffect(() => {
    if (!open) return;
    dialog?.showModal();
    initialFocus?.current?.focus();
  }, [open, dialog, initialFocus]);

  function close() {
    if (!dialog?.open) return;
    dialog.close();
    // The native close event is queued; focus can return before it fires.
    onClose();
  }

  const parts: DialogParts = {
    titleId,
    descriptionId,
    close,
    isOpen: () => !!dialog?.open,
  };

  return (
    <dialog
      ref={setDialog}
      aria-labelledby={titleId}
      aria-describedby={described ? descriptionId : undefined}
      onCancel={(event) => {
        if (event.target !== event.currentTarget || event.defaultPrevented) return;
        event.preventDefault();
        close();
      }}
      className={cn(
        // whitespace-normal: a dialog opened from a table Cell would inherit its nowrap.
        "m-auto rounded-md border bg-card p-0 whitespace-normal text-foreground shadow-dialog backdrop:bg-black/40",
        widths[width],
      )}
    >
      {(!lazy || open) && children(parts)}
    </dialog>
  );
}
