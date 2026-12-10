# Database admin tools: running pgAdmin 4 and phpMyAdmin on demand behind the Dashboard

Researched 2026-12-10 for issue #194 ("Open admin" for a Database).
Sources are primary: pgadmin.org docs and the pgadmin4 repo, docs.phpmyadmin.net and the phpmyadmin/docker repo, RFC 6265. Docs were read from each repo's default branch. Numbers in brackets point to the Sources list at the end.
Measurements were taken on this machine with Docker 29.10.1 (12 threads, AMD Ryzen 5 3600) against `dpage/pgadmin4:latest` (pgAdmin 4 v9.19) and `phpmyadmin:latest` (phpMyAdmin 5.2.3). Lines marked **Measured** come from those runs. Lines marked **Inferred** are my reasoning, not a quote or a test.

## Answer

**Both tools can do it. Run one admin container per Database, on the Database's Node, served at a sub-path of the Dashboard, opened in a new browser tab.**

- **pgAdmin 4:** desktop mode (`PGADMIN_CONFIG_SERVER_MODE=False`) with `PGADMIN_CONFIG_MASTER_PASSWORD_REQUIRED=False`, a `servers.json` naming the one Database, a pgpass file given through `PGPASS_FILE`, and `SCRIPT_NAME=/<sub-path>` in the container's environment. **Measured:** no login page, and the server connects with no password prompt.
- **phpMyAdmin:** the default (Apache) image with `PMA_HOST`, `PMA_ABSOLUTE_URI` and `auth_type = 'http'`, where Pantalan's proxy adds the `Authorization` header to every request. The container then holds no credentials. **Measured:** no login page with the header, 401 without it. The simpler variant, `PMA_USER` + `PMA_PASSWORD_FILE` (`auth_type = 'config'`), also works but leaves the container open to anyone who can reach it.

The facts that decide it:

1. **In the no-login modes, the tool itself checks nothing.** pgAdmin's desktop mode logs every visitor in as the one desktop user [PG6]. phpMyAdmin's config mode "does not require a user to log in ... This is by design but could allow any user to access your installation" [PM3]. So Pantalan's proxy is the only gate, and the container must be unreachable by any other path, Apps in the same Project included.
2. **The Dashboard session cookie only works at a sub-path.** It is `__Host-pantalan_session`: host-only, `Path=/`, `SameSite=Strict` (`internal/sessioncookie/sessioncookie.go`). A browser does not send it to a sub-host. And the Dashboard can be reached with no domain at all (`:8443`). A sub-host needs a second session and a domain; a sub-path needs neither.
3. **A sub-path shares the Dashboard's origin, and that is the main risk.** RFC 6265: "servers SHOULD NOT both run mutually distrusting services on different paths of the same host and use cookies to store security-sensitive information" [R1]. A script-injection bug in either tool would run with the Dashboard's origin. See "Sub-path or sub-host".
4. **pgAdmin is slow and heavy; phpMyAdmin is not.** **Measured:** pgAdmin takes about 43 s from a new container to the first HTTP 200, about 14 s when a stopped container is started again, and idles at about 230 MiB. phpMyAdmin takes about 0.35 s and idles at about 39 MiB.

## Comparison

