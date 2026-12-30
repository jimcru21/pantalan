# Migrate automation from v0.22.0 to v1

The supported Upgrade baseline is [v0.22.0](https://github.com/jimcru21/pantalan/releases/tag/v0.22.0),
at commit [`edb36a30798d3deca1e140824cc0759e5002f973`](https://github.com/jimcru21/pantalan/tree/edb36a30798d3deca1e140824cc0759e5002f973).
This guide compares the tagged source, including operations that were not in
the README. v1.x compatibility does not apply retroactively to v0.x. For the
operator preflight, including verifying the Release and preparing a fresh
Verification receipt **on v0.22.0 before the Upgrade**, follow
[Prepare and validate an Upgrade](installation.md#prepare-and-validate-an-upgrade).
After the Upgrade, capture and verify a new Installation Backup from v1.
A receipt for the v0.22.0 capture cannot serve as verification of the new Release.

## Check the operations your scripts use

Compare your scripts' methods and paths with the [v1 OpenAPI contract](openapi-v1.json).
The [v0.22.0 router](https://github.com/jimcru21/pantalan/blob/edb36a30798d3deca1e140824cc0759e5002f973/internal/httpapi/server.go)
already registered verification, recovery, backup and other paths beyond the
old README list. Their absence from that list does not make them new or
removed. The `/api/v1` prefix and `Authorization: Bearer <Admin Token>` stay
the same. The source comparison found no removed or renamed Admin Token
handlers and no new required input for the supported handlers. In particular,
the Project → App → Deployment workflow, Database Backup requests,
Deployment/App/Database stream cursors, and v1 signed Verification receipts
keep their existing wire formats. The older `GET /api/v1/deployments/{id}/logs`
still returns raw bytes.

If a script uses an entry under `x-pantalan-exclusions`, migrate it even if
its request still works. These classifications do not remove routes or add
privileges. Use these alternatives for the token-accessible Dashboard helpers:

| v0.22.0 call | v1 alternative |
| --- | --- |
| `POST /api/v1/github-connections/manifests` or `POST /api/v1/github-connections` | Create the GitHub Connection once in the Dashboard. Continue listing connections, repositories and branches through the supported API. |
| `GET /api/v1/databases/{id}/admin-tool` | Open the tool from a signed-in Dashboard for interactive work. For scripts, use `GET /api/v1/databases/{id}/connection` and a Database client on the appropriate network. The redirect never gave the Admin Token access to the tool itself. |
| `POST /api/v1/installation-backup-keys` or `POST /api/v1/installation-backup-keys/confirm` | Use [Installation Backup keys](administration.md#installation-backup-keys) to prepare and safeguard a Recovery Kit. Continue to read key status or automate [independent verification and signed receipt submission](administration.md#submit-a-verification-receipt). |
| `POST /api/v1/internal-name-preview` | Read the Internal name returned on the actual resource. For a preview before creation, use the Dashboard rather than predicting the name in a script. |

## Stop signing in from scripts

In [v0.22.0](https://github.com/jimcru21/pantalan/blob/edb36a30798d3deca1e140824cc0759e5002f973/internal/httpapi/sessions.go),
`POST /api/v1/sessions` with `{"username":"…","password":"…"}` returned
`204` and a Dashboard session cookie on password success. In v1, a sign-in
that needs a second step instead returns `202` with `challenge` and `next`
(`totp` or `enrollment`), without creating a session. Password-only sign-in
still returns `204` when two-factor sign-in is off and enrollment is not
required. The Dashboard session check adds `authenticator_enabled` to
`username`. Password change now needs `currentCode` when an authenticator is
active, in addition to `currentPassword` and `newPassword`; a missing or
invalid code can return `400` on `currentCode`. Sign-in and proof processing
can return `409` for a stale challenge or `503` if the authenticator is
unavailable. The Dashboard handles the enrollment and recovery steps. These
session endpoints are not Automation API operations.

Replace password sign-in and cookie-jar steps with
`Authorization: Bearer $PANTALAN_ADMIN_TOKEN` on supported operations, for
example `GET /api/v1/apps`. Do not send an Admin Token to the sign-in or
password-change endpoints: the v1 Dashboard proof handlers reject a nonempty
`Authorization` header with `401` on same-origin requests. If a workflow
needs a password change, SSH change, or interactive ban lift, have the Admin
perform it in the Dashboard. For lost access use the documented
[Node recovery commands](administration.md#lost-password-or-authenticator).
After restoring an Installation Backup or Local recovery point, do not reuse
a saved session cookie or rely on the old authenticator. Follow the Dashboard
prompt for enrollment on the recovering Node.

## Rotate the Admin Token without a service restart

v0.22.0 used the token captured at process startup. A change to installed
settings took effect when Pantalan restarted. v1 reads the installed token
from `/etc/pantalan/pantalan.env` on a systemd installation that has that file.
Use [`sudo pantalan admin rotate-token`](administration.md#rotate-the-admin-token),
then replace the credential in your clients' secret stores. There is no overlap:
new requests using the old token get `401` after rotation. Custom services
configured only through their startup environment still need an environment
change and restart. For a systemd installation, check that the service can
read the settings file; an unreadable or missing token in that file cannot be
replaced by the startup value when the file is in use.

## Accept Admin security Notifications

The [v0.22.0 Notification kinds](https://github.com/jimcru21/pantalan/blob/edb36a30798d3deca1e140824cc0759e5002f973/internal/domain/notification.go)
did not include `admin_security`. In v1, `GET /api/v1/notifications` can
return `"kind":"admin_security"` with an Admin subject. The unseen count
and `changed` stream signal include these Notifications. Add a branch to
handle or ignore this kind instead of rejecting the whole list or assuming
every Notification describes a failure. The configured Notification Webhook
can now also receive Admin security messages, and failed deliveries for
those messages are retried across restarts. Allow repeated deliveries and
do not parse the message text as an event code. See
[Admin security Notifications](administration.md#admin-security-notifications)
for which actions are recorded.

## Do not infer private peer reachability from placement success

The [v0.22.0 placement preflight](https://github.com/jimcru21/pantalan/blob/edb36a30798d3deca1e140824cc0759e5002f973/internal/service/private_apps.go)
could fail if a running peer in the Project was on a disconnected App Node.
In v1, an unreachable peer no longer blocks placing a workload on a reachable
Node. For example, a Database creation that previously failed preflight can
now return `201` and provision the Database on the selected Node. A connected
peer with a broken private path can still block placement. Assignments of the
existing workloads do not change, and requests to the disconnected peer
still fail until it reconnects. If your script relied on the placement error
as a connectivity check, inspect the peer's Node status and test the actual
private dependency separately.
