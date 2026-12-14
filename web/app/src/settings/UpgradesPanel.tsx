import type { ReactNode } from "react";
import { useCheckReleases, useUpgrade } from "@/api/upgrade";
import { buttonClass } from "@/components/form";
import { Facts, Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { Time } from "@/components/time";

/** The running Release, the newest one and when Pantalan last checked. */
export function UpgradesPanel() {
  const upgrade = useUpgrade().data;
  const check = useCheckReleases();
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
            ]}
          />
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
        </>
      )}
    </Panel>
  );
}
