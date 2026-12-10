# Database backups: how should Pantalan dump and restore PostgreSQL and MariaDB?

Researched 2026-12-10 for the planned Database feature (a PostgreSQL or MariaDB container per Project, with local backups).
Sources are primary: postgresql.org docs and source, mariadb.com docs and source, the official image docs and entrypoints, docs.docker.com and the Engine API definition, the GNU Bash manual. Letters and numbers in brackets point to the Sources list at the end.
Versions covered: PostgreSQL 14 to 18, MariaDB 10.6 to 12.3. Where the docs differ by version, the version is named.

## Answer

**Run the engine's own dump tool with `exec` inside the Database's container, with no TTY, and stream its stdout to a file. Use `pg_dump` custom format for PostgreSQL and `mariadb-dump --single-transaction` for MariaDB. Restore with the tools in the same container. A backup is good only when the exec's exit code is 0 and the file passes one cheap content check.**

The facts that decide it:

1. **Both tools give a consistent dump of a running Database without blocking Apps.** `pg_dump` "makes consistent exports even if the database is being used concurrently" and "does not block other users" [PD18]. `mariadb-dump --single-transaction` dumps "the consistent state of the database at the time when `BEGIN` was issued, without blocking any applications", but only for InnoDB tables [MD].
2. **Exec in the Database's container needs no client tools on the Node, no password for PostgreSQL, and no version matching.** The PostgreSQL image "sets up `trust` authentication locally" [IP1]. The tools in the container are the same version as the server by construction, which matters because `pg_dump` "cannot dump from PostgreSQL servers newer than its own major version" [PD18].
3. **Exec with the TTY off keeps stdout and stderr apart.** The Engine API then sends a multiplexed stream whose frames are tagged `stdout` or `stderr` [D3]. The dump is binary-safe on stdout; warnings arrive on stderr.
4. **The exit code is available from the Engine API.** `ExecInspect` returns `Running` and `ExitCode` for an exec instance [D3]. No shell pipeline is needed, so there is no `pipefail` trap.
5. **A dump cannot be relied on to load into an older major version.** For PostgreSQL this is documented [PD18], and `pg_restore` refuses archives newer than it knows [SRC2][SRC1]. So each backup must record the engine version that made it.

What this choice does not give: roles and other cluster-wide objects for PostgreSQL (`pg_dump` leaves them out [PD18]), users and grants for MariaDB (they live in the `mysql` database [MD]), and a consistent dump of non-InnoDB MariaDB tables [MD]. Restore into the same Database does not need the first two, because the roles and users are still there.

## Comparison

### Where the dump command runs

| | Exec in the Database's container | One-off container of the same image on the Project network |
|---|---|---|
| Client tools | Already there: `pg_dump`, `pg_restore`, `psql` [IP5]; `mariadb-dump`, `mariadb` [MB] | Same image, so same tools |
| Client and server version | Identical by construction | Identical only if Pantalan starts exactly the image the Database runs |
| Connection | Local socket | TCP to the Database's Internal name |
| PostgreSQL password | None. Local connections are `trust` [IP1] | Required: "a password will be required if connecting from a different host/container" [IP1] |
| MariaDB password | Required, but already in the container's environment, which exec inherits [D1] | Required, passed in by Pantalan |
| Secret handling | PostgreSQL: none. MariaDB: the command names the variable, not the value | Pantalan must put the password in the new container's environment or a mounted file |
| Extra moving parts | None | Create, attach, wait, remove a container per backup [D4] |
| Needs the Database running | Yes [D1] | Yes (it connects to it) |

Exec wins on every row. The one-off container has one real use: it can restore into a Database whose own container cannot run the client, which is not a case this feature has.

### Dump format (PostgreSQL)

| Format | Restored with | Compressed | Streams to stdout | Notes |
|---|---|---|---|---|
| Plain (`-Fp`, default) | `psql` | Only if `-Z` is given [PD18] | Yes | Options such as `--clean` must be chosen at dump time [PD18]. From the August 2025 releases it carries `\restrict` lines that older `psql` does not know [R176][PS] |
| Custom (`-Fc`) | `pg_restore` | Yes, by default [PD18] | Yes ("can be omitted for file based output formats, in which case the standard output is used") [PD18] | `--clean`, `--create`, `--no-owner` are chosen at restore time [PD18]. One file |
| Directory (`-Fd`) | `pg_restore` | Yes, by default [PD18] | No. `-f` "must be given" and names a directory [PD18] | "The only format that supports parallel dumps" [PD18] |
| Tar (`-Ft`) | `pg_restore` | "Does not support compression at all" [PD18] | not verified | |

