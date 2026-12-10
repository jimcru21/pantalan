# Database images: how do the official PostgreSQL and MariaDB images behave?

Researched 2026-12-10 for the Database feature (a PostgreSQL or MariaDB container on a Project's private Docker network, with one Docker named volume).
Sources are primary: the Docker Official Image docs, the images' entrypoint scripts and Dockerfiles (read from the raw files on the default branch that day), postgresql.org, mariadb.com/docs, mariadb.org and docs.docker.com. Codes in brackets are links; the Sources list at the end names each one.
"Inference" marks a conclusion drawn from reading a script, not from running it. Nothing here was tested against a running container.

## Answer

**Both images create the first user, password and database from env vars, once, when the data directory is empty. After that the env vars are ignored, so a password change is an SQL statement run inside the container, and Pantalan must store the new value itself.**

**Generated password: 32 characters from `A-Z a-z 0-9` (62 symbols, about 190 bits).** Neither entrypoint breaks on these, they need no escaping in an SQL string literal, a shell word or a MariaDB option file, and they are "unreserved" in a URL, so `postgres://user:password@internal-name/db` needs no percent-encoding [RFC]. Symbols add nothing but risk: the MariaDB image's own generator strips `' \ = #` from its passwords for the same reason [ME].

**Generated username, and the rule for a typed username or database name: `^[a-z][a-z0-9_]*$`, at most 63 characters.** That is the PostgreSQL limit (63 bytes [PG-LEX]) and is below MariaDB's (user 128, database 64 characters [M-ID]). Reject names that start with `pg_`, the usernames `root`, `mysql`, `healthcheck`, and the database names `template0`, `template1`, `mysql`, `information_schema`, `performance_schema`, `sys`. Reasons are in "Character rules".

### PostgreSQL (`postgres` image)

| | |
|---|---|
| Env vars | `POSTGRES_USER` (default `postgres`, created as superuser), `POSTGRES_PASSWORD` (required), `POSTGRES_DB` (default: the username) [PD] |
| Mount the named volume at | 18 and later: `/var/lib/postgresql`. 17 and earlier: `/var/lib/postgresql/data` [PD] |
| Health check | `pg_isready -h 127.0.0.1 -U <user> -d <db>` (exit 0 = ready) [PG-ISREADY] |
| Stop signal | `STOPSIGNAL SIGINT` (fast shutdown) [PF]. Raise the stop timeout above Docker's 10 s [D-STOP] |
| Supported majors today | 15, 16, 17, 18, 19 [PV] |

### MariaDB (`mariadb` image)

| | |
|---|---|
| Env vars | `MARIADB_USER` + `MARIADB_PASSWORD` (both needed, no default), `MARIADB_DATABASE` (no default), plus one root option, e.g. `MARIADB_ROOT_PASSWORD` (required) [MD][ME] |
| Mount the named volume at | `/var/lib/mysql` [MD][MF] |
| Health check | `healthcheck.sh --connect --innodb_initialized` [M-HC] |
| Stop signal | None declared [MF][MFU], so Docker sends SIGTERM [D-STOP], a clean shutdown [M-SHUT]. Raise the stop timeout [M-FAQ] |
| Supported series today | LTS 10.11, 11.4, 11.8, 12.3; rolling 13.1 [M-POL] |

## 1. First user, password and database

### PostgreSQL

- `POSTGRES_PASSWORD`: "It must not be empty or undefined. This environment variable sets the superuser password for PostgreSQL." [PD]
- `POSTGRES_USER`: "This variable will create the specified user with superuser power and a database with the same name. If it is not specified, then the default user of `postgres` will be used." [PD] So the Admin's user is a superuser; the image has no env var for a lesser role.
- `POSTGRES_DB`: "If it is not specified, then the value of `POSTGRES_USER` will be used." [PD]
- When they apply: "the Docker specific variables will only have an effect if you start the container with a data directory that is empty; any pre-existing database will be left untouched on container startup." [PD] The script's test is `[ -s "$PGDATA/PG_VERSION" ]` [PE].
- Changing them later does nothing. The script prints "PostgreSQL Database directory appears to contain a database; Skipping initialization" and starts the server [PE].
- A failed first start is not retried: "if one of your `/docker-entrypoint-initdb.d` scripts fails ... and your orchestrator restarts the container with the already initialized data directory, it will not continue on with your scripts." [PD] Inference: if the first start fails after `initdb`, remove the volume before trying again.
- Each of the three also accepts a `_FILE` form that reads the value from a file [PD].

### MariaDB

- One of `MARIADB_RANDOM_ROOT_PASSWORD`, `MARIADB_ROOT_PASSWORD_HASH`, `MARIADB_ROOT_PASSWORD` or `MARIADB_ALLOW_EMPTY_ROOT_PASSWORD` "is required. The other environment variables are optional." [MD]
- `MARIADB_USER` and `MARIADB_PASSWORD`: "both user and password variables are required, along with a designated database. This new user will be granted comprehensive privileges (GRANT ALL) to the specified MARIADB_DATABASE. Note that this method should not be utilized for creating the root superuser" [M-ENV]. The script creates the user only when both are set, and grants only when `MARIADB_DATABASE` is set [ME]. So the Admin's user is not a superuser, unlike PostgreSQL.
- The account is `'<user>'@'%'`: `MARIADB_USER_HOST` defaults to `%` [M-ENV][ME]. Root is also created as `'root'@'%'` because `MARIADB_ROOT_HOST` defaults to `%`; "Setting it to localhost restricts root access to only the local machine via the Unix socket." [M-ENV]
- `MARIADB_ROOT_PASSWORD` versus `MARIADB_RANDOM_ROOT_PASSWORD`: the random one is 32 characters from `pwgen` and is only written to the log, "prefixed with "GENERATED ROOT PASSWORD: ..."" [M-ENV][ME]. Pantalan needs the root password later (section 7), so it should generate one itself and pass `MARIADB_ROOT_PASSWORD`.
- When they apply: "all of the variables, except `MARIADB_AUTO_UPGRADE`, will have no effect if you start the container with a data directory that already contains a database." "(specifically, a `mysql` subdirectory)" [MD]. The script's test is `[ -d "$DATADIR/mysql" ]` [ME].
- `MYSQL_*` names still work; from 10.6 "MARIADB_* variables will be used in preference" [M-ENV]. `_FILE` forms exist [MD].

## 2. Character rules

### What the engines allow

| | PostgreSQL | MariaDB |
|---|---|---|
| Unquoted identifier | "must begin with a letter ... or an underscore (_). Subsequent characters ... can be letters, underscores, digits (0-9), or dollar signs ($)" [PG-LEX] | "ASCII: [0-9,a-z,A-Z$_]"; "may begin with a numeral, but can't only contain numerals unless quoted" [M-ID] |
| Length | "By default, NAMEDATALEN is 64 so the maximum identifier length is 63 bytes"; longer names "will be truncated" [PG-LEX] | Databases "64 characters". "User names and roles have a maximum length of 128 characters." Host part 255 [M-ID][M-CU] |
| Case | "unquoted names are always folded to lower case"; quoting makes a name case-sensitive [PG-LEX] | "Identifiers may or may not be case-sensitive" [M-ID] |
| Reserved | initdb: "role names cannot begin with "pg_"" [PG-INITDBC] | `root` (see section 1) |
| Password | Any string; `initdb --pwfile` takes "The first line of the file" [PG-INITDB] | "can be of arbitrary length" [M-SP] |

### How the entrypoints quote the values

PostgreSQL [PE]:

- Password: `--pwfile=<(printf "%s\n" "$POSTGRES_PASSWORD")`. Never passes through SQL or an unquoted shell word. Only a newline breaks it.
- Username: `initdb --username="$POSTGRES_USER"` and `psql --username "$POSTGRES_USER"`, always double-quoted in the shell. The name is used exactly as given, with no case folding, so `MyUser` would need double quotes in every later SQL statement.
- Database: `CREATE DATABASE :"db"` with `--set db="$POSTGRES_DB"`, so psql quotes it as an identifier. But the same value is also passed as `psql --dbname "$POSTGRES_DB"`, and libpq says: "If the dbName contains an = sign or has a valid connection URI prefix, it is taken as a conninfo string" [PG-LIBPQ]. Inference: a database name containing `=` breaks the init scripts step.

MariaDB [ME]:

- Password: escaped by `docker_sql_escape_string_literal` (backslash, newline and `'`) and placed in `IDENTIFIED BY '...'`. Safe for any character.
- Username: `CREATE USER '$MARIADB_USER'@'$MARIADB_USER_HOST'` with **no escaping**. A `'` or `\` in the username breaks the statement or injects SQL.
- Database: `` CREATE DATABASE IF NOT EXISTS `$MARIADB_DATABASE` `` with **no escaping**; a backtick breaks it. The grant is `` GRANT ALL ON `${MARIADB_DATABASE//_/\\_}`.* ``: `_` is escaped so it is not a wildcard, `%` is not.
- Inference: `MARIADB_DATABASE=mysql` passes `IF NOT EXISTS` and then grants the user everything on the system schema. Pantalan must refuse system schema names.
- The image's own generated passwords drop characters: root uses `pwgen ... --remove-chars="'\\"`, the healthcheck user `--remove-chars="=#'\\"` because that one is written to an option file.

### In a connection URL

RFC 3986: "unreserved = ALPHA / DIGIT / "-" / "." / "_" / "~""; everything else in the user and password part is a delimiter or must be percent-encoded [RFC]. libpq: "The connection URI needs to be encoded with percent-encoding if it includes symbols with special meaning in any of its parts." [PG-LIBPQ]

### Conclusion

| Value | Safe set for both engines | Why not more |
|---|---|---|
| Generated password | 32 of `A-Z a-z 0-9` | Anything else needs percent-encoding in a URL or is stripped by the MariaDB image itself (`' \ = #`) |
| Username | `^[a-z][a-z0-9_]*$`, max 63 | MariaDB entrypoint does not escape it; PostgreSQL keeps upper case literally; 63 is the PostgreSQL limit |
| Database name | `^[a-z][a-z0-9_]*$`, max 63 | Backtick and `%` in MariaDB, `=` in PostgreSQL; same case and length reasons |

A lowercase name can still be an SQL keyword (`user`, `select`). The entrypoints quote names, so creation works; SQL that Pantalan writes later must quote them too (`"name"` in PostgreSQL, `'name'@'%'` and backticks in MariaDB).

## 3. Where to mount the named volume

PostgreSQL, from the image docs [PD]:

> **Important Change:** the `PGDATA` environment variable of the image was changed to be version specific in PostgreSQL 18 and above. For 18 it is `/var/lib/postgresql/18/docker`. Later versions will replace `18` with their respective major version (e.g., `/var/lib/postgresql/19/docker` for PostgreSQL `19.x`). The defined `VOLUME` was changed in 18 and above to `/var/lib/postgresql`. Mounts and volumes should be targeted at the updated location.

> **Important Note:** (for PostgreSQL 17 and below) Mount the data volume at `/var/lib/postgresql/data` and not at `/var/lib/postgresql` because mounts at the latter path WILL NOT PERSIST database data when the container is re-created.

- 17 and earlier: mount at `/var/lib/postgresql/data`. 18 and later: mount at `/var/lib/postgresql`. The Dockerfile switches on `.major >= 18` [PF].
- The wrong mount on 18+ is caught: the entrypoint exits with an error if it finds a mount or old data at `/var/lib/postgresql/data` [PE]. The wrong mount on 17 and earlier silently loses data, as quoted.
- An older major can opt in to the new layout with `PGDATA=/var/lib/postgresql/17/docker` and a mount at `/var/lib/postgresql` [PD]. That would give Pantalan one mount path for every version.
- A major upgrade needs `pg_upgrade` or dump and reload; the data directory is not compatible across majors [PV].

MariaDB: `/var/lib/mysql`, "where MariaDB by default will write its data files" [MD]; both Dockerfiles declare `VOLUME /var/lib/mysql` [MF][MFU].

## 4. Supported versions and tags

### PostgreSQL

"The PostgreSQL Global Development Group supports a major version for 5 years after its initial release." [PV] Tags are from the official-images library file [PT].

| Major | Current minor | End of support [PV] | Tags [PT] |
|---|---|---|---|
| 19 | 19.0 | November 19, 2031 | `19`, `latest`, `19-trixie`, `19-bookworm`, `19-alpine` |
| 18 | 18.7 | November 14, 2030 | `18`, `18-trixie`, `18-bookworm`, `18-alpine` |
| 17 | 17.12 | November 8, 2029 | `17`, `17-trixie`, `17-bookworm`, `17-alpine` |
| 16 | 16.16 | November 9, 2028 | `16`, `16-trixie`, `16-bookworm`, `16-alpine` |
| 15 | 15.20 | November 11, 2027 | `15`, `15-trixie`, `15-bookworm`, `15-alpine` |

- 14 ended on November 12, 2026 [PV] and has no tags any more [PT].
- The plain tag (`17`) is Debian trixie. `-bookworm` is the older Debian. `-alpine` is Alpine 3.25; `-alpine3.24` also exists [PT].
- The variants differ in the `postgres` uid: 999 on Debian [PF], 70 on Alpine [PFA]. Alpine locale support is limited to ICU from 15 on [PD].

### MariaDB

"MariaDB Community LTS binaries are released for 3 years after the GA date"; "For releases up to MariaDB 11.4, the binaries are released for 5 years"; rolling releases "are announced on a quarterly basis" [M-POL]. Tags are from the official-images library file [MT]; support type per series from the image repo [MV].

| Series | Type | Community end of life [M-POL] | Tags [MT] |
|---|---|---|---|
| 13.2 | Rolling, release candidate | not listed | `13.2-rc`, `13.2-ubi-rc` |
| 13.1 | Rolling, stable | Q1 2027 | `13.1`, `13`, `latest`, `13.1-resolute`, `13.1-ubi` |
| 12.3 | LTS | 12 June 2029 | `12.3`, `12`, `lts`, `12.3-noble`, `12.3-ubi` |
| 11.8 | LTS | 4 Jun 2028 | `11.8`, `11`, `11.8-noble`, `11.8-ubi` |
| 11.4 | LTS | 29 May 2029 | `11.4`, `11.4-noble`, `11.4-ubi` |
| 10.11 | LTS | 16 Feb 2028 | `10.11`, `10`, `10.11-jammy`, `10.11-noble`, `10.11-ubi` |

- "`latest`, as the latest stable version, and `lts`, as the last long term support release" [MD]. `latest` is a rolling release that reaches end of life within months, so a Database should default to an LTS series tag.
- 10.6 ended on 6 Jul 2026 and 13.0 in Q4 2026 [M-POL]; neither has tags now [MT].
- Base images: the plain tag is Ubuntu (jammy for 10.11, noble for 11.4 to 12.3, resolute for 13.x); `-ubi` is Red Hat UBI minimal (ubi9 up to 11.8, ubi10 from 12.3) [MT][MV]. ubi10 needs x86-64-v3 CPUs [MD].
- The same dates are served as JSON by the MariaDB Foundation's REST API [M-API].

## 5. Readiness check

### PostgreSQL: pg_isready

- "pg_isready returns 0 to the shell if the server is accepting connections normally, 1 if the server is rejecting connections (for example during startup), 2 if there was no response to the connection attempt, and 3 if no attempt was made" [PG-ISREADY].
- Flags: `-h` host ("If the value begins with a slash, it is used as the directory for the Unix-domain socket"), `-p` port, `-U` user, `-d` database, `-t` seconds ("The default is 3 seconds"), `-q` quiet [PG-ISREADY].
- Pass `-U` and `-d`: "It is not necessary to supply correct user name, password, or database name values to obtain the server status; however, if incorrect values are provided, the server will log a failed connection attempt." [PG-ISREADY]
- **Pass `-h 127.0.0.1`.** During first start the entrypoint runs a temporary server to create the database: "the temporary daemon started for these initialization scripts listens only on the Unix socket" [PD]; the script starts it with `-c listen_addresses=''` and stops it before the real start [PE]. Inference: `pg_isready` with no `-h` uses the socket and reports ready during init, before the real server exists; over TCP it only succeeds on the real server.
- The image declares no `HEALTHCHECK` [PF].

### MariaDB: healthcheck.sh

- Shipped in the image at `/usr/local/bin/healthcheck.sh` [MF]. No default `HEALTHCHECK` [MD].
- `--connect`: "Active when an external user can connect to the TCP port of MariaDB Server. This strictly tests the TCP connection, not authentication." `--innodb_initialized`: "True when InnoDB has completed initializing, including any rollback or crash recovery." Needs USAGE [M-HC].
- Use both. The script says of `innodb_initialized`: "this may return true in the early states of initialization. Use with a connect test to avoid these false positives." [MH] The init-time temporary server runs with `--skip-networking` [ME], and `--connect` fails while `@@skip_networking` is 1 [MH].
- Tests and their arguments are processed "in strict order" [M-HC].
- Credentials: "official images will create healthcheck@localhost, healthcheck@127.0.0.1, healthcheck@::1 users with a random password and USAGE privileges ... stored in .my-healthcheck.cnf in the datadir" [M-HC]. The script reads `/var/lib/mysql/.my-healthcheck.cnf` by default [MH]. The file is written with umask 0077 [ME].
- Caveat: the file lives in the volume. If it is missing (a volume first created by an old image, or restored data), `--innodb_initialized` has no login. "The MARIADB_AUTO_UPGRADE=1 will regenerate the .my-healthcheck.cnf file if missing and recreate the healthcheck users of the database with a new random password." [M-HC] `MARIADB_AUTO_UPGRADE` also runs `mariadb-upgrade` when the image is newer than the data, after backing up the system tables [MD].
- The docs page says the file "also sets protocol=tcp"; the current entrypoint writes only port, socket, user and password [ME].

## 6. Graceful stop

- Docker: "The main process inside the container will receive SIGTERM, and after a grace period, SIGKILL. The first signal can be changed with the STOPSIGNAL instruction". The default grace period "is 10 seconds for Linux containers"; `--stop-timeout` sets it per container [D-STOP][D-RUN].

PostgreSQL:

| Signal | Mode [PG-SHUT] |
|---|---|
| SIGTERM | "Smart Shutdown ... lets existing sessions end their work normally. It shuts down only after all of the sessions terminate." |
| SIGINT | "Fast Shutdown ... abort their current transactions and exit promptly." |
| SIGQUIT | "Immediate Shutdown ... This will lead to recovery (by replaying the WAL log) upon next start-up. This is recommended only in emergencies." |

- The image sets `STOPSIGNAL SIGINT`, so `docker stop` is a fast shutdown [PF]. Do not override it with SIGTERM: a smart shutdown waits for every App connection to close.
- The Dockerfile on the timeout: "An additional setting that is recommended for all users regardless of this value is the runtime "--stop-timeout" ... The default in most runtimes (such as Docker) is 10 seconds, and the documentation at https://www.postgresql.org/docs/current/server-start.html notes that even 90 seconds may not be long enough in many instances." [PF] It names no number. The PostgreSQL page it points to discusses systemd's 90-second start timeout and suggests `TimeoutSec=infinity` [PG-START].
- "It is best not to use SIGKILL to shut down the server." [PG-SHUT]

MariaDB:

- Neither Dockerfile has a `STOPSIGNAL` [MF][MFU], so the signal is SIGTERM. "You can also use the system kill command on Unix with signal SIGTERM (15) ... The above is identical to `mariadb-admin shutdown`." [M-SHUT]
- Being killed early has a cost: "the container was killed off before it could just down cleanly. When this happens, the startup will be a crash recovery and you won't be able to upgrade your MariaDB instance ... to the next Major.Minor version. Solution is to extend the timeout in the container runtime to allow MariaDB to complete its shutdown." [M-FAQ] No number is given.

## 7. Changing a password after first start

Changing the env var does nothing in either image (section 1). The change is SQL, run with `docker exec`.

PostgreSQL:

- Statement: `ALTER ROLE "<user>" PASSWORD '<new>'`; "Ordinary roles can only change their own password", superusers anyone's [PG-ALTER]. `ALTER USER` is the same command.
- Connecting needs no password inside the container: "The PostgreSQL image sets up `trust` authentication locally so you may notice a password is not required when connecting from `localhost` (inside the same container). However, a password will be required if connecting from a different host/container." [PD] This is initdb's default ("trust is the default for ease of installation" [PG-INITDB]); the entrypoint only appends `host all all all scram-sha-256` for other hosts [PE]. It is trust, not peer, so the OS user does not matter [PG-HBA].
- So: `psql -U <POSTGRES_USER> -d postgres -c "ALTER ROLE ..."`. `-U` is needed because the role named `postgres` exists only when `POSTGRES_USER` was left at its default [PD].
- "The password will be transmitted to the server in cleartext, and it might also be logged in the client's command history or the server log." psql's `\password` avoids that [PG-ALTER].

MariaDB:

- Statements: `ALTER USER '<user>'@'%' IDENTIFIED BY '<new>'` [M-AU] or `SET PASSWORD FOR '<user>'@'%' = PASSWORD('<new>')` [M-SP]. The image's own reset recipe uses `SET PASSWORD FOR myuser@'%'` [M-FAQ].
- The host part matters: accounts are `'user_name'@'host_name'`, and "If the host name is not provided, it is assumed to be '%'" [M-CU]. The image creates `'<user>'@'%'` (section 1). For `SET PASSWORD FOR`, user and host must be "exactly as they are listed in the User and Host columns" [M-SP].
- Who may run it: with a `FOR` clause, "Only clients that have the UPDATE privilege for the mysql database" (root). Without it, "Any client that has connected to the server using a non-anonymous account can change the password for that account." [M-SP] So Pantalan can change the user's password either as root, or as the user with the old password.
- Connecting as root inside the container needs the root password. The entrypoint initialises with `--auth-root-authentication-method=normal` and sets `SET PASSWORD FOR 'root'@'localhost'` to `MARIADB_ROOT_PASSWORD` [ME]; there is no passwordless socket login for root in the Community image. Command: `mariadb -uroot -p<root password>`, as the docs example does [M-ENV], or the `MYSQL_PWD` env var as the entrypoint does [ME].
- The root password is itself changed the same way, for both `root@localhost` and `root@'%'` [M-FAQ].
- Lost root password: start once with `--init-file=/passwordreset.sql` on the same volume [M-FAQ].

## 8. Non-root user and memory limit

### Running as a non-root user

PostgreSQL:

- By default the container starts as root, chowns the data directory to `postgres` and re-executes itself with `gosu postgres` [PE]. The `postgres` user is uid and gid 999 on Debian variants [PF] and 70 on Alpine [PFA].
- "this image supports running as a (mostly) arbitrary user via `--user` on `docker run`." "The main caveat to note is that `postgres` doesn't care what UID it runs as (as long as the owner of `PGDATA` matches), but `initdb` *does* care (and needs the user to exist in `/etc/passwd`)". With an unknown uid: "initdb: could not look up effective user ID 1000: user does not exist" [PD].
- The three documented ways round it: the `nss_wrapper` library, bind-mounting `/etc/passwd`, or initialising as the default user and then `chown`-ing the volume [PD]. The entrypoint applies `nss_wrapper` by itself when the uid is unknown and `libnss_wrapper.so` is in the image [PE]. The Debian Dockerfile installs `libnss-wrapper` [PF]; the Alpine one installs `nss_wrapper` on every architecture except ppc64le [PFA].
- With `--user` the entrypoint skips the chown, so the mounted volume must already be writable by that uid [PE]. The image pre-creates the directory with mode 1777 for this [PF].
- Simplest for Pantalan: `--user 999:999` (Debian) or `70:70` (Alpine), the uid that already exists in `/etc/passwd`.

MariaDB:

- Ubuntu variant: no `USER`; starts as root, chowns the datadir, then `gosu mysql` [MF][ME]. "To allow MariaDB to use the CHOWN capability to change the volume owner ... it needs to be briefly root." [M-FAQ]
- UBI variant: `USER mysql`, uid and gid 999 [MFU].
- "you can specify the user with `user: 2022` or `--user 2022` to execute the entrypoint as user ID 2022. Ensure the datadir volume has appropriate permissions for MariaDB access ... using numeric IDs offers better portability." [M-FAQ] No `/etc/passwd` caveat is documented.
- Run as root, the entrypoint also chowns the cgroup's `memory.pressure` file to `mysql`; otherwise it logs "functionality unavailable to MariaDB" [ME].

### Running under a memory limit

- Docker: "By default, if an out-of-memory (OOM) error occurs, the kernel kills processes in a container." [D-RES]

PostgreSQL:

- `shared_buffers`: "The default is typically 128 megabytes (128MB) ... This parameter can only be set at server start." Guidance: "25% of the memory in your system" at 1GB or more, less below that [PG-RES].
- Pass settings as container arguments: "any options passed to the docker command will be passed along to the `postgres` server daemon", e.g. `-c shared_buffers=256MB -c max_connections=200` [PD].
- `/dev/shm`: "the default `/dev/shm` size for containers is 64MB. If the shared memory is exhausted you will encounter `ERROR:  could not resize shared memory segment . . . : No space left on device`. You will want to pass `--shm-size=256MB` for example" [PD].
- OOM kill: "If the postmaster is terminated, all connections will eventually be terminated. To recover, PostgreSQL will need to be restarted. If a child process is terminated, PostgreSQL will typically terminate all remaining connections and either recover automatically, if restart_after_crash is enabled, or shut down." To avoid it: "lower memory-related configuration parameters, particularly shared_buffers, work_mem, and hash_mem_multiplier" or reduce `max_connections` [PG-KERN].

MariaDB:

- `innodb_buffer_pool_size`: "Default Value: 134217728 (128MiB)", "Command line: --innodb-buffer-pool-size=#", "can be set up to 80% of the total memory" on a dedicated server [M-INNO].
- Pass settings as container arguments: "Many configuration options can be passed as flags to `mariadbd`" [MD]; or mount a `.cnf` file in `/etc/mysql/conf.d` [MD].
- Recent versions can shrink the buffer pool on a Linux memory pressure event down to `innodb_buffer_pool_size_auto_min`, but "By default ... memory pressure events will be ignored" [M-INNO].

## Not verified

- Nothing was run. Every "Inference" above (pg_isready over the socket during init, `=` in a PostgreSQL database name, `MARIADB_DATABASE=mysql`, retry after a failed first start) comes from reading the scripts.
- The uid of `mysql` in the Ubuntu MariaDB variant. Its Dockerfile runs `groupadd -r mysql && useradd -r -g mysql mysql` with no explicit id [MF]. The UBI Dockerfile's comment says 999 is used "for compatibility with the ubuntu image" [MFU], which implies 999 but is not a declaration.
- MariaDB user name limit of 80 characters. The current docs say 128 [M-ID][M-CU]; whether an older supported series has a lower limit was not checked. The 63-character rule is below either.
- The list of MariaDB system schemas to refuse beyond `mysql` (`information_schema`, `performance_schema`, `sys`) is from general knowledge, not from a page read here. The same holds for `healthcheck` and `mysql` as usernames to refuse: the image creates them only at `localhost` hosts [ME], so a clash with `'<user>'@'%'` is a guess at confusion, not a documented failure.
- What `MARIADB_USER=root` does. The docs say not to [M-ENV]; whether init fails or succeeds was not tested.
- MariaDB behaviour when the kernel OOM-kills it: no primary source read here describes it.
- A recommended stop timeout in seconds: neither image gives one.
- Whether a fresh named volume mounted with `--user` gets the ownership the image's directory has. Docker documents that it "copies the directory's contents into the volume" [D-VOL], not the ownership.
- hub.docker.com/_/postgres and hub.docker.com/_/mariadb were not fetched; their text is generated from the docs repo files cited as [PD] and [MD].
- Password length limits of client drivers and URL parsers in Apps.

## Sources

PostgreSQL image
- [PD] https://github.com/docker-library/docs/blob/master/postgres/content.md (source of hub.docker.com/_/postgres)
- [PE] https://github.com/docker-library/postgres/blob/master/docker-entrypoint.sh
- [PF] https://github.com/docker-library/postgres/blob/master/Dockerfile-debian.template
- [PFA] https://github.com/docker-library/postgres/blob/master/Dockerfile-alpine.template
- [PT] https://github.com/docker-library/official-images/blob/master/library/postgres

PostgreSQL
- [PV] https://www.postgresql.org/support/versioning/
- [PG-LEX] https://www.postgresql.org/docs/current/sql-syntax-lexical.html
- [PG-INITDB] https://www.postgresql.org/docs/current/app-initdb.html
- [PG-INITDBC] https://github.com/postgres/postgres/blob/master/src/bin/initdb/initdb.c
- [PG-LIBPQ] https://www.postgresql.org/docs/current/libpq-connect.html
- [PG-ISREADY] https://www.postgresql.org/docs/current/app-pg-isready.html
- [PG-SHUT] https://www.postgresql.org/docs/current/server-shutdown.html
- [PG-START] https://www.postgresql.org/docs/current/server-start.html
- [PG-RES] https://www.postgresql.org/docs/current/runtime-config-resource.html
- [PG-KERN] https://www.postgresql.org/docs/current/kernel-resources.html
- [PG-ALTER] https://www.postgresql.org/docs/current/sql-alterrole.html
- [PG-HBA] https://www.postgresql.org/docs/current/auth-pg-hba-conf.html

MariaDB image
- [MD] https://github.com/docker-library/docs/blob/master/mariadb/content.md (source of hub.docker.com/_/mariadb)
- [ME] https://github.com/MariaDB/mariadb-docker/blob/master/docker-entrypoint.sh
- [MH] https://github.com/MariaDB/mariadb-docker/blob/master/healthcheck.sh
- [MF] https://github.com/MariaDB/mariadb-docker/blob/master/Dockerfile.template
- [MFU] https://github.com/MariaDB/mariadb-docker/blob/master/Dockerfile-ubi.template
- [MV] https://github.com/MariaDB/mariadb-docker/blob/master/versions.json
- [MT] https://github.com/docker-library/official-images/blob/master/library/mariadb

MariaDB
- [M-ENV] https://mariadb.com/docs/server/server-management/automated-mariadb-deployment-and-administration/docker-and-mariadb/mariadb-server-docker-official-image-environment-variables
- [M-HC] https://mariadb.com/docs/server/server-management/automated-mariadb-deployment-and-administration/docker-and-mariadb/using-healthcheck-sh
- [M-FAQ] https://mariadb.com/docs/server/server-management/automated-mariadb-deployment-and-administration/docker-and-mariadb/docker-official-image-frequently-asked-questions
- [M-ID] https://mariadb.com/docs/server/reference/sql-structure/sql-language-structure/identifier-names
- [M-CU] https://mariadb.com/docs/server/reference/sql-statements/account-management-sql-statements/create-user
- [M-AU] https://mariadb.com/docs/server/reference/sql-statements/account-management-sql-statements/alter-user
- [M-SP] https://mariadb.com/docs/server/reference/sql-statements/account-management-sql-statements/set-password
- [M-SHUT] https://mariadb.com/docs/server/reference/sql-statements/administrative-sql-statements/shutdown
- [M-INNO] https://mariadb.com/docs/server/server-usage/storage-engines/innodb/innodb-system-variables
- [M-POL] https://mariadb.org/about/#maintenance-policy
- [M-API] https://downloads.mariadb.org/rest-api/mariadb/

Docker and URLs
- [D-STOP] https://docs.docker.com/reference/cli/docker/container/stop/
- [D-RUN] https://docs.docker.com/reference/cli/docker/container/run/
- [D-RES] https://docs.docker.com/engine/containers/resource_constraints/
- [D-VOL] https://docs.docker.com/engine/storage/volumes/
- [RFC] https://www.rfc-editor.org/rfc/rfc3986 (sections 2.2, 2.3, 3.2.1)

[PD]: https://github.com/docker-library/docs/blob/master/postgres/content.md
[PE]: https://github.com/docker-library/postgres/blob/master/docker-entrypoint.sh
[PF]: https://github.com/docker-library/postgres/blob/master/Dockerfile-debian.template
[PFA]: https://github.com/docker-library/postgres/blob/master/Dockerfile-alpine.template
[PT]: https://github.com/docker-library/official-images/blob/master/library/postgres
[PV]: https://www.postgresql.org/support/versioning/
[PG-LEX]: https://www.postgresql.org/docs/current/sql-syntax-lexical.html
[PG-INITDB]: https://www.postgresql.org/docs/current/app-initdb.html
[PG-INITDBC]: https://github.com/postgres/postgres/blob/master/src/bin/initdb/initdb.c
[PG-LIBPQ]: https://www.postgresql.org/docs/current/libpq-connect.html
[PG-ISREADY]: https://www.postgresql.org/docs/current/app-pg-isready.html
[PG-SHUT]: https://www.postgresql.org/docs/current/server-shutdown.html
[PG-START]: https://www.postgresql.org/docs/current/server-start.html
[PG-RES]: https://www.postgresql.org/docs/current/runtime-config-resource.html
[PG-KERN]: https://www.postgresql.org/docs/current/kernel-resources.html
[PG-ALTER]: https://www.postgresql.org/docs/current/sql-alterrole.html
[PG-HBA]: https://www.postgresql.org/docs/current/auth-pg-hba-conf.html
[MD]: https://github.com/docker-library/docs/blob/master/mariadb/content.md
[ME]: https://github.com/MariaDB/mariadb-docker/blob/master/docker-entrypoint.sh
[MH]: https://github.com/MariaDB/mariadb-docker/blob/master/healthcheck.sh
[MF]: https://github.com/MariaDB/mariadb-docker/blob/master/Dockerfile.template
[MFU]: https://github.com/MariaDB/mariadb-docker/blob/master/Dockerfile-ubi.template
[MV]: https://github.com/MariaDB/mariadb-docker/blob/master/versions.json
[MT]: https://github.com/docker-library/official-images/blob/master/library/mariadb
[M-ENV]: https://mariadb.com/docs/server/server-management/automated-mariadb-deployment-and-administration/docker-and-mariadb/mariadb-server-docker-official-image-environment-variables
[M-HC]: https://mariadb.com/docs/server/server-management/automated-mariadb-deployment-and-administration/docker-and-mariadb/using-healthcheck-sh
[M-FAQ]: https://mariadb.com/docs/server/server-management/automated-mariadb-deployment-and-administration/docker-and-mariadb/docker-official-image-frequently-asked-questions
[M-ID]: https://mariadb.com/docs/server/reference/sql-structure/sql-language-structure/identifier-names
[M-CU]: https://mariadb.com/docs/server/reference/sql-statements/account-management-sql-statements/create-user
[M-AU]: https://mariadb.com/docs/server/reference/sql-statements/account-management-sql-statements/alter-user
[M-SP]: https://mariadb.com/docs/server/reference/sql-statements/account-management-sql-statements/set-password
[M-SHUT]: https://mariadb.com/docs/server/reference/sql-statements/administrative-sql-statements/shutdown
[M-INNO]: https://mariadb.com/docs/server/server-usage/storage-engines/innodb/innodb-system-variables
[M-POL]: https://mariadb.org/about/#maintenance-policy
[M-API]: https://downloads.mariadb.org/rest-api/mariadb/
[D-STOP]: https://docs.docker.com/reference/cli/docker/container/stop/
[D-RUN]: https://docs.docker.com/reference/cli/docker/container/run/
[D-RES]: https://docs.docker.com/engine/containers/resource_constraints/
[D-VOL]: https://docs.docker.com/engine/storage/volumes/
[RFC]: https://www.rfc-editor.org/rfc/rfc3986
