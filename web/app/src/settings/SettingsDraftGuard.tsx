import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useState,
  type Dispatch,
  type ReactNode,
  type SetStateAction,
} from "react";
import { useBlocker } from "react-router";
import { Modal } from "@/components/dialog";
import { buttonClass } from "@/components/form";

const Drafts = createContext<{
  dirty: ReadonlySet<string>;
  setDirty: Dispatch<SetStateAction<ReadonlySet<string>>>;
} | null>(null);

export function SettingsDraftGuard({ title, children }: { title: string; children: ReactNode }) {
  const [dirty, setDirty] = useState<ReadonlySet<string>>(() => new Set());
  const hasDrafts = dirty.size > 0;
  const blocker = useBlocker(
    useCallback(
      ({ currentLocation, nextLocation }) =>
        hasDrafts &&
        nextLocation.pathname !== "/login" &&
        currentLocation.pathname !== nextLocation.pathname,
      [hasDrafts],
    ),
  );

  useEffect(() => {
    if (!hasDrafts) return;
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [hasDrafts]);

  return (
    <Drafts.Provider value={{ dirty, setDirty }}>
      {children}
      <Modal
        open={blocker.state === "blocked"}
        onClose={() => blocker.reset?.()}
        width="sm"
        described
        lazy
      >
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              Leave {title}?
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

export function useSettingsDraft(id: string, dirty: boolean) {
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
}

export function useHasSettingsDraft(id: string) {
  return useContext(Drafts)?.dirty.has(id) ?? false;
}