Custom format is the one that is a single compressed stream and keeps restore options open.

## Notes per question

### 1. The dump command

**PostgreSQL**

- **`pg_dump` or `pg_dumpall`.** "`pg_dump` only dumps a single database. To export an entire cluster, or to export global objects that are common to all databases in a cluster (such as roles and tablespaces), use `pg_dumpall`" [PD18]. `pg_dumpall` writes a plain SQL script only, and its per-database snapshots "are not synchronized" [PB].
- **What `pg_dump` leaves out.** Roles and tablespaces [PD18]. `pg_dumpall --globals-only` dumps "only global objects (roles and tablespaces), no databases", and the docs call this "necessary to fully backup the cluster if running the pg_dump command on individual databases" [PA][PB]. Database-level settings (`ALTER DATABASE ... SET`, the comment, privileges on the database itself) are in the archive but are restored only with `--create` [PR].
- **Consistency.** "Dumps created by pg_dump are internally consistent, meaning, the dump represents a snapshot of the database at the time pg_dump began running. pg_dump does not block other operations on the database while it is working. (Exceptions are those operations that need to operate with an exclusive lock, such as most forms of ALTER TABLE.)" [PB]
- **Not a full backup strategy.** The same page warns that "except in simple cases, pg_dump is generally not the right choice for taking regular backups of production databases" and points to the backup chapter [PD18]. It is still the documented tool for a logical dump, which is what this feature offers.
- **Warnings.** "While running pg_dump, one should examine the output for any warnings (printed on standard error)" [PD18]. Pantalan should keep stderr with the backup record.
- **Statistics.** After a restore "it is wise to run ANALYZE on each database" [PB]. PostgreSQL 18 can carry most optimizer statistics in the dump with `--statistics` [PD18].

**MariaDB**

- **`--single-transaction`.** Sends `START TRANSACTION` before dumping. "Only InnoDB tables are dumped in a consistent state ... any MyISAM, or MEMORY tables dumped while using this option may still change state" [MD]. It "automatically turns off `--lock-tables`" [MD], so `--skip-lock-tables` adds nothing next to it.
- **DDL during the dump.** While it runs, "no other connection should use the following statements: ALTER TABLE, CREATE TABLE, DROP TABLE, RENAME TABLE, or TRUNCATE TABLE", or the dump can "obtain incorrect contents or fail" [MD]. An App that runs migrations during a backup can spoil it.
- **Non-InnoDB tables.** The consistent alternative is `--lock-all-tables`, "a global read lock for the duration of the whole dump" [MD]. That blocks writes for the whole backup. Not worth it by default.
- **`--quick`.** Retrieves rows "a row at a time ... rather than retrieving the entire row set and buffering it in memory". It is part of `--opt`, which is on by default [MD]. "To dump large tables, you should combine the `--single-transaction` option with `--quick`" [MD].
- **`--routines`, `--events`, `--triggers`.** Stored routines and events are included only when asked for; triggers are "enabled by default" [MD].
- **`--databases` or `--all-databases`.** With either, "CREATE DATABASE and USE statements are included in the output before each new database"; without them no `CREATE DATABASE` is written [MD]. `--all-databases` also dumps the `mysql` system database, which holds every account, including `root` and the image's `healthcheck` users [MH]. Loading that back into a live Database overwrites them.
- **Users and grants.** `--system=users` dumps accounts "as CREATE USER ... and other forms of logical portable SQL statements" [MD]. Dropping a database does not drop the grants on it [MDD], so a same-Database restore keeps them.
- **`--hex-blob`.** Dumps binary columns as hex [MD]. Useful for a file that will be downloaded and moved around.

### 2. Running the dump without client tools on the Node

