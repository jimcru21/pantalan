import { Checkbox, CheckboxIndicator } from "@ui-sdk/react/checkbox";
import { Input } from "@ui-sdk/react/input";
import { Check } from "lucide-react";
import { useRef, useState, type ComponentProps, type ReactNode } from "react";
import { Modal } from "@/components/dialog";
import { Field, FormAlert, inputClass } from "@/components/form";
import { explain } from "@/components/read-error";
import { Button } from "@/components/ui/button";
import { formatUTCDateTime } from "@/lib/format";

export const backupActions = "flex flex-wrap gap-2";
export const backupBody = "grid min-w-0 gap-4 p-4";

export function BackupTime({ at }: { at: string }) {
  return <time dateTime={at}>{formatUTCDateTime(at)} UTC</time>;
}

export function BackupField({
  label,
  hint,
  error,
  ...props
}: ComponentProps<typeof Input> & {
  label: string;
  hint?: string;
  error?: string;
}) {
  return (
    <Field label={label} hint={hint} error={error}>
      {(control) => <Input {...control} className={inputClass} {...props} />}
    </Field>
  );
}

export function BackupCheck({
  label,
  checked,
  onChange,
  disabled,
}: {
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
}) {
  return (
    <label className="flex w-fit items-start gap-2 text-meta font-medium">
      <Checkbox
        checked={checked}
        onCheckedChange={(value) => onChange(value === true)}
        disabled={disabled}
        className="mt-0.5 grid size-4 shrink-0 place-items-center rounded-sm border border-input outline-none focus-visible:ring-2 focus-visible:ring-ring data-checked:border-primary data-checked:bg-primary data-checked:text-primary-foreground"
      >
        <CheckboxIndicator>
          <Check className="size-3" aria-hidden="true" />
        </CheckboxIndicator>
      </Checkbox>
      {label}
    </label>
  );
}

export function ConfirmVolumeAction({
  label,
  accessibleName,
  title,
  detail,
  confirm,
  act,
  disabled,
  danger,
  after,
}: {
  label: string;
  accessibleName?: string;
  title: string;
  detail: ReactNode;
  confirm: string;
  act: () => Promise<unknown>;
  disabled?: boolean;
  danger?: boolean;
  after?: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const opener = useRef<HTMLButtonElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  return (
    <>
      <Button
        ref={opener}
        variant={danger ? "dangerSmall" : "secondary"}
        aria-label={accessibleName}
        disabled={disabled || busy}
        onClick={() => {
          setError(undefined);
          setOpen(true);
        }}
      >
        {label}
      </Button>
      {!open && error instanceof Error && <FormAlert>{explain(error)}</FormAlert>}
      <Modal
        open={open}
        onClose={() => {
          setOpen(false);
          if (opener.current?.isConnected && !opener.current.disabled) opener.current.focus();
          else after?.();
        }}
        lazy
        described
        width="md"
        initialFocus={cancel}
      >
        {({ titleId, descriptionId, close, isOpen }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-xl font-semibold">
              {title}
            </h2>
            <p id={descriptionId} className="m-0">
              {detail}
            </p>
            {error instanceof Error && <FormAlert>{explain(error)}</FormAlert>}
            <div className={`${backupActions} justify-end`}>
              <Button variant="secondary" ref={cancel} onClick={close}>
                {busy ? "Close" : "Cancel"}
              </Button>
              <Button
                variant={danger ? "dangerConfirm" : "primary"}
                disabled={busy || disabled}
                data-agent-confirm={title}
                onClick={async () => {
                  setError(undefined);
                  setBusy(true);
                  try {
                    await act();
                    if (isOpen()) close();
                  } catch (error) {
                    setError(error);
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                {busy ? "Applying…" : confirm}
              </Button>
            </div>
          </div>
        )}
      </Modal>
    </>
  );
}
