package httpapi

// The streams' named events and what their done events can say. tygo
// generates these for the SPA (web/app/src/api/generated/httpapi.ts), so
// renaming one here breaks the SPA's type check instead of its streams.

// StreamEvent names a Server-Sent Event of a stream. A log's output
// itself comes in unnamed "message" events.
type StreamEvent string

const (
	// StreamOmitted comes first when a Deployment Log stream skipped the
	// start of the log; its data is how many bytes it left out.
	StreamOmitted StreamEvent = "omitted"
	// StreamDone ends a stream for good: the browser must not reconnect.
	// Its data is a Deployment Log's final Deployment status, or one of
	// the StreamEnd reasons.
	StreamDone StreamEvent = "done"
	// NotificationsChanged is the Notification stream's only event, with
	// no meaningful data: a Notification was recorded or all were marked
	// seen, so the Notifications are worth reading again.
	NotificationsChanged StreamEvent = "changed"
)

// StreamEnd is a done event's data when a stream ends for a reason other
// than its Deployment finishing.
type StreamEnd string

const (
	// AppLogReplaced: a new Deployment replaced the container the App Log
	// was following.
	AppLogReplaced StreamEnd = "replaced"
	// AppLogNoLiveDeployment: the App has no live Deployment, so its App
	// Log has no container to follow.
	AppLogNoLiveDeployment StreamEnd = "no-live-deployment"
	// DeploymentLogDeleted: the Deployment was deleted, with its App,
	// while its Deployment Log streamed.
	DeploymentLogDeleted StreamEnd = "deleted"
	// AppLogStopped: the Admin stopped the App, so its container writes
	// no more until it is started.
	AppLogStopped StreamEnd = "stopped"
	// DatabaseLogStopped: the Database is stopped or failed (or deleted),
	// so its container writes no more.
	DatabaseLogStopped StreamEnd = "stopped"
	// NodeSetupReady: the Node's setup finished and the Node is ready.
	NodeSetupReady StreamEnd = "ready"
	// NodeSetupFailed: the Node's setup failed, and the Node is gone.
	NodeSetupFailed StreamEnd = "failed"
)

// LogReplay is how much of a log a stream's first connect replays: a
// Deployment Log's last 256 KiB, so a noisy build loads fast. The SPA
// keeps no more than this of any log on screen.
const LogReplay = 256 << 10

// message is the unnamed event that carries a log's output.
const message StreamEvent = ""