- **Tools in the PostgreSQL image.** The Debian image installs the `postgresql-$PG_MAJOR` package [IP3]. That package depends on `postgresql-client-$PG_MAJOR`, which installs `pg_dump`, `pg_dumpall`, `pg_restore` and `psql` [IP5]. The entrypoint itself calls `psql` [IP2].
- **Tools in the MariaDB image.** "mariadb-dump is in the Docker Official Image" [MB]. The image's entrypoint calls `mariadb-dump` and `mariadb` on both the 10.11 and the current branch [IM2]. The image docs send readers to that same backup page [IM1].
- **Binary names.** "Previously, the client used to be called mysqldump ... From MariaDB 11.0, the symlink mysqldump is deprecated and removed from the mariadb Docker Official Image" [MD]. Use `mariadb-dump` and `mariadb` for every version Pantalan offers; the old names stop working at 11.0.
- **PostgreSQL authentication.** Local connections inside the container are `trust`, so no password is needed [IP1]. Exec runs as the image's default user unless `User` is set [D3], so pass the role explicitly with `--username`.
- **MariaDB authentication.** The image creates `root` with the password from `MARIADB_ROOT_PASSWORD` [MV]. The MariaDB docs' own backup example is `sh -c 'mariadb-dump --all-databases -u root -p"$MARIADB_ROOT_PASSWORD"'` [MB]. That puts the password on the dump tool's command line, which the same docs call insecure: "Specifying a password on the command line should be considered insecure" [MD].
  - Better: `MYSQL_PWD`, the "default password when connecting" [ME]. The image's entrypoint uses it the same way (`MYSQL_PWD=$MARIADB_ROOT_PASSWORD docker_exec_client`) [IM2]. The docs add that "it is strongly recommended to use a more secure method" [ME].
  - Or an option file passed with `--defaults-extra-file`, which "must be given as the first argument" [MD].
  - The `healthcheck` user and its `.my-healthcheck.cnf` file are no use for dumps: the user has "USAGE privileges" only [MH][IM3].
- **Keeping the password out of process lists.** Exec "inherits the environment variables that are set at the time the container is created" [D1]. So a command of the form `sh -c 'MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb-dump ...'` carries only the variable's name. `ExecInspect` exposes the exec's `entrypoint` and `arguments` [D3], so anything written into the arguments is readable through the API; the name of a variable is harmless there.
- **One-off container.** Possible with `docker run --rm --network ...` [D4], but PostgreSQL then needs the password. The libpq docs say of `PGPASSWORD`: "not recommended for security reasons, as some operating systems allow non-root users to see process environment variables via ps; instead consider using a password file" [LE]. The password file must not be readable by group or others, or it is ignored [LP].

### 3. Streaming and compression

- **Exec streams.** With the TTY off, the Engine API stream "is multiplexed to separate out stdout and stderr": 8-byte header (stream type, then a big-endian `uint32` size), then the payload [D3]. With a TTY, "the stream is not multiplexed" and is "the raw data from the process PTY" [D3]. A dump must never be taken through a TTY.
- **PostgreSQL built-in compression.** Custom format "is also compressed by default" [PD18]. Versions differ:
  - 14 and 15: `-Z 0..9` only; the level of gzip-style compression [PD14][PD15].
  - 16, 17, 18: `-Z method[:detail]` with `gzip`, `lz4`, `zstd` or `none`; default for custom format is "gzip at a moderate level" [PD16][PD17][PD18]. LZ4 and Zstandard were added in 16 [R16].
  - `zstd` long mode "may improve the compression ratio, at the cost of increased memory use" [PD18].
- **What the image is built with.** The Alpine image configures PostgreSQL `--with-lz4` and `--with-zstd` [IP4]. The Debian packaging lists `liblz4-dev`, `libzstd-dev` and `zlib1g-dev` as build dependencies [IP5]. Leaving `-Z` at its default avoids depending on either and works the same on 14 to 18.
- **MariaDB has no dump-side compression of the file.** Its `--compress` option is "compression in the server/client protocol" [MD]. The dump is plain SQL on stdout. Two ways to compress:
  - In the container: `zstd` is installed in the image "for .sql.zst docker-entrypoint-initdb.d files", and the entrypoint also uses `gunzip` and `xzcat` [IM4][IM2]. A pipeline needs `bash -o pipefail` (see question 6).
  - In Pantalan, on the stream as it arrives. No shell, no pipeline, and the exec's exit code is the dump tool's own.
- **Memory.** `mariadb-dump` buffers a whole table in memory only with `--skip-quick` [MD]. On the Pantalan side the stream must be copied to disk as it arrives, not held in memory. PostgreSQL's docs state no memory figures for `pg_dump`.
- **Load on the Database.** `mariadb-dump` uses a single thread; "the dump is done sequentially, on a per-table basis, causing a full table scan" [MD]. `pg_dump` opens one connection unless `--jobs` is used, which only the directory format allows [PD18].

### 4. Restoring into the same live Database

**PostgreSQL**

