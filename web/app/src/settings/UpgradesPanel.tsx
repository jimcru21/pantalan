import type { ReactNode } from "react";
import type { Upgrade } from "@/api/generated/httpapi";
import { useCheckReleases, useRequestUpgrade, useUpgrade } from "@/api/upgrade";
import { CopyButton } from "@/components/copy-button";
import { Dialog } from "@/components/dialog";
import { buttonClass, FormAlert } from "@/components/form";
import { Facts, Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { Time } from "@/components/time";

const releases = "https://github.com/jimcru21/pantalan/releases";
// The one manual run of the installer that sets up the root runner's units.
const installCommand = `curl -fL --max-time 120 -o install.sh ${releases}/latest/download/install.sh && sudo sh install.sh`;

/**
 * The running Release, the newest one and when Pantalan last checked, the
 * last Upgrade, and Upgrade to the newest Release.
 */
export function UpgradesPanel() {
  const upgrade = useUpgrade().data;
  const check = useCheckReleases();
  const last = upgrade?.last_upgrade;
  return (
    <Panel
      title="Upgrades"
      action={
        upgrade?.can_upgrade && (
          <button
            type="button"
            disabled={check.isPending}
            onClick={() => check.mutate()}
            className={buttonClass.secondary}
          >
            {check.isPending && <Spinner className="mr-2" />}
            Check now
          </button>
        )
      }
    >
      {upgrade && (
        <>
          <Facts
            facts={[
              ["Running", <span className="font-mono">{upgrade.running}</span>],
              [
                "Newest",
                upgrade.latest ? (
                  <span className="font-mono">
                    {upgrade.newer
                      ? `${upgrade.latest} available`
                      : `${upgrade.latest}, up to date`}
                  </span>
                ) : (
                  "Not checked yet"
                ),
              ],
              ...(upgrade.checked_at
                ? [["Last checked", <Time at={upgrade.checked_at} />] as [string, ReactNode]]
                : []),
              ...(last
                ? [["Last Upgrade", <Time at={last.ended_at} />] as [string, ReactNode]]
                : []),
            ]}
          />
          {last && (
            <div className="grid gap-2 border-t px-4 py-3 text-meta">
              <p className={last.ok ? "m-0" : "m-0 text-destructive [overflow-wrap:anywhere]"}>
                {last.ok
                  ? `${last.from} to ${last.to}, done`
                  : `${last.from} to ${last.to || "?"} failed${last.step ? ` at ${last.step}` : ""}: ${last.error}`}
              </p>
              {!last.ok && last.log && (
                <pre className="m-0 max-h-60 overflow-auto rounded-sm border bg-background px-3 py-2 font-mono text-code whitespace-pre-wrap">
                  {last.log}
                </pre>
              )}
            </div>
          )}
          {upgrade.check_error && (
            <p className="m-0 border-t px-4 py-3 text-meta text-destructive [overflow-wrap:anywhere]">
              Couldn't check: {upgrade.check_error}
            </p>
          )}
          {upgrade.cant_upgrade_reason === "devel" && (
            <p className="m-0 border-t px-4 py-3 text-meta text-muted-foreground">
              Development build: can't be Upgraded.
            </p>
          )}
          {upgrade.cant_upgrade_reason === "no_unit" && (
            <div className="grid gap-2 border-t px-4 py-3 text-meta">
              <p className="m-0 text-muted-foreground">
                To Upgrade from the Dashboard, run the installer once on the Node, over SSH:
              </p>
              <div className="flex items-start gap-2 rounded-sm border bg-background px-3 py-2">
                <code className="min-w-0 flex-1 font-mono text-code [overflow-wrap:anywhere]">
                  {installCommand}
                </code>
                <CopyButton text={installCommand} />
              </div>
            </div>
          )}
          {upgrade.newer && upgrade.state === "idle" && (
            <div className="border-t px-4 py-3">
              <UpgradeButton
                upgrade={upgrade}
                label={
                  last && !last.ok && last.to === upgrade.latest
                    ? "Upgrade again"
                    : `Upgrade to ${upgrade.latest}`
                }
              />
            </div>
          )}
        </>
      )}
    </Panel>
  );
}

// Upgrade, confirmed in a dialog that links the Release's changelog.
function UpgradeButton({ upgrade, label }: { upgrade: Upgrade; label: string }) {
  const request = useRequestUpgrade();
  return (
    <Dialog
      label={label}
      openerClass={buttonClass.primary}
      width="md"
      described
      onOpen={() => request.reset()}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Upgrade to {upgrade.latest}?
          </h2>
          <div id={descriptionId} className="grid gap-2 text-meta">
            <p className="m-0">
              Pantalan runs {upgrade.latest}'s installer as root. The Dashboard restarts and reloads
              on its own. Nothing is rolled back if it fails.
            </p>
            <p className="m-0">
              Read{" "}
              <a
                href={`${releases}/tag/${upgrade.latest}`}
                target="_blank"
                rel="noreferrer"
                className="text-primary"
              >
                {upgrade.latest}'s changelog
              </a>{" "}
              first, and any "Upgrading from" steps in it.
            </p>
          </div>
          {request.error && <FormAlert>Couldn't Upgrade: {request.error.message}</FormAlert>}
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              onClick={() => request.mutate(undefined, { onSuccess: close })}
              disabled={request.isPending}
              className={buttonClass.primary}
            >
              {request.isPending && <Spinner />}
              Upgrade
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}
