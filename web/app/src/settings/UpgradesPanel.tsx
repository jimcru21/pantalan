import { useUpgrade } from "@/api/upgrade";
import { Facts, Panel } from "@/components/panel";

/** The running Release, and whether this install can Upgrade. */
export function UpgradesPanel() {
  const upgrade = useUpgrade().data;
  return (
    <Panel title="Upgrades">
      {upgrade && (
        <>
          <Facts facts={[["Running", <span className="font-mono">{upgrade.running}</span>]]} />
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
