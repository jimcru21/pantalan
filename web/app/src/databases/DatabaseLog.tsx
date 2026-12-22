// The Database Log on a Database's page: what its current container
// writes, followed live from its last 200 lines.
import { useEffect, useRef, type ReactNode } from "react";
import { DatabaseRunning, DatabaseStarting } from "@/api/generated/domain";
import { type Database, DatabaseLogStopped } from "@/api/generated/httpapi";
import { databasePaths } from "@/api/paths";
import { useIsLogStreamOpen, useLogStream, useRestartLogStream } from "@/api/streams";
import { Panel } from "@/components/panel";
import { LogView } from "@/logs/LogView";

/**
 * Follows the Database Log of db. The server ends it once db is stopped
 * or failed; when db starts again, the log follows the new container.
 * `action` sits in its header; `logClass` sizes the log box.
 */
export function DatabaseLog({
  db,
  action,
  logClass,
}: {
  db: Database;
  action?: ReactNode;
  logClass?: string;
}) {
  const url = databasePaths.logStream(db.id);
  const stream = useLogStream(url);
  const isStreamOpen = useIsLogStreamOpen(url);
  const followAgain = useRestartLogStream(url);
  const ended = stream.state === "done" ? stream.done : undefined;

  // Follow again on a start, not merely while running: the stream ends
  // just before the page learns of a stop.
  const runs = db.state === DatabaseStarting || db.state === DatabaseRunning;
  const ran = useRef(runs);
  useEffect(() => {
    const started = runs && !ran.current;
    ran.current = runs;
    if (started && ended === DatabaseLogStopped) followAgain();
  }, [runs, ended, followAgain]);

  return (
    <Panel title="Database Log" action={action}>
      <LogView
        key={db.id}
        stream={stream}
        isStreamOpen={isStreamOpen}
        label="Database Log"
        className={logClass}
        end={
          ended === DatabaseLogStopped
            ? "The Database isn't running, so its log ends here. Start it to follow it again."
            : undefined
        }
      />
    </Panel>
  );
}
