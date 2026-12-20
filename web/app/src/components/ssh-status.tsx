import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Button } from "@ui-sdk/react/button";
import { ApiError, isUnreachable, request } from "@/api/client";
import { type SSHPolicy, type SSHStatus } from "@/api/generated/domain";
import { useNodeSSHStatus } from "@/api/nodes";
import { nodePaths } from "@/api/paths";
import { buttonClass, FormAlert } from "@/components/form";
import { Facts, Panel } from "@/components/panel";

const policyLabel: Record<SSHPolicy, string> = {
  allowed: "Allowed",
  disabled: "Disabled",
  key_only: "Key only",
  conditional: "Varies or depends on sign-in method",
  unverified: "Could not verify",
};

type Restriction = "disable" | "remove_restriction";
type SSHAction =
  | ({ action: "apply" } & ({ root: Restriction } | { password: Restriction }))
  | { action: "confirm" | "revert"; id: string };

export function SSHStatusPanel({ nodeId }: { nodeId: string }) {
  const status = useNodeSSHStatus(nodeId);
  const { data, isPending, isError } = status;
  const client = useQueryClient();
  const change = useMutation({
    mutationFn: ({ action, ...json }: SSHAction) =>
      request<void>(`${nodePaths.sshStatus(nodeId)}/${action}`, { method: "POST", json }),
    retry: false,
    onSettled: async (_result, err) => {
      if (err && (isUnreachable(err) || (err instanceof ApiError && err.status === 503))) {
        client.setQueryData<SSHStatus>(["nodes", nodeId, "ssh"], { state: "unavailable" });
      }
      await status.refetch();
    },
  });
  const result = data?.change;
  const pending = result?.state === "pending";
  const failed = result?.state === "rollback_failed";
  const rootManaged = data?.root_managed;
  const passwordManaged = data?.password_managed;
  const canChangeRoot = rootManaged || (rootManaged === false && data?.root !== "disabled");
  const canChangePassword =
    passwordManaged || (passwordManaged === false && data?.password !== "disabled");
  const canApply = !pending && !failed && (canChangeRoot || canChangePassword);
  const refusal =
    change.error instanceof ApiError && change.error.status < 500 ? change.error.message : null;
  return (
    <Panel title="SSH sign-in settings">
      {data?.state === "available" && !isError ? (
        <>
          <Facts
            facts={[
              [
                "Listening ports",
                data.ports?.length ? (
                  <span className="font-mono">{data.ports.join(", ")}</span>
                ) : data.ports ? (
                  "No SSH listeners found"
                ) : (
                  "Could not verify"
                ),
              ],
              ["Password sign-in", policyLabel[data.password ?? "unverified"]],
              ["Direct root login", policyLabel[data.root ?? "unverified"]],
            ]}
          />
          <div className="grid gap-3 px-4 pb-4 text-meta">
            {pending ? (
              <div role="status" className="grid gap-1">
                <p className="m-0 font-semibold">Temporary SSH sign-in change</p>
                <p className="m-0">
                  Test a fresh SSH login using your usual client, then confirm here within five
                  minutes. Keep your existing session open. If the test fails, choose Revert now.
                </p>
                {result.deadline && (
                  <p className="m-0 text-muted-foreground">
                    Confirm by{" "}
                    <time dateTime={result.deadline}>
                      {new Date(result.deadline).toLocaleTimeString()}
                    </time>
                    . The Node reverts if you don’t confirm or if it reboots first.
                  </p>
                )}
              </div>
            ) : failed ? (
              <FormAlert>SSH rollback failed. {result.reason}</FormAlert>
            ) : (
              <>
                {result?.state === "confirmed" && (
                  <p role="status" className="m-0">
                    SSH sign-in change confirmed.
                  </p>
                )}
                {result?.state === "reverted" && (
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
            {canApply ? (
              <div className="flex flex-wrap gap-2">
                {canChangePassword && (
                  <Button
                    className={buttonClass.secondary}
                    disabled={change.isPending}
                    data-agent-confirm="Starts a temporary change to this Node’s SSH password sign-in policy."
                    onClick={() =>
                      change.mutate({
                        action: "apply",
                        password: passwordManaged ? "remove_restriction" : "disable",
                      })
                    }
                  >
                    {passwordManaged
                      ? "Remove Pantalan’s password restriction"
                      : "Disable password sign-in"}
                  </Button>
                )}
                {canChangeRoot && (
                  <Button
                    className={buttonClass.secondary}
                    disabled={change.isPending}
                    data-agent-confirm="Starts a temporary change to this Node’s direct root login policy."
                    onClick={() =>
                      change.mutate({
                        action: "apply",
                        root: rootManaged ? "remove_restriction" : "disable",
                      })
                    }
                  >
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
                      className={buttonClass.primary}
                      disabled={change.isPending}
                      data-agent-confirm="Only confirm after the Admin has personally tested a fresh SSH login."
                      onClick={() => change.mutate({ action: "confirm", id: result.id })}
                    >
                      I tested a fresh login — confirm
                    </Button>
                  )}
                  <Button
                    className={buttonClass.secondary}
                    disabled={change.isPending}
                    onClick={() => change.mutate({ action: "revert", id: result.id })}
                  >
                    {failed ? "Try to revert again" : "Revert now"}
                  </Button>
                </div>
              )
            )}
          </div>
        </>
      ) : (
        <p role="status" className="m-0 p-4">
          {isPending ? "Reading SSH sign-in settings…" : "Unavailable"}
        </p>
      )}
    </Panel>
  );
}
