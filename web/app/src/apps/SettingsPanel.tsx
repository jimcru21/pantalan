import {
  createContext,
  Fragment,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type Dispatch,
  type ReactNode,
  type RefObject,
  type SetStateAction,
} from "react";
import { useBlocker } from "react-router";
import { useUpdateApp, useUpdatingApp } from "@/api/app-mutations";
import { ApiError } from "@/api/client";
import { BuildImage } from "@/api/generated/domain";
import type { App } from "@/api/generated/httpapi";
import {
  groupFields,
  portError,
  settingsWith,
  valuesOf,
  type GroupProps,
  type Values,
} from "@/apps/AppFields";
import { Modal } from "@/components/dialog";
import { buttonClass, errorsFor, focusFieldOf, FormAlert } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { SettingsSection } from "@/settings/SettingsSection";

const Drafts = createContext<{
  dirty: ReadonlySet<string>;
  setDirty: Dispatch<SetStateAction<ReadonlySet<string>>>;
} | null>(null);

/** One navigation guard for all of the independently saved sections. */
export function SettingsDraftGuard({ children }: { children: ReactNode }) {
  const [dirty, setDirty] = useState<ReadonlySet<string>>(() => new Set());
  const hasDrafts = dirty.size > 0;
  const blocker = useBlocker(
    useCallback(
      ({ currentLocation, nextLocation }) =>
        hasDrafts && currentLocation.pathname !== nextLocation.pathname,
      [hasDrafts],
    ),
  );

  useEffect(() => {
    if (!hasDrafts) return;
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [hasDrafts]);

  const blocked = blocker.state === "blocked";
  return (
    <Drafts.Provider value={{ dirty, setDirty }}>
      {children}
      <Modal open={blocked} onClose={() => blocker.reset?.()} width="sm" described lazy>
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              Leave App Settings?
            </h2>
            <p id={descriptionId} className="m-0 text-meta">
              Changes you haven’t saved will be discarded.
            </p>
            <div className="flex flex-wrap justify-end gap-2">
              <button type="button" className={buttonClass.primary} onClick={close}>
                Keep editing
              </button>
              <button
                type="button"
                className={buttonClass.secondary}
                onClick={() => {
                  blocker.proceed?.();
                  close();
                }}
              >
                Discard and leave
              </button>
            </div>
          </div>
        )}
      </Modal>
    </Drafts.Provider>
  );
}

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
  dirty,
  onDiscard,
  saveBlocked,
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
  dirty: boolean;
  onDiscard: () => void;
  saveBlocked?: string;
  error?: string;
  saved?: ReactNode;
  note?: ReactNode;
  form: RefObject<HTMLFormElement | null>;
  onSubmit: () => void;
  children: ReactNode;
}) {
  const setDirty = useContext(Drafts)?.setDirty;
  useEffect(() => {
    if (!dirty || !setDirty) return;
    setDirty((previous) => new Set(previous).add(id));
    return () => {
      setDirty((previous) => {
        const next = new Set(previous);
        next.delete(id);
        return next;
      });
    };
  }, [dirty, id, setDirty]);

  const noteId = note ? `${id}-note` : undefined;
  return (
    <SettingsSection id={id} title={title} description={noteId && <div id={noteId}>{note}</div>}>
      <form
        ref={form}
        aria-label={title}
        aria-describedby={noteId}
        tabIndex={-1}
        noValidate
        onSubmit={(event) => {
          event.preventDefault();
          if (!offline && !pending && !busy && !saveBlocked) onSubmit();
        }}
      >
        <fieldset
          disabled={offline || pending}
          className="grid min-w-0 grid-cols-1 gap-4 p-4 [overflow-wrap:anywhere]"
        >
          {error && <FormAlert>{error}</FormAlert>}
          {children}
        </fieldset>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t px-4 py-3">
          {saveBlocked && <p className="m-0 basis-full text-meta">{saveBlocked}</p>}
          <button
            type="submit"
            disabled={offline || pending || busy || !!saveBlocked}
            className={buttonClass.primary}
          >
            {pending && <Spinner />}
            Save {title}
          </button>
          {dirty && (
            <button
              type="button"
              disabled={pending}
              className={buttonClass.secondary}
              aria-label={`Discard changes to ${title}`}
              onClick={() => {
                form.current?.focus();
                onDiscard();
              }}
            >
              Discard changes
            </button>
          )}
          <p role="status" className="m-0 text-meta text-muted-foreground">
            {pending ? "Saving…" : saved}
          </p>
        </div>
      </form>
    </SettingsSection>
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
  const drafts = useContext(Drafts);
  const saved = valuesOf(app);
  const [edited, setEdited] = useState<Values | null>(null);
  const [revision, setRevision] = useState(0);
  const [invalid, setInvalid] = useState<ApiError | null>(null);
  const values = edited ?? saved;
  const imageSwitch =
    group === "source" && (values.build_type === BuildImage) !== (saved.build_type === BuildImage);
  const dirty = imageSwitch || groupFields[group].some((field) => values[field] !== saved[field]);
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(invalid ?? update.error, groupFields[group]);

  // Focus the refused field after the failed request has unlocked its controls.
  useEffect(() => focusFieldOf(form.current, update.error), [update.error]);

  function submit() {
    const invalidPort = group === "port" && portError(values.port);
    const settings = settingsWith(app, group, values);
    const invalidLimit =
      group === "limits" && groupFields.limits.find((field) => Number.isNaN(settings[field]));
    let refused = null;
    if (invalidPort) {
      refused = new ApiError(400, invalidPort, undefined, "port");
    } else if (invalidLimit) {
      const label = invalidLimit === "cpu_limit" ? "CPU limit" : "Memory limit";
      refused = new ApiError(
        400,
        `Enter ${label} as a number, or leave it empty.`,
        undefined,
        invalidLimit,
      );
    }
    setInvalid(refused);
    if (refused) return focusFieldOf(form.current, refused);
    update.mutate(settings, { onSuccess: () => setEdited(null) });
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
      dirty={dirty}
      onDiscard={() => {
        setEdited(null);
        setInvalid(null);
        update.reset();
        setRevision((value) => value + 1);
      }}
      saveBlocked={
        imageSwitch && drafts?.dirty.has("build")
          ? "Save or discard the Build changes before switching to a Docker image."
          : undefined
      }
      error={other}
      saved={update.isSuccess && savedText}
    >
      <Fragment key={revision}>
        {children(
          {
            values,
            errors: byField,
            onChange: (change) => {
              setInvalid(null);
              update.reset();
              setEdited((v) => ({ ...(v ?? saved), ...change }));
            },
          },
          saved,
        )}
      </Fragment>
    </SettingsPanel>
  );
}
