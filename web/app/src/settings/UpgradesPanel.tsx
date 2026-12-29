import { useState, type ReactNode } from "react";
import { Link } from "react-router";
import { CantUpgradeDevel, CantUpgradeNoUnit, UpgradeIdle } from "@/api/generated/domain";
import type { Upgrade } from "@/api/generated/httpapi";
import {
  useCheckReleases,
  useRequestUpgrade,
  useResumeAutomaticUpgrades,
  useSetAutomaticUpgrades,
  useUpgrade,
} from "@/api/upgrade";
import { CopyButton } from "@/components/copy-button";
import { Dialog } from "@/components/dialog";
import { buttonClass, FormAlert } from "@/components/form";
import { Facts } from "@/components/panel";
import { Release } from "@/components/release";
import { Spinner } from "@/components/spinner";
import { Time } from "@/components/time";
import { Button } from "@/components/ui/button";
import { docs } from "@/lib/docs";
import { explainReleaseCheckError } from "@/lib/explain";
import { Reading, SettingsSection } from "@/settings/SettingsSection";

const releases = "https://github.com/jimcru21/pantalan/releases";
export function UpgradesPanel() {
  const query = useUpgrade();
  const upgrade = query.data;
  const check = useCheckReleases();
  const last = upgrade?.last_upgrade;
  const canCheck = !upgrade?.recovery_mode && upgrade?.cant_upgrade_reason !== CantUpgradeDevel;
  const canUpgrade =
    upgrade?.can_upgrade &&
    canCheck &&
    upgrade.newer &&
    !upgrade.blocker &&
    upgrade.state === UpgradeIdle;
  const installCommand =
    upgrade?.newer &&
    `curl -fL --max-time 120 -o install.sh ${releases}/download/${upgrade.latest}/install.sh && sudo sh install.sh`;
  const later = upgrade?.upgrade_path?.slice(1) ?? [];
  return (
    <SettingsSection
      id="upgrades"
      title="Upgrades"
      description={<p>The Release this Node runs and its supported Upgrade path.</p>}
      learn={{ href: docs.upgrades, label: "How Upgrades work" }}
      api="/api/v1/upgrade"
    >
      {!upgrade ? (
        <Reading query={query} what="the Upgrades" />
      ) : (
        <>
          <Facts
            facts={[
              ["Running", <Release name={upgrade.running} />],
              [
                "Next Upgrade",
                upgrade.path_error ??
                  (upgrade.newer ? (
                    <>
                      <Release name={upgrade.latest} /> available
                    </>
                  ) : upgrade.checked_at && !upgrade.check_error ? (
                    "Up to date"
                  ) : (
                    "Not checked yet"
                  )),
              ],
              ...(later.length > 0
                ? [
                    [
                      "Then",
                      later.map((release, i) => (
                        <span key={release}>
                          {i > 0 && ", "}
                          <Release name={release} />
                        </span>
                      )),
                    ] as [string, ReactNode],
                  ]
                : []),
              ...(upgrade.checked_at
                ? [["Last checked", <Time at={upgrade.checked_at} />] as [string, ReactNode]]
                : []),
              ...(last
                ? [
                    [
                      last.deferred ? "Upgrade deferred" : "Last Upgrade",
                      <>
                        <Release name={last.from} /> to <Release name={last.to || "?"} />,{" "}
                        {last.ok || last.deferred ? "" : "failed "}
                        <Time at={last.ended_at} />
                      </>,
                    ] as [string, ReactNode],
                  ]
                : []),
            ]}
          />
          {upgrade.blocker && !upgrade.path_error && (
            <div className="grid gap-1 border-t px-4 py-3 text-meta">
              <p className="m-0 font-medium">Verification receipt required</p>
              <p className="m-0">{upgrade.blocker.message}</p>
              <p className="m-0">
                Open{" "}
                <Link to="/settings#installation-backup-verification">
                  Installation Backup verification
                </Link>
                .
              </p>
            </div>
          )}
          {last?.deferred && last.error !== upgrade.blocker?.message && (
            <p className="m-0 border-t px-4 py-3 text-meta">{last.error}</p>
          )}
          {last && !last.ok && !last.deferred && (
            <div className="grid gap-2 border-t px-4 py-3 text-meta">
              <p className="m-0 font-medium text-destructive">
                The Upgrade to <Release name={last.to || "?"} /> failed
                {last.step ? ` at ${last.step}` : ""}. Nothing was rolled back.
              </p>
              <p className="m-0 font-mono text-code text-destructive [overflow-wrap:anywhere]">
                {last.error}
              </p>
              {last.log && (
                <>
                  <p className="m-0 text-muted-foreground">The end of the installer's output:</p>
                  <pre className="m-0 max-h-60 overflow-auto rounded-sm border bg-background px-3 py-2 font-mono text-code whitespace-pre-wrap">
                    {last.log}
                  </pre>
                </>
              )}
            </div>
          )}
          {upgrade.check_error && (
            <div className="grid gap-1 border-t px-4 py-3 text-meta text-destructive">
              <p className="m-0 font-medium">
                {explainReleaseCheckError(upgrade.check_error) ??
                  "Couldn't check for a newer Release."}
              </p>
              <p className="m-0 font-mono text-code [overflow-wrap:anywhere]">
                {upgrade.check_error}
              </p>
            </div>
          )}
          {upgrade.cant_upgrade_reason === CantUpgradeDevel && (
            <p className="m-0 border-t px-4 py-3 text-meta text-muted-foreground">
              Development build: can't be Upgraded.
            </p>
          )}
          {upgrade.cant_upgrade_reason === CantUpgradeNoUnit &&
            installCommand &&
            !upgrade.blocker && (
              <div className="grid gap-2 border-t px-4 py-3 text-meta">
                <p className="m-0 text-muted-foreground">
                  For this Upgrade, run the next Release's installer on the Node over SSH. It will
                  enable future Upgrades from the Dashboard.
                </p>
                <div className="flex items-start gap-2 rounded-sm border bg-background px-3 py-2">
                  <code className="min-w-0 flex-1 font-mono text-code [overflow-wrap:anywhere]">
                    {installCommand}
                  </code>
                  <CopyButton text={installCommand} />
                </div>
              </div>
            )}
          {(canUpgrade || canCheck) && (
            <div className="flex flex-wrap items-center gap-2 border-t px-4 py-3">
              {canUpgrade && (
                <UpgradeButton
                  upgrade={upgrade}
                  label={
                    last && !last.ok && !last.deferred && last.to === upgrade.latest
                      ? "Upgrade again"
                      : `Upgrade to ${upgrade.latest}`
                  }
                />
              )}
              {canCheck && (
                <button
                  type="button"
                  disabled={check.isPending}
                  onClick={() => check.mutate()}
                  className={buttonClass.secondary}
                >
                  {check.isPending && <Spinner />}
                  Check now
                </button>
              )}
              {check.isSuccess && !upgrade.check_error && !upgrade.path_error && (
                <p role="status" className="m-0 text-meta text-muted-foreground">
                  Checked just now:{" "}
                  {upgrade.newer ? (
                    <>
                      <Release name={upgrade.latest} /> is available.
                    </>
                  ) : (
                    "up to date."
                  )}
                </p>
              )}
              {check.error && (
                <p role="alert" className="m-0 text-meta text-destructive">
                  Couldn't check: {check.error.message}
                </p>
              )}
            </div>
          )}
          {(upgrade.can_upgrade || upgrade.suspended_reason) && (
            <AutomaticUpgrades upgrade={upgrade} />
          )}
        </>
      )}
    </SettingsSection>
  );
}

