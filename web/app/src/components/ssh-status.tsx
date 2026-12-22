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
          <div className="grid gap-3 px-4 pb-4 text-meta">
            {pending ? (
              <div id={sshActionId} tabIndex={-1} role="status" className="grid scroll-mt-4 gap-1">
                <p className="m-0 font-semibold">Temporary SSH sign-in change</p>
                <p className="m-0">
                  Test a fresh SSH login using your usual client, then confirm here within five
                  minutes. Keep your existing session open. If the test fails, choose Revert now.
                </p>
                {result.deadline && (
                  <p className="m-0 text-muted-foreground">
                    Confirm by <Deadline deadline={result.deadline} />. The Node reverts if you
                    don’t confirm or if it reboots first.
                  </p>
                )}
              </div>
            ) : failed ? (
              <div id={sshActionId} tabIndex={-1} className="scroll-mt-4">
                <FormAlert>
                  SSH rollback failed. {result.reason} Keep any existing SSH session open. If
                  retrying doesn't restore access, use your server provider's console.
                </FormAlert>
              </div>
            ) : (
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
                  {canApply &&
                    passwordManaged === false &&
                    canChangePassword &&
                    " Before disabling password sign-in, make sure you can sign in without a password."}
                  {canApply &&
                    rootManaged === false &&
                    canChangeRoot &&
                    " Before disabling direct root login, make sure you can sign in as a non-root user."}
                </p>
              </>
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
                {canChangePassword && (
                  <Button
                    variant="secondary"
                    disabled={change.isPending}
                    aria-busy={!!submitted?.password}
                    data-agent-confirm="Starts a temporary change to this Node’s SSH password sign-in policy."
                    onClick={() =>
                      change.mutate({
                        action: SSHApply,
                        password: passwordManaged ? SSHRemoveRestriction : SSHDisable,
                      })
                    }
                  >
                    {submitted?.password && <Spinner />}
                    {passwordManaged
                      ? "Remove Pantalan’s password restriction"
                      : "Disable password sign-in"}
                  </Button>
                )}
                {canChangeRoot && (
                  <Button
                    variant="secondary"
                    disabled={change.isPending}
                    aria-busy={!!submitted?.root}
                    data-agent-confirm="Starts a temporary change to this Node’s direct root login policy."
                    onClick={() =>
                      change.mutate({
                        action: SSHApply,
                        root: rootManaged ? SSHRemoveRestriction : SSHDisable,
                      })
                    }
                  >
                    {submitted?.root && <Spinner />}
                    {rootManaged
                      ? "Remove Pantalan’s root restriction"
                      : "Disable direct root login"}
                  </Button>
                )}
              </div>
            ) : (
              (pending || failed) &&
              result.id && (
                <div className="flex flex-wrap gap-2">
                  {pending && (
                    <Button
                      disabled={change.isPending}
                      aria-busy={submitted?.action === SSHConfirm}
                      data-agent-confirm="Only confirm after the Admin has personally tested a fresh SSH login."
                      onClick={() => change.mutate({ action: SSHConfirm, id: result.id })}
                    >
                      {submitted?.action === SSHConfirm && <Spinner />}I tested a fresh login —
                      confirm
                    </Button>
                  )}
                  <Button
                    variant="secondary"
                    disabled={change.isPending}
                    aria-busy={submitted?.action === SSHRevert}
                    onClick={() => change.mutate({ action: SSHRevert, id: result.id })}
                  >
                    {submitted?.action === SSHRevert && <Spinner />}
                    {failed ? "Try to revert again" : "Revert now"}
                  </Button>
                </div>
              )
            )}
          </div>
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
    </Panel>
  );
}