- **Two modes.** `pg_restore --clean` issues "commands to DROP all the objects that will be restored" before recreating them; `--if-exists` silences "does not exist" errors [PR]. Objects that are in the Database but not in the archive are left alone. `--create --clean` instead will "drop and recreate the target database before connecting to it" [PR].
- **`--create` names its own target.** With `--create`, "the database named with -d is used only to issue the initial DROP DATABASE and CREATE DATABASE commands. All data is restored into the database name that appears in the archive" [PR]. So `--create` cannot restore into a differently named scratch database.
- **Errors.** By default `pg_restore` continues after an SQL error and prints a count at the end; `--exit-on-error` stops at the first one [PR]. Its exit code is 1 if any error was counted [SRC3].
- **All or nothing.** `--single-transaction` wraps the restore in `BEGIN`/`COMMIT`, "ensures that either all the commands complete successfully, or no changes are applied", and "implies --exit-on-error" [PR]. It cannot be combined with `--create` [SRC3] or with `--jobs` [PR].
- **Input.** With no filename, "the standard input is used" [PR]. So the archive can be sent through exec's stdin. Parallel restore (`--jobs`) needs "a regular file or directory (not, for example, a pipe or standard input)" [PR].
- **Dropping a database that is in use.** `DROP DATABASE` "cannot be executed while you are connected to the target database. (Connect to postgres or any other database to issue this command.)" and fails if anyone else is connected, unless `WITH (FORCE)` is used [DD]. `FORCE` exists from PostgreSQL 13 [R13]; the 12 docs do not have it [DD12]. So it is available on 14 to 18. It does not work "if prepared transactions, active logical replication slots or subscriptions are present" [DD]. `DROP DATABASE` "cannot be executed inside a transaction block" [DD].
- **`pg_terminate_backend`.** Ends one session by process ID; "only superusers can terminate superuser backends" [FA]. `FORCE` does this for every session of the database, so Pantalan does not need to call it itself on 14 to 18.
- **Renaming.** `ALTER DATABASE ... RENAME TO` works when run from another database: "The current database cannot be renamed" [AD].
- **Roles.** "Before restoring an SQL dump, all the users who own objects or were granted permissions on objects in the dumped database must already exist" [PB]. In a same-Database restore they normally do. `--no-owner` and `--no-privileges` skip ownership and grants; with `--no-owner` the connecting user "will own all the created objects" [PR].
- **Empty target.** Restore into a database made from `template0`, not `template1`, or objects added to `template1` collide [PD18][PB].
- **Plain dumps.** `psql` "will continue to execute after an SQL error" unless `ON_ERROR_STOP` is set, in which case it exits with status 3; `-X` skips the startup file; `--single-transaction` makes it all or nothing [PB][PS].
- **Trust.** "Restoring a dump causes the destination to execute arbitrary code of the source superusers' choice" [PR]. A restore of a file the Admin uploads would need this warning. Restoring Pantalan's own backups of the same Database does not add risk.

**MariaDB**

- **What the dump drops.** `--opt` is on by default and includes `--add-drop-table` ("Add a DROP TABLE before each create") [MD]. So tables in the dump are replaced, and tables that are not in the dump survive. `--add-drop-database` adds "a DROP DATABASE before each create" and only has an effect with `--databases` or `--all-databases` [MD]; with it, nothing in that database survives.
- **How to load.** "To restore a backup created with mariadb-dump, use the mariadb client to import the dump: `mariadb db_name < backup-file.sql`" [MD]. A dump made with `--databases` carries its own `CREATE DATABASE` and `USE` [MD].
- **Errors midway.** The client stops at the first SQL error unless `--force` ("Continue even if we get an SQL error") is given [MC]. What was done before the error stays done: DDL statements "cause an implicit commit ... even if the statement fails with an error, the transaction is committed" [MI]. There is no all-or-nothing restore for MariaDB. A failed restore leaves the Database partly restored.
- **Connections in use.** A table used by an open transaction holds a metadata lock "until the end of transaction"; a DDL statement on it "is queued, and has to wait" [ML]. `DROP TABLE` waits in "Waiting for table metadata lock" [MDT]. The wait is bounded by `lock_wait_timeout`, whose default is 31536000 seconds (one year) [ML]. A restore can therefore hang behind one idle App transaction unless Pantalan sets a short timeout for its session or the Apps are stopped first.
- **Users and grants.** A dump of one database contains none. "When a database is dropped, user privileges on the database are not automatically dropped" [MDD], so the App's user keeps its access across a drop-and-reload.
- **After loading an older dump.** Run `mariadb-upgrade` "after restoring a backup taken on an older MariaDB version into a newer one"; when the dump included system tables, run it with `--force` [MU]. Not needed for a dump of one application database into the same version.

