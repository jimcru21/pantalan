import { useEffect, useState } from "react";
import type { Upgrade, UpgradeWork } from "@/api/generated/httpapi";
import { useUpgrade } from "@/api/upgrade";
import { reloadPage } from "@/lib/reload";

// How long an Upgrade may run before the banner says it didn't finish.
const lateMs = 5 * 60_000;
const logCommand = "sudo tail -n 100 /var/log/pantalan-install.log";

/**
 * On every page while an Upgrade is under way: what it does now. It
 * reloads the page once Pantalan answers with another Release, and says
 * after lateMs of running without one that the Upgrade didn't finish.
 * Through the restart useUpgrade keeps its last answer, still running.
 */
export function UpgradeBanner() {
  const upgrade = useUpgrade().data;
  const state = upgrade?.state ?? "idle";
  // The answer when the Upgrade began: the Release it moves from and to.
  const [began, setBegan] = useState<Upgrade>();
  const [late, setLate] = useState(false);
  const upgraded = !!began && !!upgrade && upgrade.running !== began.running;
  if (state !== "idle" && !began) setBegan(upgrade);
  // Over on the same Release: it failed, and the Upgrades panel says how.
  if (state === "idle" && began && !upgraded) {
    setBegan(undefined);
    setLate(false);
  }

  useEffect(() => {
    if (upgraded) reloadPage();
  }, [upgraded]);
  const running = state === "running";
  useEffect(() => {
    if (!running) return;
    const timer = setTimeout(() => setLate(true), lateMs);
    return () => clearTimeout(timer);
  }, [running]);

  if (state === "idle" || !began) return null;
  return (
    <div
      role="status"
      className="grid gap-1 border-b bg-secondary px-4 py-2.5 text-meta [overflow-wrap:anywhere]"
    >
      {late ? (
        <>
          <p className="m-0 text-destructive">
            The Upgrade to {began.latest} didn't finish: Pantalan hasn't answered with it for 5
            minutes. Over SSH, read the installer's log:
          </p>
          <code className="font-mono text-code">{logCommand}</code>
        </>
      ) : state === "waiting" && upgrade?.waiting_for ? (
        <p className="m-0">
          Waiting for {waitingFor(upgrade.waiting_for)} to end before upgrading.
        </p>
      ) : (
        <p className="m-0">Upgrading to {began.latest}… the Dashboard restarts.</p>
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
