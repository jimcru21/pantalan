import { useEffect, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router";
import { ApiError, isUnreachable, request } from "@/api/client";
import {
  SSHAllowed,
  SSHApply,
  SSHAvailable,
  SSHChangeConfirmed,
  SSHChangePending,
  SSHChangeReverted,
  SSHChangeRollbackFailed,
  SSHConditional,
  SSHConfirm,
  SSHDisable,
  SSHDisabled,
  SSHKeyOnly,
  SSHRemoveRestriction,
  SSHRevert,
  SSHUnavailable,
  SSHUnverified,
  type SSHChangeAction,
  type SSHPolicy,
  type SSHRestriction,
  type SSHStatus,
} from "@/api/generated/domain";
import { useNodeSSHStatus } from "@/api/nodes";
import { nodePaths } from "@/api/paths";
import { Modal } from "@/components/dialog";
import { FormAlert } from "@/components/form";
import { Facts, Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { Button } from "@/components/ui/button";

const policyLabel: Record<SSHPolicy, string> = {
  [SSHAllowed]: "Allowed",
  [SSHDisabled]: "Disabled",
  [SSHKeyOnly]: "Key only",
  [SSHConditional]: "Varies or depends on sign-in method",
  [SSHUnverified]: "Could not verify",
};

type SSHAction = {
  action: SSHChangeAction;
  root?: SSHRestriction;
  password?: SSHRestriction;
  id?: string;
};

const sshActionId = "ssh-sign-in-action";

type SignInField = "password" | "root";

const signInReview = {
  password: {
    disable: "Disable password sign-in",
    remove: "Remove Pantalan’s password restriction",
    prerequisite: "Make sure you can sign in without a password before starting.",
  },
  root: {
    disable: "Disable direct root login",
    remove: "Remove Pantalan’s root restriction",
    prerequisite: "Make sure you can sign in as a non-root user before starting.",
  },
};

function TimeRemaining({ deadline }: { deadline: string }) {
  const end = Date.parse(deadline);
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1_000);
    return () => window.clearInterval(timer);
  }, []);
  const seconds = Math.ceil((end - now) / 1_000);
  return (
    <p className="m-0">
      <strong className="font-semibold tabular-nums">
        {seconds > 0
          ? `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")} left · `
          : "Time is up on this device · "}
      </strong>
      Confirm by <Deadline deadline={deadline} />.
    </p>
  );
}

function Deadline({ deadline }: { deadline: string }) {
  return <time dateTime={deadline}>{new Date(deadline).toLocaleTimeString()}</time>;
}

export function SSHSignInNotice({ nodeId, to }: { nodeId: string; to?: string }) {
  // The panel owns fetching; the header reads the same result.
  const { data, isError } = useNodeSSHStatus(nodeId, false);
  const change = !isError && data?.state === SSHAvailable ? data.change : undefined;
  const pending = change?.state === SSHChangePending;
  const needsAction = pending || change?.state === SSHChangeRollbackFailed;
  const label = needsAction && (
    <>
      {pending ? "SSH change needs confirmation" : "SSH rollback needs attention"}
      {pending && change.deadline && (
        <>
          {" "}
          by <Deadline deadline={change.deadline} />
        </>
      )}
    </>
  );
  return (
    <div role="status" className={needsAction ? "text-meta" : "sr-only"}>
      {label &&
        (to ? (
          <Link to={to} className="font-semibold">
            {label}
          </Link>
        ) : (
          <a href={`#${sshActionId}`} className="font-semibold">
            {label}
          </a>
        ))}
    </div>
  );
}