### 5. Version compatibility

**PostgreSQL**

- "The output of pg_dump can be expected to load into PostgreSQL server versions newer than pg_dump's version" [PD18].
- "pg_dump can also dump from PostgreSQL servers older than its own version" (back to 9.2 for 17 and 18; back to 8.0 for 14) [PD18][PD17][PD14].
- "pg_dump cannot dump from PostgreSQL servers newer than its own major version; it will refuse to even try" [PD18].
- "It is not guaranteed that pg_dump's output can be loaded into a server of an older major version, not even if the dump was taken from a server of that version" [PD18].
- For upgrades: "It is recommended that you use the pg_dump and pg_dumpall programs from the newer version of PostgreSQL" [UP].
- **Archive format versions.** The custom archive header carries a format version. `pg_restore` fails with "unsupported version (%d.%d) in file header" when the file's version is above its own maximum [SRC1]. The source sets that version to 1.14 in PostgreSQL 14 and 15, 1.15 in 16, and 1.16 in 17 and 18 [SRC2]. So an archive made by 16 cannot be read by the `pg_restore` of 15, and one made by 17 cannot be read by 16. Newer reads older.
- **`\restrict` in plain output.** Since the August 2025 minor releases, `pg_dump` emits a `psql` `\restrict` command "before any data coming from the source server" [R176][PS]. This affects plain-format dumps, and scripts written by `pg_restore -f`, when read by an older `psql`. It is one more reason to store custom format and restore with the Database's own tools.

**MariaDB**

- Logical backups "can be restored on other hardware configurations, MariaDB versions or even on another DBMS" [MO]. The docs read give no stricter rule for loading a newer dump into an older MariaDB.
- **Sandbox line.** From 10.6.18, 10.11.8, 11.0.6, 11.1.5, 11.2.4 and 11.4.2, `mariadb-dump` "adds a new sandbox command to the top of every dump file. This command cannot be interpreted by MariaDB command line client versions that do not have the sandbox command, or by MySQL command line clients, and an error will be generated in these clients" [MR1][MR2][MC]. The line is `/*M!999999\- enable the sandbox mode */` [MS1]. It is written unless XML output is chosen [MS1].
- Every MariaDB image published today (10.11.20, 11.4.14, 11.8.10, 12.3.4 and the 13.x rolling releases) is past those versions [IM5], so the Database's own `mariadb` client always understands its own dumps. An Admin who downloads a backup and loads it with an old client or with MySQL's `mysql` will hit the error.
- **`mysql` and `mariadb` client names.** See question 2: the `mysql*` names are gone from the image at 11.0 [MD].
- MariaDB 10.6 is no longer among the published image versions [IM5].

### 6. Telling a good dump from a bad one

- **Exit code of the exec.** `ExecInspect` returns `Running` (boolean) and `ExitCode` (integer) [D3]. Pantalan reads the stream to its end, then inspects. For `docker run`, the CLI docs spell out that 125, 126 and 127 are Docker's own and "any exit code other than 125, 126, and 127 represent the exit code of the provided container command" [D2]. The `docker exec` CLI page does not have such a section [D1].
- **Exit code of the tools.** `mariadb-dump` defines its exit codes in source: 1 usage, 2 server error, 3 consistency check, 4 out of memory, 5 write error on the output file, 6 illegal table [MS1]. It checks the output stream for write errors and exits with 5 [MS1]. `pg_restore` returns 1 when any error was counted [SRC3]. `psql` documents 0, 1, 2 and 3 [PS]. The `pg_dump` reference page has no exit-status section [PD18].
- **Shell pipelines.** In Bash the status of a pipeline is that of its last command "unless the pipefail option is enabled"; with `pipefail`, it is "the value of the last (rightmost) command to exit with a non-zero status, or zero if all commands in the pipeline exit successfully" [B2][B1]. So `mariadb-dump ... | gzip` without `pipefail` reports success when the dump failed. Both images' entrypoints are Bash scripts, and the Alpine PostgreSQL image installs `bash` explicitly [IP2][IM2][IP4]. `pipefail` is a Bash option; plain `sh` may not have it.
- **Trailer lines.**
  - PostgreSQL plain format ends with `-- PostgreSQL database dump complete` [SRC1]. In releases with `\restrict`, an `\unrestrict` line follows it, so it is no longer the last line [SRC1].
  - `mariadb-dump` ends with `-- Dump completed on <date>`; with `--skip-dump-date` the line is `-- Dump completed` [MD][MS1]. It is a comment, so `--skip-comments` and `--compact` remove it [MD].