| | pgAdmin 4 (`dpage/pgadmin4`) | phpMyAdmin (`phpmyadmin`) |
|---|---|---|
| No login screen | Desktop mode: `PGADMIN_CONFIG_SERVER_MODE=False` [PG2][PG6] | `auth_type` `config` (set by `PMA_USER`) or `http` with a proxy-added header [PM2][PM5] |
| Pre-set to one Database | `servers.json` at `PGADMIN_SERVER_JSON_FILE` [PG1][PG3] | `PMA_HOST`, `PMA_PORT` [PM1] |
| Password | Not in `servers.json` ("Password fields cannot be imported or exported" [PG3]). Use a pgpass file: `PGPASS_FILE` plus `"passfile"` in `ConnectionParameters` [PG1][PG2][PG3] | `PMA_PASSWORD` or `PMA_PASSWORD_FILE` [PM1][PM4]; or nothing in the container with `auth_type = 'http'` |
| Extra prompt to turn off | Master password: `MASTER_PASSWORD_REQUIRED=False` [PG4][PG5] | none |
| Sub-path | `SCRIPT_NAME` env, proxy keeps the prefix; or `X-Script-Name` header [PG1][PG7] | `PMA_ABSOLUTE_URI`, proxy strips the prefix [PM1][PM6] |
| Cookie path at a sub-path (**Measured**) | `Path=/db-admin/abc` with `SCRIPT_NAME` env; `Path=/` with only the header | `path=/db-admin/xyz/` (taken from `PMA_ABSOLUTE_URI`) |
| Framing header by default (**Measured**) | `X-Frame-Options: SAMEORIGIN` | `X-Frame-Options: DENY` |
| Listens on | 80; 8080 under `--cap-drop=ALL`; `PGADMIN_LISTEN_ADDRESS`/`PGADMIN_LISTEN_PORT` [PG1][PG2] | 80; `APACHE_PORT` [PM1] |
| First HTTP 200 (**Measured**) | 43.7 s, 43.3 s, 43.1 s new container; 14.3 s, 14.3 s restart of a stopped one | 0.35 s, 0.34 s |
| Idle memory after 30 s or more (**Measured**) | 228 to 231 MiB | 39 to 40 MiB (Apache); 9 MiB (`fpm-alpine`, not usable alone) |
| Image size on disk (**Measured**) | 627 MB | 821 MB (Apache); 244 MB (`fpm-alpine`) |

## pgAdmin 4

### Configuration that works (**Measured**)

```
PGADMIN_DEFAULT_EMAIL=unused@example.com     # still required by the entrypoint [PG2]
PGADMIN_DEFAULT_PASSWORD=<random>            # still required; never used in desktop mode
PGADMIN_CONFIG_SERVER_MODE=False
PGADMIN_CONFIG_MASTER_PASSWORD_REQUIRED=False
PGADMIN_CONFIG_UPGRADE_CHECK_ENABLED=False
PGADMIN_DISABLE_POSTFIX=1
PGPASS_FILE=/pgadmin4/pgpass
SCRIPT_NAME=/db-admin/<id>
```

`/pgadmin4/servers.json`:

```json
{"Servers":{"1":{"Name":"<Database name>","Group":"Servers","Host":"<Database's Internal name>",
 "Port":5432,"MaintenanceDB":"postgres","Username":"<user>",
 "ConnectionParameters":{"sslmode":"prefer","passfile":"/var/lib/pgadmin/.pgpass"}}}}
```

`/pgadmin4/pgpass`: one line, `host:port:*:user:password`.

With this, `GET /db-admin/<id>/` answers 302 to `/db-admin/<id>/browser/`, that page is 200 with no login form, every asset URL carries the prefix, and `POST .../browser/server/connect/1/1` answers "Server connected." with no password asked.

### What each setting does

