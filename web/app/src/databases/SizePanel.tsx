import { useState } from "react";
import { useChangeSize, useLinkedApps } from "@/api/databases";
import { DatabaseStarting, DatabaseStopped } from "@/api/generated/domain";
import type { Database } from "@/api/generated/httpapi";
import { useAppNodeCapacity } from "@/api/nodes";
import { Modal } from "@/components/dialog";
import { buttonClass, FormAlert } from "@/components/form";
import { Overcommit } from "@/components/overcommit";
import { Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { sizeLabel, sizes } from "@/databases/engines";
import { SizeChoices, sizeBytes } from "@/databases/NewDatabaseDialog";

/**
 * The Settings tab's Size cards. Picking another asks first: the
 * Database restarts in a new container (a short outage), its Linked Apps
 * are named, and shrinking notes the lower connection limit. With
 * Persistence off it says a change empties the Database. Refused while a
 * Backup or restore runs, and while the Database starts.
 */
export function SizePanel({ db }: { db: Database }) {
  const node = useAppNodeCapacity(db.node_id).data;
  const change = useChangeSize(db.id);
  const linked = useLinkedApps(db);
  const [picked, setPicked] = useState<string>();
  const connections = (size?: string) => sizes.find((s) => s.size === size)?.connections ?? 0;
  const fewer = connections(picked) < connections(db.size);

  return (
    <Panel title="Size">
      <div className="grid gap-2 p-4">
        <SizeChoices
          node={node}
          value={picked ?? db.size}
          disabled={!!db.activity || db.state === DatabaseStarting || change.isPending}
          onChange={(size) => {
            change.reset();
            setPicked(size);
          }}
        />
        {db.persistence === false && (
          <p className="m-0 text-meta text-muted-foreground">
            A change restarts and empties this Database.
          </p>
        )}
      </div>
      <Modal open={!!picked} onClose={() => setPicked(undefined)} width="md" described lazy>
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              Change the Size of {db.name} to {sizeLabel(picked ?? "")}?
            </h2>
            <div id={descriptionId} className="grid gap-2 text-meta">
              <p className="m-0">
                {db.state === DatabaseStopped
                  ? "It stays stopped, and starts at the new Size when you start it."
                  : "It restarts in a new container at the new Size: a short outage for the Apps using it."}
              </p>
              {fewer && (
                <p className="m-0">
                  It will accept at most {connections(picked)} connections, down from{" "}
                  {connections(db.size)}: check your Apps' connection pools.
                </p>
              )}
              <p className="m-0">
                Linked Apps:{" "}
                {linked === undefined
                  ? "–"
                  : linked.length === 0
                    ? "none"
                    : linked.map((a) => a.name).join(", ")}
              </p>
              <Overcommit node={node} bytes={sizeBytes(picked)} current={sizeBytes(db.size)} />
            </div>
            {change.error && (
              <FormAlert>Couldn't change the Size: {change.error.message}</FormAlert>
            )}
            <div className="flex justify-end gap-2">
              <button type="button" onClick={close} className={buttonClass.secondary}>
                Cancel
              </button>
              <button
                type="button"
                disabled={change.isPending}
                className={buttonClass.primary}
                onClick={() => change.mutate({ size: picked ?? "" }, { onSuccess: close })}
              >
                {change.isPending && <Spinner />}
                {change.isPending ? "Changing…" : "Change Size"}
              </button>
            </div>
          </div>
        )}
      </Modal>
    </Panel>
  );
}