- **`pg_restore --list`.** Lists "the table of contents of the archive" [PR] and fails on a file that is not an archive ("did not find magic string in file header") or is too new [SRC1]. It needs no database connection.
- **Temp file, then rename.** Neither tool protects a partial file. `mariadb-dump --result-file` says so outright: "The result file is created and its previous contents overwritten, even if an error occurs while generating the dump" [MD]. Write to a temporary name and rename only after every check passes.

## Recommendation for Pantalan

Both engines: one exec in the Database's container, `Tty: false`, stdout and stderr attached. Copy stdout to `<name>.tmp` on the Node as it arrives. Keep stderr. Read `ExitCode` from `ExecInspect` after the stream ends. Record the engine's full version with the backup.

### PostgreSQL

Dump:

```
pg_dump --username=<superuser> --dbname=<database> --format=custom
```

- No password: the socket inside the container is `trust` [IP1].
- No `-Z`: the default compression is the same on 14 to 18 [PD14][PD18].
- No `--clean`, `--create`, `--no-owner`: for an archive they are restore-time choices [PD18].

Restore (the live data is touched only after the new copy has loaded):

1. Create an empty scratch database from `template0`, owned by the same role as the original [PD18].
2. Send the archive to exec's stdin: `pg_restore --username=<superuser> --dbname=<scratch> --exit-on-error`. Exit code 0 is required [PR][SRC3].
3. Connected to `postgres`: `DROP DATABASE <database> WITH (FORCE)`, then `ALTER DATABASE <scratch> RENAME TO <database>` [DD][AD]. Apps lose their connections here and reconnect.
4. `ANALYZE` [PB].

If step 2 fails, drop the scratch database; nothing else changed. This needs free space for a second copy. Database-level settings (`ALTER DATABASE ... SET`) are not carried over, because they come only with `--create` [PR].

Lighter alternative when disk is short: `pg_restore --clean --if-exists --single-transaction --dbname=<database>`. It is all or nothing [PR], but objects created after the backup survive, and it waits on locks held by Apps.

### MariaDB

Dump:

```
sh -c 'MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb-dump --user=root \
  --single-transaction --routines --events --hex-blob \
  --add-drop-database --databases <database>'
```

- `--quick` and `--triggers` are already on [MD].
- Compress the stream in Pantalan (gzip), so the exit code is `mariadb-dump`'s own.
- The password is named, not passed [D1][IM2]. This needs Pantalan to create the container with `MARIADB_ROOT_PASSWORD` set.

Restore:

1. Take a fresh backup first. A MariaDB restore cannot be rolled back [MI].
2. Stop the Project's Apps that use the Database, or accept that the restore waits on their open transactions [ML].
3. Send the file to exec's stdin: `sh -c 'MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb --user=root'`. No `--force`, so it stops at the first error [MC]. The file drops and recreates the database itself [MD].
4. On failure, tell the Admin the Database is partly restored and offer the backup from step 1.

### A backup is good when