- **Desktop mode.** `config.py`: "The server mode determines whether or not we're running on a web server requiring user authentication, or desktop mode which uses an automatic default login. DO NOT DISABLE SERVER MODE IF RUNNING ON A WEBSERVER!!" [PG5]. The code logs in `DESKTOP_USER` on any request that is not authenticated [PG6]. The entrypoint supports it: it loads `servers.json` "anonymously" and copies the pgpass file to `/var/lib/pgadmin/.pgpass` when `PGADMIN_CONFIG_SERVER_MODE` is `False` [PG2].
- **`MASTER_PASSWORD_REQUIRED`.** Default `True` [PG5]. **Measured:** left at the default, the server list fails with "Crypt key is missing" and pgAdmin asks the user to set a master password. Set to `False`, it does not. The docs warn that saved passwords are then encrypted with a key kept in the configuration database [PG4]. Nothing is saved here: the password comes from the pgpass file.
- **`servers.json` and pgpass load once.** "server definitions are only loaded on first launch, i.e. when the configuration database is created" [PG1]. The pgpass copy sits in the same first-launch branch of the entrypoint [PG2]. `PGADMIN_REPLACE_SERVERS_ON_STARTUP=True` reloads the servers on each start [PG1], but not the pgpass file. **Inferred:** when a Database's password changes, remove the admin container and create a new one.
- **`PGADMIN_CONFIG_*` values are Python.** Booleans are fine bare; strings need their own quotes inside the value [PG1].
- **`PGADMIN_DISABLE_POSTFIX`.** Unset, "a Postfix server will be started to deliver password reset emails" using `sudo` [PG1][PG2]. Desktop mode has no password resets, so set it.
- **Sub-path.** Two documented ways [PG1][PG7]:
  - `SCRIPT_NAME` in the container's environment. The proxy must pass the path unchanged, prefix included. **Measured:** the session cookie gets `Path=/db-admin/<id>`, and a request without the prefix fails (500).
  - `X-Script-Name` request header. **Measured:** redirects carry the prefix, but the session cookie gets `Path=/`. Use the env variable.
- **Proxy headers.** pgAdmin "honours the `X-Script-Name` and `X-Scheme` request headers unconditionally ... the reverse proxy must always either overwrite both headers with values of its own or remove them outright" [PG7]. `X-Forwarded-*` headers are trusted to the depth of `PROXY_X_FOR_COUNT`, `PROXY_X_PROTO_COUNT`, `PROXY_X_HOST_COUNT`, `PROXY_X_PORT_COUNT`, `PROXY_X_PREFIX_COUNT`. In the v9.19 image these are 1, 1, 0, 1, 0 (**Measured**; the container docs page prints 0 for `PROTO` [PG1]). The docs say they "don't normally need to be changed" [PG1].
- **Capabilities.** Under `--cap-drop=ALL` or `no-new-privileges` the entrypoint switches to port 8080 on its own [PG1][PG2]. **Measured:** it does.

### Alternative: server mode with webserver authentication

pgAdmin can stay in server mode and take the user from the proxy: `AUTHENTICATION_SOURCES = ['webserver']` [PG8]. Reading the identity from a request header needs all of `WEBSERVER_REMOTE_USER_FROM_HEADER = True`, a non-empty `WEBSERVER_TRUSTED_PROXIES`, and a proxy that strips every inbound spelling of the header; `WEBSERVER_SHARED_SECRET` is an optional extra check [PG8]. Without them "any client that can reach pgAdmin can set this header itself and impersonate any user" [PG8].

It fits this feature worse than desktop mode:

- The entrypoint loads `servers.json` and the pgpass file for `PGADMIN_DEFAULT_EMAIL`, an *internal* account [PG2]. A webserver user "is only logged in if their Authentication source is webserver" [PG8]. So the account that owns the pre-loaded server is not the account the proxy logs in. Extra `setup.py` steps would be needed. Not tested.
- Server mode with webserver auth brings the master password back [PG4][PG8].
- It adds nothing when there is one Admin and one Database per container.

### What someone who reaches the container can do

In desktop mode: everything, with no credentials. They get the Database with the configured user's rights (**Measured:** superuser in the test). They can register other servers. And "PSQL is always enabled in Desktop mode, however in server mode it is disabled by default because users can run arbitrary commands on the server through it" [PG5], so they can run commands inside the pgAdmin container.