export function SSHStatusPanel({ nodeId }: { nodeId: string }) {
  const [review, setReview] = useState<{ field: SignInField; restriction: SSHRestriction }>();
  const reviewOpener = useRef<HTMLElement>(null);
  const status = useNodeSSHStatus(nodeId);
  const { data, isPending, isError } = status;
  const client = useQueryClient();
  const change = useMutation({
    mutationFn: ({ action, ...json }: SSHAction) =>
      request<void>(`${nodePaths.sshStatus(nodeId)}/${action}`, { method: "POST", json }),
    retry: false,
    onMutate: () => data?.change,
    onSettled: async (_result, err) => {
      if (err && (isUnreachable(err) || (err instanceof ApiError && err.status === 503))) {
        client.setQueryData<SSHStatus>(["nodes", nodeId, "ssh"], { state: SSHUnavailable });
      }
      await status.refetch();
    },
  });
  const submitted = change.isPending ? change.variables : undefined;
  const result = data?.change;
  const pending = result?.state === SSHChangePending;
  const failed = result?.state === SSHChangeRollbackFailed;
  const rootManaged = data?.root_managed;
  const passwordManaged = data?.password_managed;
  const canChangeRoot = rootManaged || (rootManaged === false && data?.root !== SSHDisabled);
  const canChangePassword =
    passwordManaged || (passwordManaged === false && data?.password !== SSHDisabled);
  const canApply = !pending && !failed && (canChangeRoot || canChangePassword);
  const refusal =
    change.error instanceof ApiError && change.error.status < 500 && change.error.status !== 408
      ? change.error.message
      : null;
  const action = change.variables?.action;
  const outcomeKnown =
    !isError &&
    data?.state === SSHAvailable &&
    result &&
    (action === SSHApply
      ? result.id !== change.context?.id
      : result.id === change.variables?.id && result.state !== change.context?.state);
  const uncertain = change.isError && !refusal && !outcomeKnown;
  const reviewAvailable =
    review &&
    canApply &&
    !uncertain &&
    (review.field === "root" ? canChangeRoot : canChangePassword) &&
    review.restriction ===
      ((review.field === "root" ? rootManaged : passwordManaged)
        ? SSHRemoveRestriction
        : SSHDisable);
  const checkStatus = async () => {
    const checked = await status.refetch({ cancelRefetch: false });
    if (uncertain && checked.isSuccess && checked.data.state === SSHAvailable) change.reset();
  };
  const check = (
    <Button variant="small" disabled={status.isFetching || change.isPending} onClick={checkStatus}>
      {status.isFetching && <Spinner />}
      Check status now
    </Button>
  );
  return (
    <Panel title="SSH sign-in settings">
      {data?.state === SSHAvailable && !isError ? (
        <>
          {pending && (
            <div className="grid gap-3 border-b border-hairline bg-warn-soft p-4 text-meta">
              <div id={sshActionId} tabIndex={-1} className="grid scroll-mt-4 gap-1" role="status">
                <p className="m-0 font-semibold text-warn">Temporary SSH sign-in change</p>
                <p className="m-0">
                  Keep your existing session open. Test a fresh SSH login using your usual client
                  before confirming. The Node reverts if you don’t confirm in time or it reboots.
                </p>
              </div>
              {result.deadline && (
                <TimeRemaining key={result.deadline} deadline={result.deadline} />
              )}
              {!uncertain && result.id && (
                <div className="flex flex-wrap gap-2">
                  <Button
                    disabled={change.isPending}
                    aria-busy={submitted?.action === SSHConfirm}
                    data-agent-confirm="Only confirm after the Admin has personally tested a fresh SSH login."
                    onClick={() => change.mutate({ action: SSHConfirm, id: result.id })}
                  >
                    {submitted?.action === SSHConfirm && <Spinner />}I tested a fresh login —
                    confirm
                  </Button>
                  <Button
                    variant="secondary"
                    disabled={change.isPending}
                    aria-busy={submitted?.action === SSHRevert}
                    onClick={() => change.mutate({ action: SSHRevert, id: result.id })}
                  >
                    {submitted?.action === SSHRevert && <Spinner />}Revert now
                  </Button>
                  <p className="m-0 basis-full text-muted-foreground">
                    If the fresh login fails, revert now.
                  </p>
                </div>
              )}
              <p className="m-0 text-muted-foreground">
                The sign-in policies below include the temporary, unconfirmed change.
              </p>
            </div>
          )}
          <Facts
            facts={[
              [
                "Listening ports",
                data.ports?.length ? (
                  <span className="font-mono text-code">{data.ports.join(", ")}</span>
                ) : data.ports ? (
                  "No SSH listeners found"
                ) : (
                  "Could not verify"
                ),
              ],
              ["Password sign-in", policyLabel[data.password ?? SSHUnverified]],
              ["Direct root login", policyLabel[data.root ?? SSHUnverified]],
            ]}
          />
          {(!pending || uncertain || refusal) && (
            <div className="grid gap-3 px-4 pb-4 text-meta">
              {failed ? (
                <div id={sshActionId} tabIndex={-1} className="scroll-mt-4">
                  <FormAlert>
                    SSH rollback failed. {result.reason} Keep any existing SSH session open. If
                    retrying doesn't restore access, use your server provider's console.
                  </FormAlert>
                </div>
              ) : (
                !pending && (
                  <>
                    {result?.state === SSHChangeConfirmed && (
                      <p role="status" className="m-0">
                        SSH sign-in change confirmed.
                      </p>
                    )}
                    {result?.state === SSHChangeReverted && (
                      <p role="status" className="m-0">
                        {result.reason ?? "Previous SSH sign-in settings restored."}
                      </p>
                    )}
                    <p className="m-0 text-muted-foreground">
                      {canApply
                        ? "Changes are temporary until you test a fresh SSH login and confirm."
                        : "Read-only. Sign-in settings are read from OpenSSH, not tested with an account."}
                    </p>
                  </>
                )
              )}
              {refusal && !failed && <FormAlert>{refusal}</FormAlert>}
              {uncertain ? (
                <div className="grid justify-items-start gap-2">
                  <FormAlert>
                    {action === SSHConfirm
                      ? "Couldn't verify that the SSH change was confirmed."
                      : action === SSHRevert
                        ? "Couldn't verify that the previous SSH settings were restored."
                        : "Couldn't verify that the SSH change was applied."}{" "}
                    Check the current settings before trying again.
                  </FormAlert>
                  {check}
                </div>
              ) : canApply ? (
                <div className="flex flex-wrap gap-2">
                  {(["password", "root"] as const).map((field) => {
                    if (!(field === "root" ? canChangeRoot : canChangePassword)) return null;
                    const managed = field === "root" ? rootManaged : passwordManaged;
                    return (
                      <Button
                        key={field}
                        variant="secondary"
                        disabled={change.isPending}
                        aria-busy={!!submitted?.[field]}
                        onClick={(event) => {
                          reviewOpener.current = event.currentTarget;
                          setReview({
                            field,
                            restriction: managed ? SSHRemoveRestriction : SSHDisable,
                          });
                        }}
                      >
                        {submitted?.[field] && <Spinner />}
                        {signInReview[field][managed ? "remove" : "disable"]}
                      </Button>
                    );
                  })}
                </div>
              ) : (
                failed &&
                result.id && (
                  <Button
                    variant="secondary"
                    className="justify-self-start"
                    disabled={change.isPending}
                    aria-busy={submitted?.action === SSHRevert}
                    onClick={() => change.mutate({ action: SSHRevert, id: result.id })}
                  >
                    {submitted?.action === SSHRevert && <Spinner />}
                    Try to revert again
                  </Button>
                )
              )}
            </div>
          )}
        </>
      ) : (
        <div className="grid justify-items-start gap-2 p-4 text-meta">
          <p role="status" className="m-0">
            {isPending
              ? "Reading SSH sign-in settings…"
              : uncertain
                ? "Couldn't verify the result of the SSH action or read the current settings."
                : "Couldn't read SSH sign-in settings."}
          </p>
          {!isPending && check}
        </div>
      )}
      <Modal
        open={!!review}
        onClose={() => {
          setReview(undefined);
          reviewOpener.current?.focus();
        }}
        width="sm"
        described
        lazy
      >
        {({ titleId, descriptionId, close }) =>
          review && (
            <div className="grid gap-4 p-5">
              <h2 id={titleId} className="m-0 text-sm font-semibold">
                {
                  signInReview[review.field][
                    review.restriction === SSHDisable ? "disable" : "remove"
                  ]
                }
                ?
              </h2>
              <div id={descriptionId} className="grid gap-2 text-meta">
                {review.restriction === SSHDisable && (
                  <p className="m-0">{signInReview[review.field].prerequisite}</p>
                )}
                <p className="m-0">
                  Keep your existing SSH session open. Once you start, test a fresh sign-in and
                  confirm within five minutes. If the test fails, choose Revert now. The Node
                  reverts automatically if you don’t confirm in time or it reboots.
                </p>
              </div>
              {(!reviewAvailable || isError || data?.state !== SSHAvailable) && (
                <FormAlert>
                  SSH settings changed or are unavailable. Close this review and check the current
                  settings.
                </FormAlert>
              )}
              <div className="flex flex-wrap justify-end gap-2">
                <Button variant="secondary" onClick={close}>
                  Cancel
                </Button>
                <Button
                  disabled={
                    !reviewAvailable || isError || data?.state !== SSHAvailable || change.isPending
                  }
                  data-agent-confirm={`Starts a temporary change to this Node’s SSH ${review.field === "root" ? "direct root login" : "password sign-in"} policy.`}
                  onClick={() => {
                    close();
                    change.mutate({ action: SSHApply, [review.field]: review.restriction });
                  }}
                >
                  Start temporary change
                </Button>
              </div>
            </div>
          )
        }
      </Modal>
    </Panel>
  );
}
