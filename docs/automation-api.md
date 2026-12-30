# Automation API v1

Use the Automation API to run Pantalan workflows with an Admin Token. The
[OpenAPI contract](openapi-v1.json) lists the supported methods and paths,
request and response formats, and operation-specific statuses. Each stable v1
Release publishes its exact contract as `openapi-v1.json`. Use the artifact
for the Release you run, and [verify the Release files](installation.md#verify-a-release).

The Dashboard shares `/api/v1` with scripts. Only operations listed under
`paths` in the contract are supported for automation. `x-pantalan-exclusions`
classifies the remaining operations as `dashboard-only` or `unsupported`, with
a reason. A route can accept an Admin Token without being part of the contract.
Adding or changing such an exclusion requires explicit maintainer review.
An implicit `HEAD` on a `GET` route, an automatic routing redirect, or a method
error does not add a separately supported operation.

## Authenticate a request

Send `Authorization: Bearer <Admin Token>` on each request. Use HTTPS with a
trusted certificate. Use a [Dashboard Domain](administration.md#dashboard-domain)
or configure your client to trust the [Dashboard certificate](administration.md#dashboard-certificate)
after verifying its fingerprint. Do not disable certificate verification in
automation. Keep the token in a secret store, out of URLs, shell history and
logs. See [Rotate the Admin Token](administration.md#rotate-the-admin-token)
for replacing it without signing the Admin out of the Dashboard.

A missing credential or invalid token on a protected operation returns `401`.
A nonempty `Authorization` header on an Automation API operation takes
precedence over any Dashboard session cookie; a bad header does not fall back
to the cookie. The Admin Token does not need a Dashboard session and does
not grant one. Dashboard sessions remain subject to Dashboard origin rules.
Signing in, managing a password or authenticator, and actions that require
interactive authorization still require their own Dashboard flow. For example,
the Database admin-tool redirect can accept a token, but the tool on the
separate port requires a signed-in Dashboard session.

## Handle responses and errors

Use the status and media type for the operation. Ordinary structured responses
are JSON. `204` has no body. Some operations return plain text, an attachment,
or a [Server-Sent Event stream](#follow-streams). A success response for accepted
background work does not mean that work has finished.

API handler errors use JSON with `error` for display, and may include `field`
(the request field involved) or a documented machine-readable `reason` or
other operation-specific data. Do not branch on `error` prose. Not every
error is JSON: credential failures and routing errors can be plain text.
Check the status before decoding the body. `400` means the input was rejected
and `409` means it conflicts with current state. For example, an invalid
Domain hostname gives `400` with `field: "hostname"`; a hostname already
assigned to another App gives `409` with the same field. Consult the
operation's responses for other statuses, such as `404` for a missing
resource, `502` for certain provider failures, and `503` for an unavailable
dependency.
[Recovery Mode](administration.md#restore-on-a-clean-node) can reject normal
mutations with `409` even with a valid token.

## Track Deployments and Database Backups

Create a Project, then create an App with that Project's ID. Use the App's ID
to queue a Deployment. A `202` returns the Deployment to track. Poll that
Deployment by ID or read its Deployment Log stream; a poll can skip intermediate
states. A failed replacement does not displace the previous live Deployment.
See the [API quick start](../README.md#through-the-api) for commands, and
[App deployment health checks](administration.md#app-deployment-health-checks)
for how a replacement becomes live. Updating App settings does not by itself
start a Deployment. Changes to a serving Domain apply to a live App without
a new Deployment. Volume changes apply on the next successful Deployment;
a failed Deployment does not delete the files of a Volume marked for removal.
Deleting an App is destructive, including its Volume files and Deployment
history, and is refused during a queued, building or starting Deployment.
A Project must be empty of Apps and Databases before it can be deleted.

For PostgreSQL or MariaDB, starting a Database Backup returns `201` with a
Backup record in state `running`. Poll the Backup list for that ID until it
reports `done` or `failed`. Download a completed local Backup as an attachment;
for a completed S3 Backup, retrieve the object from its bucket using its saved
coordinates. The HTTP download is not an S3 proxy. A restore returns `202`;
poll the Database while `activity` is `restoring`, then check `restore_error`.
Pantalan takes a safety Backup before replacing the data. A successful deletion
of a Backup returns `204`; a running Backup cannot be deleted. For an S3
Backup, deleting the record does not delete the object in the bucket. Redis
does not support this Backup lifecycle. See [Database Backup destination](administration.md#database-backup-destination)
and [Restore a Database Backup from S3](administration.md#restore-a-database-backup-from-s3).

Installation Backups are separate from Database Backups. For the API trust,
submission, and status workflow, see [Verification receipts](administration.md#submit-a-verification-receipt).

## Page through Node inventory

The `/api/v1/node/containers` and `/api/v1/node/images` reads return an array
if `page` is omitted. When you send `page`, they return up to 25 items per page
with a filtered `total`. Pages start at 1. Asking past the end returns the
last page, or page 1 when nothing matches. Search ignores case, and sort
ties use ascending ID. Use the actual `page` in the response: the requested
page number is not necessarily the one returned.

## Follow streams

Open a stream with the Admin Token and parse the SSE framing, not network
chunks. The response is `200` with `Content-Type: text/event-stream`. The
server sends a reconnect hint (`retry: 2000`, in milliseconds). Log text
arrives in unnamed `message` events, with ANSI escapes removed and line
endings normalized. Do not treat log text as HTML. Ignore unrecognized event
names. A log's `done` event has no ID: handle its data, then stop reconnecting
for that log. The stream can also close without `done`, for example when the
connection drops or the service shuts down. For a retry, send the last
processed event ID unchanged as `Last-Event-ID` when the stream supports it.
Errors before the stream opens are HTTP responses; after `200`, the stream
cannot change that status. The Admin Token is checked when opening or reopening
a stream, not continuously on an open connection.

### Deployment Log

Without a cursor, the stream starts with the latest 256 KiB of available log
output, starting at a line boundary when possible. If it skips the beginning,
it sends `omitted` first. The event data and ID are both the decimal number
of raw bytes skipped. A `message` can contain several lines. Its ID is the
decimal byte offset in the raw log just after the chunk, not a length you can
compute from the cleaned text.

With `Last-Event-ID`, reading resumes at that raw offset in the same log. A
malformed or negative offset returns `400` before streaming. An offset past
the available end is clamped to the end when the log is opened; a missing
Deployment returns `404`, not an empty replay. A queued Deployment can have no
output yet. After the final output, `done` carries the recorded Deployment
status (`live`, `failed`, `cancelled`, or `superseded` if already replaced),
or `deleted` if it disappears while the stream is open. The App-scoped plain
text Log is cleaned like the stream. The older `GET /api/v1/deployments/{id}/logs`
returns the original log bytes, including terminal escapes and line endings.

### App Log

Without a cursor, the stream starts with up to the last 200 lines of the
live Deployment's container, then follows stdout and stderr. An ID is
`<deployment-id>@<unix-nanoseconds>`; replay uses retained container output
after the saved timestamp. A malformed cursor returns `400`. A cursor from
a Deployment that is no longer live ends with `done` / `replaced`; open a new
stream **without** the old cursor to follow its replacement. A stream
already following the old Deployment also ends with `replaced` when it is
superseded. With no live Deployment and no cursor, the stream ends with
`no-live-deployment`. An App deleted during a stream can also end that way;
an App already missing at request time returns `404`. An App stopped by the
Admin ends with `stopped` after available output. An automatic restart of the
same live Deployment can continue the stream.

### Database Log

Without a cursor, the stream starts with up to the last 200 lines of the
current container, then follows stdout and stderr. An ID is a positive Unix
timestamp in nanoseconds. `Last-Event-ID` requests retained output after that
time; a malformed or nonpositive value returns `400`. The ID has no container
identity. There is no separate stale-cursor error: an old timestamp can only
read what the container still has. The stream can follow a replacement
container while the Database is starting or running. After available output,
`done` / `stopped` covers stopping, failure or deletion during the stream. A
Database already missing at request time returns `404`.

Neither container log is a durable replay journal. Rotation, container
replacement and lines with the same timestamp can leave gaps on reconnect.
Do not treat their cursors as Deployment Log byte offsets.

### Node setup and Notifications

The Node setup Log uses the Deployment Log's initial history, `omitted`
event and byte-offset rules, including `400` for a malformed or negative
offset and clamping past the end. There must already be a setup Log to
open it. Reuse an offset only for the same setup attempt. `done` carries
`ready` or `failed`.

The Notification stream sends `changed` with no meaningful data or ID. It
sends no initial history, supports no cursor replay, and has no terminal
event. Read the Notification list or unseen count on each connect and after
`changed`; several changes can share one signal.

## Compatibility and deprecation

Across v1.x, supported operations preserve their methods, paths,
authentication, documented statuses, accepted inputs, requiredness, defaults,
response types and presence, machine-readable errors and reasons, side effects,
and stream behavior. Human-readable error prose is not stable. Documented enums
are closed unless explicitly declared open with a fallback rule.

A v1.x Release can add operations, optional inputs that preserve existing
defaults, extra response fields, or SSE events that older clients can ignore.
Clients must accept unknown response fields and ignore such events. An existing
client must not need a new request field or new event to complete its workflow.

Deprecations are marked in OpenAPI, documentation and Release notes, with a
replacement or an explanation. Deprecated behavior remains supported throughout
v1.x. Removal requires a new major Release; there is no separate calendar
deadline.

Only an urgent security fix with no compatible alternative can break v1.x.
It requires explicit maintainer approval, the smallest necessary change, a
security notice and migration guidance. Any compatibility gate exception
must be a targeted change tied to that approved fix and notice, not a bypass
of the gate.

Maintainers can run `make api-contract` to validate the specification, check
the compatibility rules, and run focused HTTP tests without looking up any
published Releases. The pull request
and Release gates also check compatibility against the latest published
stable v1 contract once one exists. A required baseline that cannot be found
blocks the gate.

See [Migrate automation from v0.22.0 to v1](automation-api-migration.md) if you
are upgrading from the supported v0.x baseline.
