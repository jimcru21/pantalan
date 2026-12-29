import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router";
import type { RecoveryState } from "@/api/generated/domain";
import {
  RecoveryActivate,
  RecoveryComplete,
  RecoveryConfirmPublicIP,
  RecoveryFenceOriginal,
  RecoveryReviewAccess,
} from "@/api/generated/service";
import { refreshRecovery, useRecovery, useRecoveryDecision } from "@/api/recovery";
import { errorsFor, Field, focusFieldOf, FormAlert, inputClass } from "@/components/form";
import { Panel } from "@/components/panel";
import { ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import { Input } from "@ui-sdk/react/input";
import { RecoveryActions } from "@/recovery/RecoveryActions";
import { RecoveryDomains } from "@/recovery/RecoveryDomains";
import { AppRecovery, DatabaseRecovery, RecoveryNodes, Rows } from "@/recovery/RecoveryInventory";
import { Page } from "@/shell/Page";

const body = "grid gap-3 p-4";
const guidance = "m-0 max-w-[72ch] text-muted-foreground";

export function RecoveryPage() {
  const query = useRecovery();
  const client = useQueryClient();
  const checklist = query.data?.checklist;
  const state = checklist?.state;
  const disabled = query.isError || !!state?.complete;
  const inventory = checklist?.inventory;
  const localPoint = checklist?.local_point;
  const canActivate = !!(
    state?.access_reviewed &&
    (localPoint || (state.original_fenced && state.public_ip))
  );
  return (
    <Page
      title="Recovery checklist"
      actions={
        checklist && (
          <Button variant="secondary" onClick={() => refreshRecovery(client)}>
            Refresh inspection
          </Button>
        )
      }
    >
      <ReadError query={query} what="the recovery checklist" inline />
      {query.isPending && <Loading what="the recovery checklist" layout="panel" />}
      {query.data && !query.data.recovery_mode && (
        <p className={guidance}>
          This installation is not in Recovery Mode. Restoration starts from the installer on a
          clean Node, not from the Dashboard.
        </p>
      )}
      {checklist && state && inventory && (
        <>
          <p className={guidance}>
            Review what is actually running before bringing this installation back into service.
            {localPoint ? (
              <>
                Release <code className="font-mono">{checklist.restored_release}</code> was restored
                from Local recovery point <code className="font-mono">{localPoint}</code>. Newer
                Deployments and writes can still exist on the Nodes. Pantalan will not replace
                surviving workloads to match restored records.
              </>
            ) : (
              "Restored records describe the Installation Backup, not current availability. Pantalan does not automatically relocate workloads or restore data."
            )}
          </p>
          <Panel title="Identity and access">
            <div className={body}>
              <p className="m-0 text-warn">{checklist.access_warning}</p>
              <p className={guidance}>
                Review the Admin account in <Link to="/settings/account">Account settings</Link>.
                Check <code className="font-mono">PANTALAN_ADMIN_TOKEN</code> in{" "}
                <code className="font-mono">/etc/pantalan/pantalan.env</code> on this Node. If the
                restored Token was revoked or exposed, replace it, restart Pantalan, and update
                authorized API clients before marking access reviewed. Verify Node trust. Old
                Dashboard sessions cannot sign in.
              </p>
              {localPoint ? (
                <p className={guidance}>
                  If the restored Admin password is no longer safe, rotate it in Account settings.
                  Review Database passwords, App secrets, registry credentials and Node keys
                  separately. Do not overwrite credentials still in use by surviving workloads.
                </p>
              ) : (
                <p className={guidance}>
                  Fence the original Node before activating: shut it down or isolate it from
                  traffic, agents and shared services. Pantalan cannot verify fencing for you.
                </p>
              )}
              {state.access_reviewed && (
                <p className="m-0" role="status">
                  Access review acknowledged.
                </p>
              )}
              {state.original_fenced && (
                <p className="m-0" role="status">
                  Original Node fencing acknowledged.
                </p>
              )}
              {(!state.access_reviewed || (!localPoint && !state.original_fenced)) && (
                <p className="m-0 font-semibold text-warn">Action required</p>
              )}
              <RecoveryActions
                disabled={disabled}
                actions={[
                  ...(!state.access_reviewed
                    ? [
                        {
                          action: RecoveryReviewAccess,
                          label: "Mark access reviewed",
                          attestation:
                            "Records that you have reviewed restored Admin access, Node trust, and external connections",
                        },
                      ]
                    : []),
                  ...(!localPoint && !state.original_fenced
                    ? [
                        {
                          action: RecoveryFenceOriginal,
                          label: "Acknowledge original Node is fenced",
                          attestation:
                            "Confirms that you have isolated the original Node from production",
                        },
                      ]
                    : []),
                ]}
              />
            </div>
          </Panel>
          <Panel title="Node connectivity">
            <div id="node-connectivity" className={body}>
              <p className={guidance}>
                If the Dashboard address changed, update only the{" "}
                <code className="font-mono">server=</code> endpoint in{" "}
                <code className="font-mono">/etc/pantalan/agent.conf</code> on each surviving added
                Node. Keep its secret and Dashboard key pin, then run{" "}
                <code className="font-mono">sudo systemctl restart pantalan-agent.service</code> on
                that Node and refresh this inspection.
              </p>
              <p className={guidance}>
                If the agent identity no longer matches, verify the surviving Node independently and
                re-enroll it after activation. Keep unverified Nodes blocked. An unavailable Node is
                not evidence that its workloads or data are missing.
              </p>
            </div>
            <RecoveryNodes
              inventory={inventory}
              state={state}
              disabled={disabled}
              restoredRelease={checklist.restored_release}
            />
          </Panel>
          <Panel title="Workloads and missing data">
            <div className={body}>
              <p className={guidance}>
                Resolve the observed workload or acknowledge the discrepancy and leave it blocked.
                Acknowledgement does not authorize recreation, a Deployment, or empty storage. Use
                the App's Backups tab to restore Volume data. Restore Database data separately, then
                refresh inspection.
              </p>
              {!inventory.apps.length && !inventory.databases.length && (
                <p className={guidance}>No Apps or Databases to review.</p>
              )}
            </div>
            {(!!inventory.apps.length || !!inventory.databases.length) && (
              <Rows>
                {inventory.apps.map((app) => (
                  <AppRecovery
                    key={app.app_id}
                    app={app}
                    state={state}
                    disabled={disabled}
                    local={!!localPoint}
                  />
                ))}
                {inventory.databases.map((database) => (
                  <DatabaseRecovery
                    key={database.database_id}
                    database={database}
                    state={state}
                    disabled={disabled}
                  />
                ))}
              </Rows>
            )}
          </Panel>
          <Panel title="Certificates and connections">
            <div className={body}>
              <p className="m-0 font-semibold" role="status">
                {state.access_reviewed
                  ? "External connection review acknowledged. Provider access is not verified by this checklist."
                  : "Action required: review external connections before marking access reviewed."}
              </p>
              <p className={guidance}>
                Review restored <Link to="/github-connections">GitHub connections</Link>, the{" "}
                <Link to="/settings#cloudflare">Cloudflare Connection</Link>, and the{" "}
                <Link to="/settings#backup-destination">S3 Backup destination</Link>. Restored
                credentials are not proof that the providers still accept them. Verify and revoke or
                update credentials at the provider as needed. After activation, use Replace token on
                the existing Cloudflare Connection if needed, then review DNS here. Replacing the
                token does not change DNS records in Recovery Mode.
              </p>
              <p className={guidance}>
                Certificate keys stay on their owning Nodes. Review each Domain below to verify its
                Certificate or request a replacement after DNS is reconciled.
              </p>
            </div>
          </Panel>
          <Panel title="Public IP and DNS">
            <div className={body}>
              <PublicIP
                key={state.public_ip}
                state={state}
                disabled={disabled}
                local={!!localPoint}
              />
              <p className={guidance}>
                Review the current records and proposed changes for each Domain. Pantalan will not
                replace conflicting records. If the replacement Node detects the wrong address, set{" "}
                <code className="font-mono">PANTALAN_PUBLIC_IP</code> in its service configuration
                and restart it in Recovery Mode.
              </p>
            </div>
            <RecoveryDomains checklist={checklist} disabled={disabled} />
          </Panel>
          <Panel title="Final activation">
            <div className={body}>
              {state.complete ? (
                <p className="m-0" role="status">
                  <strong>Recovery complete.</strong> Run{" "}
                  <code className="font-mono">sudo systemctl restart pantalan.service</code> on the
                  {localPoint ? "installation Node" : "replacement Node"} to resume normal
                  operation.
                  {localPoint && (
                    <>
                      {" "}
                      Automatic Upgrades stay suspended until you explicitly resume them under{" "}
                      <Link to="/settings#upgrades">Upgrades</Link>.
                    </>
                  )}
                </p>
              ) : (
                <>
                  {state.partially_complete && (
                    <div role="status" className="grid gap-1">
                      <p className="m-0 font-semibold">Partial completion saved.</p>
                      <p className={guidance}>
                        Unresolved resources remain blocked across restarts. Return to this
                        checklist after reconnecting Nodes, restoring data or correcting DNS, then
                        check completion again.
                      </p>
                    </div>
                  )}
                  {state.activated ? (
                    <p className="m-0">
                      Resolved resources are activated. Global automation remains suspended.
                    </p>
                  ) : (
                    <p className="m-0">
                      {canActivate
                        ? "Activate to allow reviewed resources to resume. Unresolved resources stay blocked."
                        : localPoint
                          ? "Action required: review the risk of revived credentials before activating."
                          : "Action required: review access, acknowledge fencing, and confirm the replacement Public IP before activating."}
                    </p>
                  )}
                  <p className={guidance}>
                    Check completion after resolving or acknowledging each discrepancy. If anything
                    remains acknowledged but unresolved, Pantalan saves partial completion without
                    releasing those resources. Scheduled Database Backups may resume for adopted
                    Databases whose observed identities still match; other automatic changes stay
                    suspended until full recovery.
                  </p>
                  <RecoveryActions
                    disabled={disabled}
                    actions={
                      state.activated
                        ? [
                            {
                              action: RecoveryComplete,
                              label: "Check completion",
                              disabled: !localPoint && !state.public_ip,
                            },
                          ]
                        : [
                            {
                              action: RecoveryActivate,
                              label: "Activate resolved resources",
                              attestation:
                                "Allows resolved resources to resume; unresolved resources stay blocked",
                              disabled: !canActivate,
                            },
                          ]
                    }
                  />
                </>
              )}
            </div>
          </Panel>
        </>
      )}
    </Page>
  );
}

function PublicIP({
  state,
  disabled,
  local,
}: {
  state: RecoveryState;
  disabled: boolean;
  local: boolean;
}) {
  const [ip, setIP] = useState(state.public_ip);
  const change = useRecoveryDecision();
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(change.error, ["public_ip"]);
  useEffect(() => focusFieldOf(form.current, change.error), [change.error]);
  return (
    <>
      <p className="m-0" role="status">
        {state.public_ip ? (
          <>
            Confirmed {local ? "" : "replacement "}Public IP:{" "}
            <code className="font-mono">{state.public_ip}</code>
          </>
        ) : (
          <strong className="text-warn">
            {local
              ? "Confirm the current Public IP before changing DNS or Certificates."
              : "Action required: confirm the replacement Public IP."}
          </strong>
        )}
      </p>
      {!state.complete && (
        <form
          ref={form}
          className="grid max-w-md gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            if (!disabled && !change.isPending && ip.trim() && ip.trim() !== state.public_ip)
              change.mutate({ action: RecoveryConfirmPublicIP, public_ip: ip.trim() });
          }}
        >
          {other && <FormAlert>{other}</FormAlert>}
          <Field
            label={local ? "Current Public IPv4" : "Replacement Public IPv4"}
            error={byField.public_ip}
          >
            {(control) => (
              <Input
                {...control}
                name="public_ip"
                className={inputClass}
                value={ip}
                onValueChange={(value) => {
                  if (change.error) change.reset();
                  setIP(value);
                }}
                required
                autoComplete="off"
                disabled={disabled || change.isPending}
              />
            )}
          </Field>
          <div>
            <Button
              type="submit"
              variant="secondary"
              disabled={disabled || change.isPending || !ip.trim() || ip.trim() === state.public_ip}
              data-agent-confirm="Confirms the replacement Node’s Public IPv4 address for recovery"
            >
              {change.isPending ? "Confirming…" : "Confirm Public IP"}
            </Button>
          </div>
          {state.public_ip && (
            <p className={guidance}>
              Changing the confirmed IP clears existing DNS and Certificate approvals.
            </p>
          )}
        </form>
      )}
    </>
  );
}
