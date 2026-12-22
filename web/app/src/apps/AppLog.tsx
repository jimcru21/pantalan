// The App Log on an App's page: what its live container prints, followed
// live from its last 200 lines.
import { useEffect, useRef, type ReactNode } from "react";
import { AppStateStopped } from "@/api/generated/domain";
import {
  type App,
  AppLogNoLiveDeployment,
  AppLogReplaced,
  AppLogStopped,
} from "@/api/generated/httpapi";
import { appPaths } from "@/api/paths";
import { useIsLogStreamOpen, useLogStream, useRestartLogStream } from "@/api/streams";
import { buttonClass } from "@/components/form";
import { Panel } from "@/components/panel";
import { LogView } from "@/logs/LogView";

/**
 * Follows the App Log of `app`. The stream closes when the page goes.
 * `liveID` is the live Deployment the page knows of: when the server said
 * there was none and one goes live, the log follows it. The server ends
 * it once the App is stopped; when it starts again, the log follows it.
 * `action` sits in its header; `logClass` sizes the log box.
 */
export function AppLog({
  app,
  liveID,
  action,
  logClass,
}: {
  app: App;
  liveID?: string;
  action?: ReactNode;
  logClass?: string;
}) {
  const url = appPaths.appLogStream(app.id);
  const stream = useLogStream(url);
  const isStreamOpen = useIsLogStreamOpen(url);
  const followAgain = useRestartLogStream(url);
  const ended = stream.state === "done" ? stream.done : undefined;

  const knownLive = useRef(liveID);
  useEffect(() => {
    const wentLive = liveID !== undefined && liveID !== knownLive.current;
    knownLive.current = liveID;
    if (wentLive && ended === AppLogNoLiveDeployment) followAgain();
  }, [liveID, ended, followAgain]);

  // Follow again on a start, not merely while running: the stream ends
  // just before the page learns of a stop.
  const runs = app.state !== AppStateStopped;
  const ran = useRef(runs);
  useEffect(() => {
    const started = runs && !ran.current;
    ran.current = runs;
    if (started && ended === AppLogStopped) followAgain();
  }, [runs, ended, followAgain]);

  return (
    <Panel title="App Log" action={action}>
      <LogView
        key={app.id}
        stream={stream}
        isStreamOpen={isStreamOpen}
        label="App Log"
        className={logClass}
        end={
          ended === AppLogNoLiveDeployment ? (
            "No live Deployment, so nothing to follow. Deploy the App to see what it prints."
          ) : ended === AppLogStopped ? (
            "The App is stopped, so its log ends here. Start it to follow it again."
          ) : ended === AppLogReplaced ? (
            <span className="flex flex-wrap items-center gap-3">
              A new Deployment replaced the container this log was following.
              <button type="button" className={buttonClass.small} onClick={followAgain}>
                Follow the new Deployment
              </button>
            </span>
          ) : undefined
        }
      />
    </Panel>
  );
}