A possible second lock, read from the source: if the environment has `PGADMIN_INT_KEY`, desktop mode answers 401 to any request that carries neither `?key=` nor a `PGADMIN_INT_KEY` cookie with that value [PG6]. **Measured:** with `PGADMIN_INT_KEY` set and `SCRIPT_NAME` set, requests without the cookie get 401, and requests with it work, connect included. Pantalan's proxy could add that cookie to each request it forwards. This key exists for the desktop runtime and is not in the container docs. Setting it also turns off pgAdmin's own proxy-header handling (`ReverseProxied`) [PG6], which the `SCRIPT_NAME` env does not need. Treat it as a bonus, not as the gate.

## phpMyAdmin

### Authentication types

- **`config`**: "username and password are stored in config.inc.php" [PM2]. No login page. The image switches to it when `PMA_USER` is set, else uses `cookie` [PM5][PM6]. "anyone who can read your config.inc.php can discover your username and password", and it "could allow any user to access your installation" [PM3].
- **`cookie`** (image default): phpMyAdmin's own login form [PM2]. This is the screen to avoid.
- **`http`**: "allows you to log in as any valid MySQL user via HTTP-Auth" [PM2]. A proxy that adds `Authorization: Basic ...` to every request makes the login invisible. "There is no way to do proper logout in HTTP authentication" [PM3]; here that does not matter, since closing the tab and stopping the container is the logout.
- **`signon`**: "log in from prepared PHP session data or using supplied PHP script" [PM2]. The other application must write a PHP session, or a PHP `SignonScript` must return the credentials [PM2][PM3]. Pantalan is not PHP, so this means shipping a PHP script into the container. More work than `http` for the same result.

### Configuration that works (**Measured**)

Recommended, no credentials in the container:

```
PMA_HOST=<Database's Internal name>
PMA_ABSOLUTE_URI=https://<dashboard>/db-admin/<id>/
PMA_USER_CONFIG_BASE64=<base64 of the two lines below>
```

```php
<?php
$cfg['Servers'][$i]['auth_type'] = 'http';
```

The proxy strips the `/db-admin/<id>` prefix and sets `Authorization: Basic base64(user:password)` on every forwarded request. Result: 200 and the home page as that user with the header; 401 without it or with a wrong password. `PMA_USER_CONFIG_BASE64` is written to `config.user.inc.php` by the entrypoint [PM4], which the image's `config.inc.php` includes last with `$i` still pointing at the server [PM5]. So no file has to be copied in.

Simpler, credentials in the container:

```
PMA_HOST=<Database's Internal name>
PMA_USER=<user>
PMA_PASSWORD_FILE=/run/pma_pw
PMA_ABSOLUTE_URI=https://<dashboard>/db-admin/<id>/
```

Result: 200, no login form, home page shows the configured user.

### What each setting does

- **`PMA_ABSOLUTE_URI`** sets `$cfg['PmaAbsoluteUri']` [PM5], "the fully-qualified path ... where the reverse proxy makes phpMyAdmin available" [PM6]. For a sub-path "you need to rewrite the request path in the server proxying the requests" [PM6]. **Measured:** an unstripped request gets 404, and cookies get the sub-path as their path.
- **`PMA_PASSWORD_FILE`.** The entrypoint reads the file and exports `PMA_PASSWORD` into the process environment [PM4]. **Measured:** the password is then absent from `docker inspect` but present in the environment of process 1 inside the container.
- **`PMA_ARBITRARY=1`** sets `$cfg['AllowArbitraryServer']` [PM5], which "may allow users access to MySQL servers behind the firewall where your HTTP server is placed" [PM2]. It only applies to cookie authentication [PM2]. Leave it unset.
- **`PMA_HOSTS`** (several servers) gives every server the same `PMA_USER` and `PMA_PASSWORD` [PM5]. It does not fit Databases with different credentials.
- **Image variants.** "apache" has a web server and works alone. "fpm" and "fpm-alpine" only start PHP-FPM: "Use this variant if you already have a separate webserver" [PM1]. Pantalan's proxy speaks HTTP, not FastCGI, so use the Apache image (**Inferred** from the proxy being `net/http`).
- **Framing.** `$cfg['AllowThirdPartyFraming']` defaults to false; `'sameorigin'` allows frames from the same domain [PM2]. **Measured:** the header changes from `DENY` to `SAMEORIGIN`.
- **Cookies.** `$cfg['CookieSameSite']` defaults to `'Strict'` [PM2]. **Measured:** `HttpOnly; SameSite=Strict`.
- The `/setup/` page is not served by the image (**Measured:** 404).

