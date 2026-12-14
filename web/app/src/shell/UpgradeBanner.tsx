import { useEffect, useState } from "react";
import { UpgradeIdle, UpgradeRunning, UpgradeWaiting } from "@/api/generated/domain";
import type { Upgrade, UpgradeWork } from "@/api/generated/httpapi";
import { useUpgrade } from "@/api/upgrade";
import { Release } from "@/components/release";
import { reloadPage } from "@/lib/reload";

// How long an Upgrade may run before the banner says it didn't finish.
const lateMs = 5 * 60_000;
const logCommand = "sudo tail -n 100 /var/log/pantalan-install.log";

/**
 * At the top of every page's content (Page) while an Upgrade is under
 * way: what it does now. It
 * reloads the page once Pantalan answers with another Release, and says
 * after lateMs of running without one that the Upgrade didn't finish.
 * Through the restart useUpgrade keeps its last answer, still running.
 */
export function UpgradeBanner() {
  const upgrade = useUpgrade().data;
  const state = upgrade?.state ?? UpgradeIdle;
  // The answer when the Upgrade began: the Release it moves from and to.
  const [began, setBegan] = useState<Upgrade>();
  const [late, setLate] = useState(false);
  const upgraded = !!began && !!upgrade && upgrade.running !== began.running;
  if (state !== UpgradeIdle && !began) setBegan(upgrade);
  // Over on the same Release: it failed, and the Upgrades panel says how.
  if (state === UpgradeIdle && began && !upgraded) {
    setBegan(undefined);
    setLate(false);
  }

  useEffect(() => {
    if (upgraded) reloadPage();
  }, [upgraded]);
  const running = state === UpgradeRunning;
  useEffect(() => {
    if (!running) return;
    const timer = setTimeout(() => setLate(true), lateMs);
    return () => clearTimeout(timer);
  }, [running]);

  if (state === UpgradeIdle || !began) return null;
  return (
    <div
      role="status"
      aria-label="Upgrade"
      className="grid gap-1 rounded-md bg-secondary px-4 py-3 text-meta [overflow-wrap:anywhere]"
    >
      {late ? (
        <>
          <p className="m-0 text-destructive">
            The Upgrade to <Release name={began.latest} /> didn't finish: Pantalan hasn't answered
            with it for 5 minutes. Over SSH, read the installer's log:
          </p>
          <code className="font-mono text-code">{logCommand}</code>
        </>
      ) : state === UpgradeWaiting && upgrade?.waiting_for ? (
        <p className="m-0">
          Waiting for {waitingFor(upgrade.waiting_for)} to end before upgrading.
        </p>
      ) : (
        <p className="m-0">
          Upgrading to <Release name={began.latest} />… the Dashboard restarts.
        </p>
      )}
    </div>
  );
}

/** What a waiting Upgrade waits for, like "1 build, 2 Backups and 1 restore". */
function waitingFor(work: UpgradeWork) {
  const parts = (
    [
      [work.builds, "build"],
      [work.backups, "Backup"],
      [work.restores, "restore"],
    ] as const
  )
    .filter(([n]) => n > 0)
    .map(([n, what]) => `${n} ${what}${n === 1 ? "" : "s"}`);
  return parts.length > 1 ? `${parts.slice(0, -1).join(", ")} and ${parts.at(-1)}` : parts[0];
}
