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
import { useBlocker, useOutletContext } from "react-router";
import { Modal } from "@/components/dialog";
import { buttonClass } from "@/components/form";
import type { RegisterSignOutGuard } from "@/shell/Shell";

const recoveryCodesDraft = {
  rotating: "rotating-recovery-codes",
  unsaved: "unsaved-recovery-codes",
};

const Drafts = createContext<{
  dirty: ReadonlySet<string>;
  setDirty: Dispatch<SetStateAction<ReadonlySet<string>>>;
} | null>(null);

export function SettingsDraftGuard({ title, children }: { title: string; children: ReactNode }) {
  const [dirty, setDirty] = useState<ReadonlySet<string>>(() => new Set());
  const hasDrafts = dirty.size > 0;
  const hasUnsavedCodes = dirty.has(recoveryCodesDraft.unsaved);
  const rotatingCodes = dirty.has(recoveryCodesDraft.rotating);
  const protectCodes = rotatingCodes || hasUnsavedCodes;
  const registerSignOutGuard = useOutletContext<RegisterSignOutGuard | null>();
  const [confirmSignOut, setConfirmSignOut] = useState<(() => void) | null>(null);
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

  useEffect(() => {
    if (!protectCodes) return;
    return registerSignOutGuard?.((signOut) => setConfirmSignOut(() => signOut));
  }, [protectCodes, registerSignOutGuard]);

  return (
    <Drafts.Provider value={{ dirty, setDirty }}>
      {children}
      <Modal
        open={blocker.state === "blocked" || confirmSignOut !== null}
        onClose={() => {
          blocker.reset?.();
          setConfirmSignOut(null);
        }}
        width="sm"
        described
        lazy
      >
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              {confirmSignOut ? "Sign out?" : `Leave ${title}?`}
            </h2>
            <p id={descriptionId} className="m-0 text-meta">
              {rotatingCodes ? (
                "New recovery codes are being generated. Stay on this page so you can save them."
              ) : hasUnsavedCodes ? (
                <>
                  Your previous recovery codes are already invalid. If you leave, you can’t view
                  these new codes again.
                  {dirty.size > 1 && " Other unsaved changes will also be discarded."}
                </>
              ) : (
                "Changes you haven’t saved will be discarded."
              )}
            </p>
            <div className="flex flex-wrap justify-end gap-2">
              <button type="button" className={buttonClass.primary} onClick={close}>
                {rotatingCodes
                  ? "Stay on Account"
                  : hasUnsavedCodes
                    ? "Keep saving codes"
                    : "Keep editing"}
              </button>
              {!rotatingCodes && (
                <button
                  type="button"
                  className={buttonClass.secondary}
                  onClick={() => {
                    if (confirmSignOut) confirmSignOut();
                    else blocker.proceed?.();
                    close();
                  }}
                >
                  {confirmSignOut
                    ? "Sign out without saving"
                    : hasUnsavedCodes
                      ? "Leave without saving"
                      : "Discard and leave"}
                </button>
              )}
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

export function useRecoveryCodesDraft(status: keyof typeof recoveryCodesDraft | undefined) {
  useSettingsDraft(recoveryCodesDraft.rotating, status === "rotating");
  useSettingsDraft(recoveryCodesDraft.unsaved, status === "unsaved");
}

export function useHasSettingsDraft(id: string) {
  return useContext(Drafts)?.dirty.has(id) ?? false;
}
