// The App Log on an App's page: what its live container prints, followed
// live from its last 200 lines.
import { Input, InputClear, InputGroup } from "@ui-sdk/react/input";
import { memo, useCallback, useEffect, useRef, type ReactNode } from "react";
import { AppStateStopped } from "@/api/generated/domain";
import {
  type App,
  AppLogNoLiveDeployment,
  AppLogReplaced,
  AppLogStopped,
} from "@/api/generated/httpapi";
import { appPaths } from "@/api/paths";
import {
  useIsLogStreamOpen,
  useLogStream,
  useRestartLogStream,
  type LogStream,
} from "@/api/streams";
import { buttonClass, Field, inputClass } from "@/components/form";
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
  messageFilter,
}: {
  app: App;
  liveID?: string;
  action?: ReactNode;
  logClass?: string;
  messageFilter?: { text: string; setText: (text: string) => void };
}) {
  const url = appPaths.appLogStream(app.id);
  const stream = useLogStream(url, { appLog: true, formatted: !!messageFilter });
  const isStreamOpen = useIsLogStreamOpen(url);
  const followAgain = useRestartLogStream(url);
  const ended = stream.state === "done" ? stream.done : undefined;
  const filter = messageFilter?.text ?? "";
  const renderOutput = useCallback(
    (output: LogStream) => <AppLogRows output={output} filter={filter} />,
    [filter],
  );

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
      {messageFilter && (
        <div className="border-b px-4 py-3">
          <Field label="Filter messages" hint="Only filters loaded output.">
            {(control) => (
              <InputGroup className="flex items-center gap-2">
                <Input
                  {...control}
                  type="search"
                  value={filter}
                  onValueChange={messageFilter.setText}
                  className={`${inputClass} min-w-0 max-w-80 [&::-webkit-search-cancel-button]:hidden`}
                />
                <InputClear className={`${buttonClass.secondary} shrink-0`}>
                  Clear filter
                </InputClear>
              </InputGroup>
            )}
          </Field>
        </div>
      )}
      <LogView
        key={app.id}
        stream={stream}
        isStreamOpen={isStreamOpen}
        label="App Log"
        className={logClass}
        renderOutput={messageFilter ? renderOutput : undefined}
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

const AppLogRows = memo(function AppLogRows({
  output: { text, appLog },
  filter,
}: {
  output: LogStream;
  filter: string;
}) {
  if (!appLog) return text;
  const query = filter.toLowerCase();
  const rows: ReactNode[] = [];
  const fragments = appLog.ends.entries();
  let fragment = fragments.next();
  for (let start = 0; start < text.length && !fragment.done;) {
    // Docker can split one line across messages; use its first retained fragment's time.
    const cursor = fragment.value[1];
    const newline = text.indexOf("\n", start);
    const next = newline < 0 ? text.length : newline + 1;
    const message = text.slice(start, next);
    start = next;
    const end = appLog.offset + next;
    while (!fragment.done && fragment.value[0] <= end) fragment = fragments.next();
    if (query && !message.toLowerCase().includes(query)) continue;

    // The existing reconnect cursor is "<Deployment ID>@<Unix nanoseconds>".
    const nanos = cursor.slice(cursor.lastIndexOf("@") + 1);
    const millis = Number(nanos.slice(0, -6));
    const time = millis > 0 ? new Date(millis).toISOString() : undefined;
    const recorded = time?.replace("Z", `${nanos.slice(-6)}Z`);
    rows.push(
      <div key={end} className="grid sm:grid-cols-[24ch_minmax(0,1fr)] sm:gap-x-3">
        <time dateTime={recorded} title={recorded} className="text-log-muted">
          {time}
        </time>
        <span className="whitespace-pre-wrap [overflow-wrap:anywhere]">{message}</span>
      </div>,
    );
  }
  return rows.length ? rows : <p className="m-0 text-log-muted">No matches in loaded output.</p>;
});