1. The exec's `ExitCode` is 0 and `Running` is false [D3].
2. The stream ended without a transport error and the file is not empty.
3. PostgreSQL: `pg_restore --list` on the file (through exec's stdin) exits 0 [PR]. MariaDB: the last non-empty line of the uncompressed dump starts with `-- Dump completed` [MS1].
4. Only then: rename `<name>.tmp` to its final name, and apply "keep the last N".

A backup that fails any check is deleted and reported with its stderr.

### Decisions this note leaves open

- **Which databases are in a backup.** The commands above dump the one database Pantalan created. Databases the Admin creates by hand inside the same Database are not included. `pg_dumpall` and `--all-databases` would include them but bring roles, users and system tables into the restore.
- **Roles and users.** Add `pg_dumpall --globals-only` [PA] or `mariadb-dump --system=users` [MD] as a second file only if backups must be restorable into a new Database.
- **MyISAM, Aria and MEMORY tables.** Not consistent under `--single-transaction` [MD]. Either say so in the Dashboard or offer a locking backup.
- **Where the file is written when Pantalan is not on the Node.** The exec stream reaches whatever speaks to the Node's Docker; the temp-file-and-rename rule applies wherever it lands.

## Unverified

- **`pg_dump` exit status.** The reference page has no exit-status section [PD18]. That it exits non-zero on failure was not confirmed from a doc page; the source was not read for this.
- **Whether `pg_restore --list` catches a truncated archive.** It reads the header and table of contents [PR]. Whether it fails when table data is cut off after the table of contents was not confirmed. A stronger check, converting the whole archive to a script with `pg_restore --file=/dev/null`, is an inference from the docs and was not tested.
- **`docker exec` (CLI) exit code.** Documented for `docker run` [D2], not on the `docker exec` page [D1]. Pantalan uses the Engine API field, which is documented [D3].
- **Exec stream format.** The multiplexed format is described under container attach in the API definition; `ExecStart` lists the same media types [D3]. That exec frames are identical was not tested.
- **`pg_dump` custom format written to a pipe.** The docs say stdout is allowed for file-based formats [PD18]. Any difference from an archive written to a seekable file (for example for selective or parallel restore) was not checked.
- **Compression libraries in the Debian PostgreSQL image.** Build dependencies list lz4, zstd and zlib [IP5]; the configure flags of the Debian package were not read. The Alpine flags were [IP4].
- **`\restrict` in branches other than 17.** Read in the 17.6 release notes only [R176]; the matching 14, 15 and 16 minor releases were not opened.
- **`mariadb` client exit code after an error in batch mode.** The docs say only that `--force` continues [MC]; the source shows batch mode does not ignore errors [MS2]. The exact exit code was not confirmed.
- **`DROP PROCEDURE`/`DROP EVENT` statements in a `--routines --events` dump.** Not stated on the `mariadb-dump` page. `--add-drop-database` makes it moot.
- **MariaDB: loading a dump from a newer major version into an older one.** No rule found in the docs read; the upgrade-paths and downgrade pages were not read.
- **`--system=users`: first version that has it.** Not stated on the page read [MD].
- **Password visibility with `MYSQL_PWD`.** The MariaDB docs call it less than ideal without saying why [ME]. Who can read a process's environment inside a container was not checked against a Docker source.
- **PostgreSQL 14 and the official image.** postgresql.org lists 14 as unsupported and 19 as current (released 2026-11-19, per the banner on the docs pages) [PD18]. Whether the `postgres:14` image is still built was not confirmed. PostgreSQL 19's pages were not compared in detail; its `pg_dump` page has the same `-Z` and compatibility text [PD19].
- **Tar format to stdout**, and memory use of `pg_dump`: not stated in the pages read.
- Nothing here was run. Every command is read from documentation or source.

## Sources

PostgreSQL docs
- [PD18] https://www.postgresql.org/docs/18/app-pgdump.html
- [PD17] https://www.postgresql.org/docs/17/app-pgdump.html
- [PD16] https://www.postgresql.org/docs/16/app-pgdump.html
- [PD15] https://www.postgresql.org/docs/15/app-pgdump.html
- [PD14] https://www.postgresql.org/docs/14/app-pgdump.html
- [PD19] https://www.postgresql.org/docs/19/app-pgdump.html
- [PA] https://www.postgresql.org/docs/18/app-pg-dumpall.html
- [PR] https://www.postgresql.org/docs/18/app-pgrestore.html (14 read for `--single-transaction`: same text)
- [PB] https://www.postgresql.org/docs/18/backup-dump.html
- [PS] https://www.postgresql.org/docs/18/app-psql.html (`ON_ERROR_STOP`, Exit Status, `\restrict`)
- [DD] https://www.postgresql.org/docs/18/sql-dropdatabase.html
- [DD12] https://www.postgresql.org/docs/12/sql-dropdatabase.html
- [AD] https://www.postgresql.org/docs/18/sql-alterdatabase.html
- [FA] https://www.postgresql.org/docs/18/functions-admin.html (`pg_terminate_backend`)
- [LE] https://www.postgresql.org/docs/18/libpq-envars.html
- [LP] https://www.postgresql.org/docs/18/libpq-pgpass.html
- [UP] https://www.postgresql.org/docs/18/upgrading.html
- [R13] https://www.postgresql.org/docs/release/13.0/ ("Allow DROP DATABASE to disconnect sessions ... enabled by the FORCE option")
- [R16] https://www.postgresql.org/docs/release/16.0/ ("Add LZ4 and Zstandard compression to pg_dump")
- [R176] https://www.postgresql.org/docs/release/17.6/ ("Prevent pg_dump scripts from being used to attack the user running the restore")

PostgreSQL source
- [SRC1] https://github.com/postgres/postgres/blob/REL_18_STABLE/src/bin/pg_dump/pg_backup_archiver.c (trailer line, `\restrict`, header checks)
- [SRC2] https://github.com/postgres/postgres/blob/REL_18_STABLE/src/bin/pg_dump/pg_backup_archiver.h (`K_VERS_MINOR`; the same file on `REL_14_STABLE` to `REL_17_STABLE`)
- [SRC3] https://github.com/postgres/postgres/blob/REL_18_STABLE/src/bin/pg_dump/pg_restore.c (exit code, `-C` with `-1`)

PostgreSQL image
- [IP1] https://github.com/docker-library/docs/blob/master/postgres/content.md
- [IP2] https://github.com/docker-library/postgres/blob/master/docker-entrypoint.sh
- [IP3] https://github.com/docker-library/postgres/blob/master/Dockerfile-debian.template
- [IP4] https://github.com/docker-library/postgres/blob/master/Dockerfile-alpine.template
- [IP5] https://salsa.debian.org/postgresql/postgresql/-/tree/18/debian (`control`, `postgresql-client-18.install`)

MariaDB docs
- [MD] https://mariadb.com/docs/server/clients-and-utilities/backup-restore-and-import-clients/mariadb-dump
- [MC] https://mariadb.com/docs/server/clients-and-utilities/mariadb-client/mariadb-command-line-client
- [ME] https://mariadb.com/docs/server/server-management/install-and-upgrade-mariadb/configuring-mariadb/mariadb-environment-variables
- [ML] https://mariadb.com/docs/server/reference/sql-statements/transactions/metadata-locking
- [MI] https://mariadb.com/docs/server/reference/sql-statements/transactions/sql-statements-that-cause-an-implicit-commit
- [MDD] https://mariadb.com/docs/server/reference/sql-statements/data-definition/drop/drop-database
- [MDT] https://mariadb.com/docs/server/reference/sql-statements/data-definition/drop/drop-table
- [MU] https://mariadb.com/docs/server/clients-and-utilities/deployment-tools/mariadb-upgrade
- [MO] https://mariadb.com/docs/server/server-usage/backup-and-restore/backup-and-restore-overview
- [MB] https://mariadb.com/docs/server/server-management/automated-mariadb-deployment-and-administration/docker-and-mariadb/container-backup-and-restoration
- [MH] https://mariadb.com/docs/server/server-management/automated-mariadb-deployment-and-administration/docker-and-mariadb/using-healthcheck-sh
- [MV] https://mariadb.com/docs/server/server-management/automated-mariadb-deployment-and-administration/docker-and-mariadb/mariadb-server-docker-official-image-environment-variables
- [MR1] https://mariadb.com/docs/release-notes/community-server/10.11/10.11.8
- [MR2] https://mariadb.com/docs/release-notes/community-server/10.6/10.6.18

MariaDB source
- [MS1] https://github.com/MariaDB/server/blob/11.8/client/mysqldump.cc (sandbox line, "Dump completed", `EX_*` exit codes)
- [MS2] https://github.com/MariaDB/server/blob/11.8/client/mysql.cc (sandbox command, batch-mode error handling)

MariaDB image
- [IM1] https://github.com/docker-library/docs/blob/master/mariadb/content.md
- [IM2] https://github.com/MariaDB/mariadb-docker/blob/master/docker-entrypoint.sh (and `10.11/docker-entrypoint.sh`)
- [IM3] https://github.com/MariaDB/mariadb-docker/blob/master/healthcheck.sh
- [IM4] https://github.com/MariaDB/mariadb-docker/blob/master/11.8/Dockerfile (and `10.11/Dockerfile`)
- [IM5] https://github.com/MariaDB/mariadb-docker/blob/master/versions.json

Docker
- [D1] https://docs.docker.com/reference/cli/docker/container/exec/
- [D2] https://docs.docker.com/engine/containers/run/ ("Exit status")
- [D3] https://github.com/moby/moby/blob/master/api/swagger.yaml (Engine API: `ExecCreate`, `ExecStart`, `ExecInspect`, "Stream format")
- [D4] https://docs.docker.com/reference/cli/docker/container/run/

Bash
- [B1] https://www.gnu.org/software/bash/manual/html_node/The-Set-Builtin.html
- [B2] https://www.gnu.org/software/bash/manual/html_node/Pipelines.html