### What someone who reaches the container can do

- `config` mode: use the Database as the configured user, with no credentials. The docs suggest `AllowDeny` rules or web-server authentication on top [PM3].
- `http` mode: nothing without the Database's own user and password.

## Security

### Keep the admin container off the Project's network

The Database is on its Project's private network, so its Apps can reach anything else on that network. An admin container placed there, in a no-login mode, hands the Database to every App in the Project.

**Measured:** Docker lets the Database container join a second network. With pgAdmin only on that second network, a container on the first network could reach the Database but timed out reaching pgAdmin. So: one small network per admin container, joined by the Database and the admin container only.

**Inferred:** the proxy still needs a way in. Publishing the container's port on the Node's loopback address, as Apps do today, keeps it off the internet. How the Dashboard reaches that port on another Node is the same open question as for Apps.

### Credentials: environment or file

- Environment variables show in `docker inspect` (**Measured** for `PMA_USER`, `PMA_HOST`). Files copied in with `docker cp` before start do not, and need no bind mount, so they work when the Dashboard and the Node differ (**Measured:** `docker create`, `docker cp`, `docker start`).
- pgAdmin keeps the password in `/var/lib/pgadmin/.pgpass` (mode 600) and the copied source file stays too (**Measured**). A stopped container still holds both.
- phpMyAdmin in `http` mode holds no password at all. Each request carries it from the proxy.
- Files must be readable by the container user (5050 for pgAdmin) [PG1].

### Sub-path or sub-host

Sub-path (`https://<dashboard>/db-admin/<id>/`):

- Works with today's session cookie and with a Dashboard that has no domain.
- Same origin as the Dashboard. RFC 6265: "the Path attribute cannot be relied upon for security", and "a resource retrieved from one path might be able to access cookies stored for another path" [R1]. `HttpOnly` stops scripts reading the session cookie, but a script running on a tool page could still call `/api/v1` as the Admin (**Inferred**). Both tools display data that Apps wrote, so a script-injection bug in a tool becomes a Dashboard takeover.
- The browser sends the Dashboard session cookie on tool requests. The proxy must remove it before forwarding (**Inferred**; neither tool needs it).
- The tools' cookies (`pga4_session`, `PGADMIN_LANGUAGE`, `phpMyAdmin`, `pma_lang`) are scoped to the sub-path when configured as above (**Measured**), so two admin containers do not overwrite each other's sessions.
- CSRF: pgAdmin requires its `X-pgA-CSRFToken` header [PG5] (**Measured:** 401 without it). Its session cookie is `SameSite=Lax`, phpMyAdmin's `Strict` (**Measured**). The Dashboard cookie is `SameSite=Strict`, so another site cannot ride the Admin's session into the tool.
- Clickjacking: both tools forbid cross-origin framing by default (**Measured** headers above). An iframe inside the Dashboard would work for pgAdmin as is, and for phpMyAdmin with `AllowThirdPartyFraming = 'sameorigin'`. A new tab needs no change and keeps the Dashboard's own `frame-ancestors 'none'` untouched.

Sub-host (`https://db-<id>.<dashboard domain>/`):

- A separate origin: a bug in a tool cannot script the Dashboard. This is the safer shape.
- The `__Host-` session cookie is not sent there. Pantalan would need a hand-off (a one-time token that sets a second cookie on the sub-host), a certificate for the name, and a Dashboard domain. With `X-Frame-Options: SAMEORIGIN`, pgAdmin could not be framed by the Dashboard.
- No sub-path settings needed: no `SCRIPT_NAME`, no prefix stripping.