// The automatic Upgrades switch, saved as it flips.
function AutomaticUpgrades({ upgrade }: { upgrade: Upgrade }) {
  const save = useSetAutomaticUpgrades();
  const resume = useResumeAutomaticUpgrades();
  const {
    automatic,
    suspended_reason: reason,
    resume_pending: pending,
    recovery_mode: recovering,
  } = upgrade;
  return (
    <div className="grid gap-2 border-t px-4 py-3 text-meta">
      <label className="flex cursor-pointer items-center gap-2 max-sm:min-h-11">
        <input
          type="checkbox"
          role="switch"
          aria-describedby="automatic-upgrades-details"
          checked={automatic}
          disabled={save.isPending || !!reason || recovering}
          onChange={(e) => save.mutate({ automatic: e.target.checked })}
          className="relative h-4.5 w-8 shrink-0 cursor-pointer appearance-none rounded-full bg-muted-foreground/40 outline-none before:absolute before:top-0.5 before:left-0.5 before:size-3.5 before:rounded-full before:bg-card before:transition-transform checked:bg-primary checked:before:translate-x-3.5 focus-visible:ring-3 focus-visible:ring-ring disabled:cursor-default disabled:opacity-60 motion-reduce:before:transition-none"
        />
        Automatic Upgrades
      </label>
      {reason ? (
        <>
          <div id="automatic-upgrades-details" className="grid gap-1">
            <p className="m-0 font-semibold text-warn">Automatic Upgrades suspended</p>
            <p className="m-0 wrap-anywhere">{reason}</p>
            <p className="m-0 text-muted-foreground">
              {recovering ? (
                <>
                  Finish the <Link to="/recovery">Recovery checklist</Link> and restart Pantalan
                  before resuming.
                </>
              ) : (
                "Review the cause before resuming. Resumption keeps your saved on/off setting."
              )}
            </p>
          </div>
          {!recovering && upgrade.can_upgrade && (
            <div>
              <Button
                variant="secondary"
                disabled={!!pending || resume.isPending || upgrade.state !== UpgradeIdle}
                data-agent-confirm="Clear the automatic Upgrade suspension and return to the saved daily Upgrade setting"
                onClick={() => resume.mutate({ reason })}
              >
                Resume automatic Upgrades
              </Button>
            </div>
          )}
          {(pending || resume.isPending) && (
            <p role="status" className="m-0">
              Waiting for the Node to resume automatic Upgrades…
            </p>
          )}
          {resume.error && <FormAlert>{resume.error.message}</FormAlert>}
          {resume.isSuccess && !pending && (
            <FormAlert>
              The Node did not clear the suspension. Check the Upgrade service logs and try again.
            </FormAlert>
          )}
        </>
      ) : (
        <p id="automatic-upgrades-details" className="m-0 text-muted-foreground">
          Check daily and take the next eligible Upgrade step. For unattended Upgrades, store fresh
          Installation Backups off the Node, verify them independently and submit receipts. If a
          prerequisite is missing, Pantalan notifies you and keeps checking. An Upgrade restarts the
          Dashboard. If it fails, Pantalan suspends automatic Upgrades and does not roll back.
        </p>
      )}
      {(save.isPending || save.isSuccess) && (
        <p role="status" className="m-0 text-muted-foreground">
          {save.isPending
            ? "Saving…"
            : automatic
              ? "Automatic Upgrades on."
              : "Automatic Upgrades off."}
        </p>
      )}
      {save.error && <FormAlert>Couldn't save: {save.error.message}</FormAlert>}
    </div>
  );
}

// Upgrade, confirmed in a dialog that links the Release's changelog.
function UpgradeButton({ upgrade, label }: { upgrade: Upgrade; label: string }) {
  const request = useRequestUpgrade();
  const [release, setRelease] = useState(upgrade.latest);
  return (
    <Dialog
      label={label}
      openerClass={buttonClass.primary}
      width="md"
      described
      onOpen={() => {
        setRelease(upgrade.latest);
        request.reset();
      }}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Upgrade to <Release name={release} />?
          </h2>
          <div id={descriptionId} className="grid gap-2 text-meta">
            <p className="m-0">
              Pantalan runs <Release name={release} />
              's installer as root. The Dashboard restarts and reloads on its own. Nothing is rolled
              back if it fails.
            </p>
            <p className="m-0">
              Read{" "}
              <a href={`${releases}/tag/${release}`} target="_blank" rel="noreferrer">
                <Release name={release} />
                's changelog
              </a>{" "}
              first, and any "Upgrading from" steps in it.
            </p>
            <p className="m-0">
              An Installation Backup protects Pantalan's state, not Database contents or Volume
              files. Keep separate Database Backups and Volume Backups.
            </p>
          </div>
          {request.error && <FormAlert>Couldn't Upgrade: {request.error.message}</FormAlert>}
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              onClick={() => request.mutate(release, { onSuccess: close })}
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