## One container per Database, or one shared

**One per Database.**

- The no-login modes fix one user. pgAdmin's desktop mode has a single user who sees every registered server. phpMyAdmin's `PMA_HOSTS` shares one user and password across servers [PM5].
- A shared container would sit on every Project's network at once and become a bridge between Projects (**Inferred**). It would also have to run on one Node while Databases live on several.
- Server definitions and pgpass load at first launch only [PG1][PG2], so a shared pgAdmin would need reloading whenever a Database is added, removed or re-keyed.
- Idle stop is simple per container: no requests through the proxy for N minutes, stop it.
- Cost: pgAdmin at about 230 MiB each while open. Stopping when idle bounds it.

For pgAdmin, stop the container when idle and start the same one next time (14 s), and remove it when the Database is deleted or its password changes. For phpMyAdmin, remove and recreate freely (0.35 s).

## Recommendation

1. **One admin container per Database**, created by "Open admin" on the Database's Node, on its own network with the Database, port not published beyond what the proxy needs.
2. **Serve it at `/db-admin/<id>/` on the Dashboard**, in a new tab. Pantalan's proxy checks the Admin's session, removes the Dashboard session cookie and any inbound `X-Script-Name`, `X-Scheme` and `Authorization` headers, then forwards. Plan the move to a sub-host for when the Dashboard has a domain; it removes the shared-origin risk.
3. **pgAdmin:** desktop mode, `MASTER_PASSWORD_REQUIRED=False`, `servers.json` + `PGPASS_FILE` copied in before start, `SCRIPT_NAME` env, `PGADMIN_DISABLE_POSTFIX`, `--cap-drop=ALL`. Add `PGADMIN_INT_KEY` with the proxy supplying the cookie as a second lock. Show a "starting" state: the first open takes about 45 s.
4. **phpMyAdmin:** Apache image, `PMA_HOST`, `PMA_ABSOLUTE_URI`, `auth_type = 'http'` through `PMA_USER_CONFIG_BASE64`, with the proxy adding `Authorization` and stripping the prefix. Never set `PMA_ARBITRARY`.
5. **Stop on idle.** Keep the stopped pgAdmin container; drop the phpMyAdmin one.

## Not verified / open questions

- Docker Hub pages (hub.docker.com/_/phpmyadmin, hub.docker.com/r/dpage/pgadmin4) were not fetched. The phpMyAdmin Hub text is the repo README [PM1]; the pgAdmin image is documented on pgadmin.org [PG1].
- Docs were read from the default branches, which can be ahead of the released images. Settings checked inside the v9.19 image: `WEBSERVER_*`, `PROXY_X_*_COUNT`, `MASTER_PASSWORD_REQUIRED`, `X_FRAME_OPTIONS`, `PGADMIN_INT_KEY`. Others were not cross-checked.
- All tests used `curl` straight to the container, not a browser and not Pantalan's proxy. Not tested: the full pgAdmin UI in a browser at a sub-path, its WebSocket features (PSQL tool) through a proxy, the Query Tool, phpMyAdmin editing a row at a sub-path (the test the phpMyAdmin docs suggest for `PmaAbsoluteUri` [PM2]).
- HTTPS was not in the test. `SESSION_COOKIE_SECURE` defaults to `False` in pgAdmin [PG5]; setting it to `True`, and what `X-Forwarded-Proto` the proxy should send, were not tested.
- `ENHANCED_COOKIE_PROTECTION` (default `True`) "can cause problems ... behind load balancers" [PG5]. Whether it bites behind Pantalan's proxy was not tested.
- pgAdmin server mode with webserver authentication was read, not run. Whether pre-loaded servers can be given to a webserver-source user is open.
- `PGADMIN_INT_KEY` in a container is read from source and measured once; no document promises it stays.
- Startup and memory numbers come from one fast machine with images already pulled. A small Node will be slower. Pull time is extra (627 MB and 821 MB images). Memory under real use (large result sets) was not measured.
- pgAdmin memory with a limit set (`--memory`) was not tested, so the smallest safe limit is unknown.
- phpMyAdmin's `signon` mode and the `fpm` variants were read, not run (only the idle memory of `fpm-alpine` was measured).
- Whether the Dashboard API rejects same-origin requests it did not make itself (no Origin or CSRF-token check was found by a quick search of `internal/`): not established.
- How the Dashboard's proxy reaches a container on another Node is outside this note.
- MariaDB was tested as `mariadb:11` (11.8.10), PostgreSQL as `postgres:17-alpine`. Other versions were not tried.

## Sources

pgAdmin 4
- [PG1] https://www.pgadmin.org/docs/pgadmin4/latest/container_deployment.html (read as https://github.com/pgadmin-org/pgadmin4/blob/master/docs/en_US/container_deployment.rst)
- [PG2] https://github.com/pgadmin-org/pgadmin4/blob/master/pkg/docker/entrypoint.sh and https://github.com/pgadmin-org/pgadmin4/blob/master/pkg/docker/run_pgadmin.py
- [PG3] https://www.pgadmin.org/docs/pgadmin4/latest/import_export_servers.html (read as .../docs/en_US/import_export_servers.rst)
- [PG4] https://www.pgadmin.org/docs/pgadmin4/latest/master_password.html (read as .../docs/en_US/master_password.rst)
- [PG5] https://github.com/pgadmin-org/pgadmin4/blob/master/web/config.py (documented at https://www.pgadmin.org/docs/pgadmin4/latest/config_py.html)
- [PG6] https://github.com/pgadmin-org/pgadmin4/blob/master/web/pgadmin/__init__.py (`before_request`: desktop login and `PGADMIN_INT_KEY`) and https://github.com/pgadmin-org/pgadmin4/blob/master/web/pgAdmin4.py (`ReverseProxied`)
- [PG7] https://www.pgadmin.org/docs/pgadmin4/latest/server_deployment.html (read as .../docs/en_US/server_deployment.rst)
- [PG8] https://www.pgadmin.org/docs/pgadmin4/latest/webserver.html (read as .../docs/en_US/webserver.rst)

phpMyAdmin
- [PM1] https://github.com/phpmyadmin/docker/blob/master/README.md (the text of https://hub.docker.com/_/phpmyadmin)
- [PM2] https://docs.phpmyadmin.net/en/latest/config.html (read as https://github.com/phpmyadmin/phpmyadmin/blob/master/docs/config.rst)
- [PM3] https://docs.phpmyadmin.net/en/latest/setup.html#using-authentication-modes (read as .../docs/setup.rst)
- [PM4] https://github.com/phpmyadmin/docker/blob/master/apache/docker-entrypoint.sh
- [PM5] https://github.com/phpmyadmin/docker/blob/master/apache/config.inc.php
- [PM6] https://docs.phpmyadmin.net/en/latest/setup.html#installing-using-docker (read as .../docs/setup.rst)

Cookies
- [R1] https://www.rfc-editor.org/rfc/rfc6265.txt (sections 4.1.2.4, 8.5, 8.6)

Images measured
- `dpage/pgadmin4@sha256:3591b3d02910dcd817dec6fcaa681c278ba6966945283dd0ea0042731c330c83` (pgAdmin 4 v9.19)
- `phpmyadmin@sha256:fdc649bd0f1aeef696807e6fe26fb727ccb82aea8505cf2740719b0132ab4fcd` (phpMyAdmin 5.2.3, Apache)
- `phpmyadmin@sha256:2a7e237470c2bbfedd2e5e4efe80ad559ea791aca6dbf994de0493e560a82c45` (`fpm-alpine`)
