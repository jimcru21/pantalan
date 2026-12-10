# Database Sizes: limits and engine settings for PostgreSQL and MariaDB

Researched 2026-12-10 for issue #195 ("Propose a Size table ... and for each Size the settings to set in PostgreSQL and MariaDB").
Sources are primary: the PostgreSQL and MariaDB manuals, Docker's docs and Engine API definition, the kernel cgroup v2 doc, and the docs and entrypoint scripts of the official `postgres` and `mariadb` images. Numbers in brackets point to the Sources list at the end.
Every value is marked **documented** (the source states it) or **derived** (arithmetic done here from a documented rule). The PostgreSQL wiki is used once and is labelled secondary.
Nothing here was measured: no container was started for this note.

## Answer

**Offer five Sizes, from Small (0.5 CPU, 256 MB) to 2XLarge (2 CPU, 4 GB). Pass every engine setting as a command-line flag in the container's command. Set the memory limit with swap off and keep the `unless-stopped` restart policy Apps already use. Do not offer anything below Small until it has been measured.**

The facts that decide it:

1. **Neither engine's defaults fit Small.** PostgreSQL's default `shared_buffers` is 128 MB [PG1], half of a 256 MB limit, and its default `effective_cache_size` is 4 GB [PG3], more than every Size. MariaDB's defaults give 128 MiB each to the InnoDB buffer pool, the Aria page cache and the MyISAM key buffer [M2][M8][M9], 384 MiB of cache caps against a 256 MB limit. So a Size must always set the engine's memory settings, not only the container limits.
2. **The manuals' rules of thumb assume a dedicated machine with at least 1 GB and say so.** PostgreSQL: 25% of memory for `shared_buffers` "if you have a dedicated database server with 1GB or more of RAM", and "a smaller percentage" below that [PG1]. MariaDB: buffer pool "up to 80% of the total memory" on a dedicated machine [M2][M4], "about 60% to 70% of available RAM", and "lower percentages" under 4 GB [M5]. The tables below apply the smaller fractions and show the arithmetic.
3. **CPU over the limit is throttled; memory over the limit is an OOM kill.** `--cpus` is a CFS quota that the container "is limited to before being throttled" [D1]. `--memory` is a hard limit, and "if an out-of-memory (OOM) error occurs, the kernel kills processes in a container" [D1][K1]. Both engines recover from their logs at the next start [PG4][PG13][M11], so the cost is dropped connections and downtime, not lost committed data.
4. **Both official images pass command-line flags straight to the engine.** If the first argument starts with `-`, each entrypoint puts the engine binary in front and runs it with those arguments [PI2][MI2]. PostgreSQL takes `-c name=value` [PG10][PI1]; MariaDB takes `--name=value` [M3][MI1]. No file has to be mounted from the Node.
5. **A Size change needs a restart in both engines.** `shared_buffers` and `max_connections` "can only be set at server start" in PostgreSQL [PG1][PG2]. In MariaDB the buffer pool and `max_connections` are dynamic, but `innodb_log_buffer_size` and `aria_pagecache_buffer_size` are not [M2][M3][M8], and the flags live in the container's command, which Docker's update call does not cover [D4]. "Changing Size restarts the Database" is the right rule.

## Proposed Sizes

Derived. The only fixed point was Small = 0.5 CPU / 256 MB. Memory doubles at each step so each engine table stays a simple function of memory.

| Size | CPU (`--cpus`) | Memory (`--memory`) | `--memory-swap` | Intended for |
|---|---|---|---|---|
| Small | 0.5 | 256 MB | 256 MB (no swap) | One small App, staging, hobby data |
| Medium | 1 | 512 MB | 512 MB | A few Apps of one Project |
| Large | 1 | 1 GB | 1 GB | First Size where the manuals' own rules apply unchanged (PostgreSQL's 25% rule starts at 1 GB [PG1]) |
| XLarge | 2 | 2 GB | 2 GB | Heavier queries; first Size with parallel query on |
| 2XLarge | 2 | 4 GB | 4 GB | First Size at MariaDB's 4 GB mark [M5] |

- **Anything smaller than Small?** Not recommended yet. Docker accepts limits down to 6 MB [D1], PostgreSQL's `shared_buffers` goes down to 128 kB [PG1] and MariaDB's buffer pool to about 6 MB [M1], so a 128 MB Size is not ruled out by any documented minimum. But no source read gives the memory an idle engine needs outside those caches (see "Minimum memory"), so a smaller Size would be a guess. Measure Small first.
- **CPU is a ceiling, not a reservation.** With `--cpus="1.5"` "the container is guaranteed at most one and a half of the CPUs" [D1]. Several Databases at their limit still share the Node's cores.
- **Sizes larger than the Node.** Whether Docker refuses a `--cpus` or `--memory` larger than the Node has was not checked. Pantalan should compare the Size with the Node's CPU count and memory itself before it offers it.

## PostgreSQL settings per Size

Read from the manual for PostgreSQL 19, which is what `/docs/current` served on the day [PG1].

| Setting | Small (256 MB) | Medium (512 MB) | Large (1 GB) | XLarge (2 GB) | 2XLarge (4 GB) | Default [PG1][PG2][PG3] |
|---|---|---|---|---|---|---|
| `shared_buffers` | 40MB | 80MB | 256MB | 512MB | 1GB | 128MB |
| `effective_cache_size` | 128MB | 256MB | 768MB | 1536MB | 3GB | 4GB |
| `max_connections` | 30 | 50 | 100 | 150 | 200 | 100 |
| `work_mem` | 4MB | 5MB | 5MB | 6MB | 10MB | 4MB |
| `maintenance_work_mem` | 16MB | 32MB | 64MB | 128MB | 256MB | 64MB |
| `autovacuum_work_mem` | 8MB | 16MB | 32MB | 64MB | 128MB | -1 (use `maintenance_work_mem`) |
| `max_parallel_workers_per_gather` | 0 | 0 | 0 | 1 | 1 | 2 |
| `max_parallel_maintenance_workers` | 0 | 0 | 0 | 1 | 1 | 2 |
| Container `--shm-size` | default (64 MB) | default | default | 256 MB | 512 MB | 64 MB [D4][D5] |

Left at their defaults on purpose: `wal_buffers` (-1 picks 1/32 of `shared_buffers` [PG7]), `hash_mem_multiplier` (2.0 [PG1]), `max_worker_processes` (8 [PG1]), `autovacuum_max_workers` (3 [PG8]), `huge_pages` (`try`, falls back by itself [PG1]), `restart_after_crash` (on [PG9]).

How each row was derived:

- **`shared_buffers`.** Documented rule: "If you have a dedicated database server with 1GB or more of RAM, a reasonable starting value for shared_buffers is 25% of the memory in your system"; "On systems with less than 1GB of RAM, a smaller percentage of RAM is appropriate"; more than 40% is unlikely to help [PG1]. The manual gives no figure for "smaller". The PostgreSQL wiki (secondary source) says "closer to 15% is more typical there" [PGW]. Derived: 15% under 1 GB, 25% from 1 GB. 256 x 0.15 = 38.4, rounded to 40MB. 512 x 0.15 = 76.8, rounded to 80MB. 1024 x 0.25 = 256MB. 2048 x 0.25 = 512MB. 4096 x 0.25 = 1GB.
- **`effective_cache_size`.** Documented: it is the planner's assumption about the disk cache available to one query, counts both shared buffers and the kernel's cache, and "has no effect on the size of shared memory allocated" [PG3]. The manual gives no rule. The wiki (secondary) says "1/2 of total memory would be a normal conservative setting, and 3/4 of memory is a more aggressive but still reasonable amount" [PGW]. Derived: 1/2 of the limit under 1 GB, 3/4 from 1 GB. The base is the container's limit, because page cache is charged to the container's cgroup (see "Docker limits"). It must be set: the 4 GB default would tell the planner a Small Database has 16 times its real memory.
- **`max_connections`.** Documented: default 100; PostgreSQL "sizes certain resources based directly on the value of max_connections", and raising it raises shared memory [PG2]. On memory pressure the manual says "it may be better to reduce max_connections and instead make use of external connection-pooling software" [PG4]. No formula is documented. Derived, as a product choice: 30, 50, 100, 150, 200. Three of these are held back for superusers by default (`superuser_reserved_connections` = 3 [PG12]).
- **`work_mem`.** Documented: default 4MB; a query can run several sorts or hashes at once and many sessions can do so together, so "the total memory used could be many times the value of work_mem"; hash operations may use `work_mem` x `hash_mem_multiplier` (2.0) [PG1]. No formula is documented. Derived: let half the connections run one `work_mem`-sized operation at once inside a quarter of the limit: `work_mem` = (limit x 0.25) / (`max_connections` / 2), rounded down to a whole MB. Small 64 / 15 = 4.27, so 4MB. Medium 128 / 25 = 5.12, so 5MB. Large 256 / 50 = 5.12, so 5MB. XLarge 512 / 75 = 6.83, so 6MB. 2XLarge 1024 / 100 = 10.24, so 10MB.
- **`maintenance_work_mem` and `autovacuum_work_mem`.** Documented: default 64MB; one session runs one such operation at a time; "when autovacuum runs, up to autovacuum_max_workers times this memory may be allocated", and `autovacuum_work_mem` exists to control that separately [PG1]. Derived: `maintenance_work_mem` = limit / 16 and `autovacuum_work_mem` = limit / 32, so three autovacuum workers together take at most 3/32 of the limit (24 MB on Small).
- **Parallel workers.** Documented: each parallel worker "has roughly the same impact on the system as an additional user session", `work_mem` applies to each worker separately, and 0 disables parallel query [PG1]. Derived: 0 where the Size has one CPU or less, since a second process gets no second core; 1 at 2 CPUs (leader plus one worker).
- **`--shm-size`.** Documented: `dynamic_shared_memory_type` `posix` allocates with `shm_open`, and parallel queries allocate extra shared memory through that method [PG1]. The image docs warn that "the default /dev/shm size for containers is 64MB" and that exhausting it gives `could not resize shared memory segment ... No space left on device`, and suggest `--shm-size=256MB` [PI1]. Docker confirms the 64 MB default [D4][D5]. Derived: keep the default where parallel query is off; 256 MB and 512 MB (the Size's `shared_buffers`) where it is on. Whether non-parallel workloads can also fill 64 MB of `/dev/shm` was not checked.

Memory budget check (derived; MB): `shared_buffers` + 3 x `autovacuum_work_mem` + `maintenance_work_mem` + (`max_connections` / 2) x `work_mem`.

| Size | Sum | Share of limit |
|---|---|---|
| Small | 40 + 24 + 16 + 15 x 4 = 140 | 55% |
| Medium | 80 + 48 + 32 + 25 x 5 = 285 | 56% |
| Large | 256 + 96 + 64 + 50 x 5 = 666 | 65% |
| XLarge | 512 + 192 + 128 + 75 x 6 = 1282 | 63% |
| 2XLarge | 1024 + 384 + 256 + 100 x 10 = 2664 | 65% |

The rest is headroom for what the manual does not quantify: the base memory of each connection's process, catalog caches, `temp_buffers` (up to 8MB per session that uses temporary tables [PG1]), hash operations at twice `work_mem`, and the page cache. This budget is a planning aid, not a bound. The manual is explicit that query memory has no hard cap [PG1].

## MariaDB settings per Size

Values use MariaDB's suffixes (`M` = 1024^2 bytes [M3]).

| Setting | Small (256 MB) | Medium (512 MB) | Large (1 GB) | XLarge (2 GB) | 2XLarge (4 GB) | Default | Dynamic? |
|---|---|---|---|---|---|---|---|
| `innodb_buffer_pool_size` | 64M | 160M | 384M | 896M | 2048M | 128M [M2] | Yes [M2] |
| `max_connections` | 30 | 50 | 100 | 150 | 200 | 151 [M3] | Yes [M3] |
| `aria_pagecache_buffer_size` | 8M | 16M | 32M | 64M | 128M | 128M [M8] | No [M8] |
| `key_buffer_size` | 1M | 1M | 8M | 16M | 16M | 128M [M9] | Yes [M9] |
| `innodb_log_buffer_size` | 4M | 8M | 16M | 16M | 16M | 16M [M2] | No [M2] |
| `tmp_memory_table_size` and `max_heap_table_size` | 4M | 8M | 8M | 8M | 8M | 16M each [M3] | Yes [M3] |
| `sort_buffer_size` | 512K | 1M | 1M | 1M | 1M | 2M [M3] | Yes [M3] |

Left at their defaults on purpose: `performance_schema` (OFF, and not dynamic [M6]; when on, "some memory is allocated dynamically, depending on load, number of connections, number of tables open" [M7], with no figure given), `query_cache_type` (OFF [M3]; the manual says to keep it off "unless measurements show a clear benefit" [M5]), `join_buffer_size` (256K [M3]), `read_buffer_size` (128K [M3]), `read_rnd_buffer_size` (256K [M3]), `thread_stack` (299008 bytes, not dynamic [M3]), `table_open_cache` (2000 [M3]), `innodb_log_file_size` (96M on disk [M2]).

How each row was derived:

- **`innodb_buffer_pool_size`.** Documented rules: "can be set up to 80% of the total memory" on a machine that is entirely or primarily InnoDB [M2]; "You should set innodb_buffer_pool_size to about 80% of your memory", in an article that assumes "a dedicated server" [M4]; "about 60% to 70% of available RAM", "Hosts with less than 4 GB of RAM: Use lower percentages and leave extra headroom", and in containers "use the effective memory limit and leave headroom for the OS, filesystem cache, and temporary per-connection allocations" [M5]. The buffer pool page adds that too large a pool "can cause swapping, which more than undoes the benefits" [M1]. The manual gives no figure for "lower percentages". Derived: the fraction grows with the Size, 25%, 31%, 37.5%, 44%, 50%: 256 x 0.25 = 64M; 512 x 0.3125 = 160M; 1024 x 0.375 = 384M; 2048 x 0.4375 = 896M; 4096 x 0.5 = 2048M. Each was chosen so the budget below lands under 70% of the limit. The size "includes the memory allocated for the block descriptors" on current versions [M1].
- **`max_connections`.** Documented: default 151, range 10 to 100000, plus one reserved connection for a `SUPER` user [M3]; the limit allocates nothing by itself but raises the possible peak [M5]. Derived: same list as PostgreSQL, so a Size means the same thing in both engines.
- **`aria_pagecache_buffer_size`.** Documented: Aria holds internal temporary tables that spill to disk and the system tables; default 128M [M4][M8]; it is one of the four "biggest consumers" to reduce first [M5]. Derived: limit / 32.
- **`key_buffer_size`.** Documented: "If you don't use MyISAM tables explicitly (true for most users), you can set key_buffer_size to a very low value, like 64K" [M4]; "Keep key_buffer_size small, such as 16M to 64M, unless you use MyISAM indexes" [M5]. Derived: 1M on the two smallest Sizes, 8M and 16M above. An Admin whose App creates MyISAM tables gets slow index reads, not errors.
- **`innodb_log_buffer_size`.** Documented: default 16M, minimum 256K, not dynamic [M2]. Derived: 4M and 8M on the two smallest Sizes to return 12 MB and 8 MB; default above.
- **`tmp_memory_table_size`, `max_heap_table_size`, `sort_buffer_size`.** Documented: these are per connection [M4][M5]; an in-memory temporary table larger than the limit "is converted to an on-disk Aria or MyISAM table" [M3]; for the sort buffer, "Consider reducing where there are many small sorts, such as OLTP", with 16k as a suggested minimum [M3]; "Memory problems usually come from one of two causes: Global caches are too large. Per-connection buffers are too large for the current concurrency" [M5]. Derived: halved (quartered on Small) so the per-connection part of the budget stays in proportion.

Memory budget check (derived; MiB): fixed caches (buffer pool + Aria page cache + key buffer + log buffer) + `max_connections` x `thread_stack` + a quarter of the connections each using a full sort buffer, join buffer, read buffer, read-rnd buffer and in-memory temporary table.

| Size | Sum | Share of limit |
|---|---|---|
| Small | 77 + 8.6 + 8 x 5.1 = 127 | 49% |
| Medium | 185 + 14.3 + 13 x 9.6 = 324 | 63% |
| Large | 440 + 28.5 + 25 x 9.6 = 709 | 69% |
| XLarge | 992 + 42.8 + 38 x 9.6 = 1401 | 68% |
| 2XLarge | 2208 + 57.0 + 50 x 9.6 = 2746 | 67% |

Small is deliberately the loosest, because the idle footprint of `mariadbd` outside these buffers is not documented and weighs most there. As with PostgreSQL, this is a planning aid: packets can grow to `max_allowed_packet` (16M [M3]) per connection and a query can use more than one buffer of a kind.

One MariaDB-specific option, not proposed for the first version: `innodb_buffer_pool_size_auto_min` lets InnoDB shrink the buffer pool when Linux reports memory pressure; by default such events are ignored [M1][M2]. The image's entrypoint already prepares the cgroup's `memory.pressure` file for it [MI2]. It could soften OOM kills. It was not tested.

## Minimum memory per engine

**No source read states a minimum amount of RAM for either engine.** What the sources do give:

| | PostgreSQL | MariaDB |
|---|---|---|
| Smallest documented cache | `shared_buffers` "must be at least 128 kilobytes" [PG1] | Buffer pool minimum 320 pages; "the minimum is effectively innodb_buffer_pool_size=6m" at the default page size [M1] |
| Default cache | 128MB, "might be less if your kernel settings will not support it (as determined during initdb)" [PG1] | 128M buffer pool [M2], 128M Aria page cache [M8], 128M key buffer [M9] |
| Guidance for small memory | "a smaller percentage of RAM is appropriate" under 1 GB [PG1] | "Use lower percentages and leave extra headroom" under 4 GB; a separate procedure for "where RAM is 2GB or smaller" sizes the caches from the actual data size [M5] |
| Stated posture of the defaults | none found | "By default, MariaDB is configured to work on a desktop system and therefore use relatively few resources" [M4] |

Derived conclusion: 256 MB is workable on paper for both engines with the Small column above, and unworkable with defaults (MariaDB's three default caches alone can reach 384 MiB; whether they are allocated up front or as used was not verified). The real floor has to be measured: start each engine at Small, load it to `max_connections`, and read the container's peak memory.

## Docker limits: what happens when a Database exceeds its Size

**CPU: throttled, never killed.** `--cpus=<value>` is "the equivalent of setting --cpu-period=\"100000\" and --cpu-quota=\"150000\"" for 1.5; the quota is "the number of microseconds per --cpu-period that the container is limited to before being throttled" [D1]. In the Engine API this is `NanoCpus` [D4]. In cgroup v2 it is `cpu.max`, and `cpu.stat` reports `nr_throttled` and `throttled_usec` [K1], which is what a Dashboard graph of "CPU limit reached" would read. The effect on a Database is slower queries: at 0.5 CPU it may run 50 ms of every 100 ms.

**Memory: reclaim first, then an OOM kill inside the container.** `--memory` is a hard limit [D1]. In cgroup v2 it is `memory.max`: "If a cgroup's memory usage reaches this limit and can't be reduced, the OOM killer is invoked in the cgroup" [K1]. Docker: "By default, if an out-of-memory (OOM) error occurs, the kernel kills processes in a container" [D1]. The kill stays inside: an OOM killer invoked in a cgroup is "not going to kill any tasks outside of this cgroup" [K1]. The container's `State.OOMKilled` then reports "whether a process within this container has been killed because it ran out of memory since the container was last started" [D4].

What counts toward the limit (cgroup v2 `memory.stat`): anonymous memory, file cache, and `shmem`, defined as "cached filesystem data that is swap-backed, such as tmpfs, shm segments, shared anonymous mmap()s" [K1]. PostgreSQL's main shared memory is an anonymous `mmap` by default [PG1][PG4], so `shared_buffers` and anything written to `/dev/shm` count toward the Size (an inference from the two definitions). File cache counts too, but it is the part that "can be reduced" before the OOM killer runs.

**Swap: turn it off for the container.** With `--memory` set and `--memory-swap` unset, "the container can use as much swap as the --memory setting, if the host has swap memory configured"; with both set to the same value "the container doesn't have access to swap" [D1]. Recommendation (derived): set `--memory-swap` equal to `--memory`, so a Size means the same on a Node with swap and a Node without, and a Database over its Size fails fast instead of slowing every query. MariaDB's manual sides with this: swapping "more than undoes the benefits of a large buffer pool" [M1]. PostgreSQL's manual points the other way for whole machines: more swap "can help avoid the problem, because the out-of-memory (OOM) killer is invoked only when physical memory and swap space are exhausted" [PG4]. This is a real trade-off; see open questions.

**After an OOM kill.**

- *PostgreSQL* runs one process per connection under a supervisor. The manual: "If the postmaster is terminated, all connections will eventually be terminated. To recover, PostgreSQL will need to be restarted. If a child process is terminated, PostgreSQL will typically terminate all remaining connections and either recover automatically, if restart_after_crash is enabled, or shut down" [PG4]; `restart_after_crash` is on by default [PG9]. In the image the supervisor is the container's main process, because the entrypoint ends with `exec "$@"` [PI2]. So there are two cases: a connection's process is killed, every App connection drops, PostgreSQL replays its log and accepts connections again, and the container never stops; or the supervisor is killed, and the container exits. Recovery replays the WAL: "any changes that have not been applied to the data pages can be redone from the WAL records" [PG13].
- *MariaDB* is one process (the entrypoint also ends with `exec "$@"` [MI2]), so an OOM kill ends the container. At the next start, "InnoDB utilizes the Redo Log for crash recovery" and replays records since the last checkpoint [M11]. A small buffer pool makes that slower, not unsafe: recovery "still completes, but falls back to a slower multi-pass mode" [M1].
- Which process the kernel picks inside the container is not specified in the sources read. `memory.oom.group` (kill the whole cgroup together) defaults to 0 [K1]; whether Docker sets it was not checked.

**Restart policy.** Without one, a container that exits stays down: `no` is the default [D3]. Pantalan already starts App containers with `--restart unless-stopped` (`internal/runtime/docker/docker.go`), and a Database should get the same: Docker restarts it after an OOM exit and after the Docker daemon restarts, but not after Pantalan stopped it. Two details: a policy "only takes effect after a container starts successfully", meaning up for at least 10 seconds [D3], so a Database that cannot start at all does not loop; and PostgreSQL's first OOM case never exits the container, so the restart policy alone will not show the Admin that it happened. Read `State.OOMKilled` [D4] or the cgroup's `memory.events` `oom_kill` counter [K1] to show it.

**Things that cannot be set per container.**

- PostgreSQL recommends `vm.overcommit_memory=2` on Linux [PG4]. Docker's list of sysctls it can set per container covers `kernel.shm*`, `kernel.msg*`, `kernel.sem`, `fs.mqueue.*` and `net.*` [D2]; `vm.*` is not on it. It is a Node-wide setting and would change every App's behaviour, so leave it alone.
- PostgreSQL also suggests giving the supervisor an OOM score of -1000 [PG4]. Docker advises against it: "You shouldn't try to circumvent these safeguards by manually setting --oom-score-adj to an extreme negative number" [D1]. Do not do it.

**Stopping for a Size change.** The `postgres` image sets `STOPSIGNAL SIGINT`, PostgreSQL's fast shutdown, which aborts open transactions and stops cleanly [PI3][PG11]. Its Dockerfile adds that the usual 10-second stop timeout is too short and that the PostgreSQL docs note "even 90 seconds may not be long enough in many instances" [PI3]; Docker's daemon default is indeed 10 seconds [D5]. After the timeout Docker kills the process and the next start runs crash recovery. Give Database containers a longer stop timeout than Apps. The `mariadb` image sets no stop signal [MI3]; how `mariadbd` handles Docker's default signal was not read from a primary source.

## How to pass settings to the official images

| Mechanism | `postgres` image | `mariadb` image |
|---|---|---|
| Command-line flags | `-c name=value`, repeated. "The entrypoint script is made so that any options passed to the docker command will be passed along to the postgres server daemon" [PI1]; `-c` sets any run-time parameter [PG10] | `--name=value`. "Many configuration options can be passed as flags to mariadbd" [MI1]; every variable in the tables has a documented "Command line" form [M2][M3] |
| Config file | Mount a file and pass `-c config_file=/etc/postgresql/postgresql.conf`; it must set `listen_addresses = '*'` [PI1]. Or edit `postgresql.conf` inside the volume | Mount `.cnf` files read-only at `/etc/mysql/conf.d`, with a `[mariadb]` group [MI1] |
| Environment variables | None for server settings. The image's variables are `POSTGRES_PASSWORD`, `POSTGRES_USER`, `POSTGRES_DB`, `POSTGRES_INITDB_ARGS`, `POSTGRES_INITDB_WALDIR`, `POSTGRES_HOST_AUTH_METHOD`, `PGDATA` [PI1] | None for server settings. The `MARIADB_*` variables act at first initialization: all except `MARIADB_AUTO_UPGRADE` "will have no effect if you start the container with a data directory that already contains a database" [MI1] |
| SQL at runtime | `ALTER SYSTEM` writes `postgresql.auto.conf` in the data directory [PG6] | `SET GLOBAL`, dynamic variables only, and "will not persist after a restart" [M3] |

**Recommendation: command-line flags for both engines.** One mechanism, no file on the Node, nothing to keep in sync with the volume, and the Size is visible in the container's definition.

- **PostgreSQL.** The container's command is the flag list, for example `-c shared_buffers=40MB -c effective_cache_size=128MB -c max_connections=30 -c work_mem=4MB -c maintenance_work_mem=16MB -c autovacuum_work_mem=8MB -c max_parallel_workers_per_gather=0 -c max_parallel_maintenance_workers=0`. The entrypoint sees a first argument starting with `-` and runs `postgres` with it; on first start it also passes the same flags to the temporary instance it uses for initialization [PI2]. Flags win over everything stored in the volume: "Settings provided in this way override those set via postgresql.conf or ALTER SYSTEM, so they cannot be changed globally without restarting the server" [PG6]. So an `ALTER SYSTEM` run by an App's database user cannot undo the Size. Sessions can still `SET work_mem` for themselves, since it is a user-level setting [PG12]; the container's memory limit remains the backstop.
- **MariaDB.** The command is, for example, `--innodb-buffer-pool-size=64M --max-connections=30 --aria-pagecache-buffer-size=8M --key-buffer-size=1M --innodb-log-buffer-size=4M --tmp-memory-table-size=4M --max-heap-table-size=4M --sort-buffer-size=512K`. The entrypoint sees a first argument starting with `-`, puts `mariadbd` in front, checks the configuration with those flags, and uses them for initialization and for the final process [MI2]. Dashes and underscores in names are interchangeable [M3]. Option files are applied "as if they would have been given as command-line options in the order they are found", and "if an option is set multiple times, the later setting will override the earlier setting" [M10]; that real command-line flags come after the image's option files is the expected reading of this but is not stated in one sentence, so confirm it once with `SHOW GLOBAL VARIABLES`. A user with the right privilege can `SET GLOBAL` a dynamic variable above the Size's value until the next restart [M3]; again the memory limit is the backstop.
- **Both images keep two settings of their own that the flags do not touch.** The `postgres` image sets `listen_addresses = '*'` in the sample config that `initdb` copies [PI3]. The `mariadb` image ships `host-cache-size=0` and `skip-name-resolve` [MI1][MI3]. The file-mount route for PostgreSQL would have to repeat the first; flags leave both alone.
- **Docker side.** `--cpus`, `--memory`, `--memory-swap`, `--shm-size` and `--restart` are ordinary `docker run` flags [D1][D2][D3], which is how Pantalan's Docker runtime already starts Apps.

One thing found on the way that the volume design needs: from PostgreSQL 18 the `postgres` image declares its volume at `/var/lib/postgresql`, not `/var/lib/postgresql/data` as before [PI3]. MariaDB's is `/var/lib/mysql` [MI3].

## Restart, reload, or dynamic

**PostgreSQL.** The manual defines the classes through the `context` column of `pg_settings`: `postmaster` settings "can only be applied when the server starts, so any change requires restarting the server"; `sighup` settings are applied by a reload (`pg_ctl reload` or `pg_reload_conf()` [PG6]); `user` settings can also be changed per session with `SET` [PG5]. The context of each setting below is from the manual's wording where it gives one [PG1][PG2][PG7][PG8][PG9] and from the server's parameter definitions otherwise [PG12].

| Needs a restart (`postmaster`) | Reload is enough (`sighup`) | Per session, or reload for the default (`user`) |
|---|---|---|
| `shared_buffers`, `max_connections`, `wal_buffers`, `max_worker_processes`, `huge_pages`, `dynamic_shared_memory_type`, `superuser_reserved_connections` | `autovacuum_work_mem`, `autovacuum_max_workers`, `max_wal_size`, `restart_after_crash` | `work_mem`, `maintenance_work_mem`, `effective_cache_size`, `hash_mem_multiplier`, `max_parallel_workers_per_gather`, `max_parallel_maintenance_workers`, `temp_buffers` |

With the recommended mechanism the middle and right columns do not help: a value given on the command line cannot be changed globally without a restart [PG6]. Every Size change alters `shared_buffers`, so it restarts either way.

**MariaDB.** Each variable's reference entry has a "Dynamic" line [M2][M3][M6][M8][M9].

| Needs a restart (Dynamic: No) | Can change at runtime (Dynamic: Yes) |
|---|---|
| `innodb_log_buffer_size`, `aria_pagecache_buffer_size`, `performance_schema`, `thread_stack`, `innodb_buffer_pool_size_max` | `innodb_buffer_pool_size`, `max_connections`, `key_buffer_size`, `tmp_memory_table_size`, `max_heap_table_size`, `sort_buffer_size`, `join_buffer_size`, `table_open_cache`, `innodb_buffer_pool_size_auto_min` |

`innodb_buffer_pool_size` is dynamic: on current versions it changes in 1 MB steps up to `innodb_buffer_pool_size_max`, and `SET GLOBAL innodb_buffer_pool_size` "blocks until the buffer pool has been resized or the operation was aborted" [M1]. That would allow a MariaDB Size change without a restart in principle. It is not worth a second code path: runtime values do not persist [M3], two settings in the table are not dynamic, and the flags in the container's command must change anyway.

**Docker limits** are different: Docker can "change various configuration options of a container without having to recreate it", and the body of that call is the resource limits plus the restart policy [D4]. The command is not part of it. So a Size change is: stop the container, create it again with the new limits and flags on the same volume, start it.

## Not verified / open questions

- **Minimum RAM.** No official minimum for PostgreSQL or MariaDB was found in the pages read. The viability of Small, and of anything below it, is derived from cache minimums and budgets, not measured.
- **Nothing was run.** No value in the two settings tables was tested in a container. In particular: peak memory at `max_connections`, start-up at 256 MB, and first initialization (`initdb`, MariaDB's system tables) inside the limit.
- **Base memory per connection.** Neither manual gives a figure for an idle PostgreSQL connection process. MariaDB's memory page says a thread "used to be about 200KB" [M5]. The budgets leave this as headroom.
- **Whether MariaDB allocates its caches up front.** Not verified for `innodb_buffer_pool_size`, `aria_pagecache_buffer_size` or `key_buffer_size`. It decides how bad the defaults really are at Small.
- **Which process the OOM killer picks** inside a PostgreSQL container, and whether Docker sets `memory.oom.group`. The exit code of an OOM-killed container was not confirmed from Docker's docs; `State.OOMKilled` was [D4].
- **Swap on or off.** The recommendation to disable swap for the container follows MariaDB's manual and predictability; PostgreSQL's manual prefers having swap on a whole machine [PG4]. Also not checked: what `--memory-swap` does on a Node whose kernel lacks swap accounting (Docker prints "No swap limit support" [D1]).
- **cgroup v1 Nodes.** The kernel behaviour quoted is cgroup v2 [K1]. Docker's page links the v1 memory doc [D1]; v1 was not read.
- **`/dev/shm`.** That its use counts toward the memory limit is inferred from the cgroup `shmem` definition [K1]. Whether `--shm-size` reserves memory or only caps it was not read from a primary source. Whether PostgreSQL uses `/dev/shm` for anything large when parallel query is off was not checked.
- **MariaDB flag precedence** over the image's option files: inferred from [M10], not stated outright, not tested.
- **MariaDB shutdown signal and time.** The image sets no `STOPSIGNAL` [MI3]; the manual page on shutdown could not be fetched (404 at the URL tried).
- **Versions.** PostgreSQL facts are from the manual for version 19 and the development source for contexts [PG12]; MariaDB facts are from the current manual, which mixes versions and marks changes (for example the buffer pool rewrite in 10.11.12 / 11.4.6 / 11.8.2 [M1]). Which image tags Pantalan will offer is undecided, and older tags may differ.
- **MariaDB URLs.** The task named `mariadb.com/kb`; those addresses now redirect to `mariadb.com/docs`, which is what was read. "Setting InnoDB Buffer Pool Size Dynamically" still describes the older chunk-based resizing and was not used.
- **Not tuned here.** I/O settings (`random_page_cost`, `effective_io_concurrency`, `innodb_io_capacity`), WAL and redo log sizes on disk, and `table_open_cache`. They depend on the Node's disk, not on the Size.
- **Sizes larger than the Node**, and the sum of all Databases' limits exceeding the Node's memory: Docker's behaviour was not checked. The cgroup limit protects the Node from one Database, not from many.

## Sources

PostgreSQL manual (version 19 at the time of reading)
- [PG1] https://www.postgresql.org/docs/current/runtime-config-resource.html
- [PG2] https://www.postgresql.org/docs/current/runtime-config-connection.html
- [PG3] https://www.postgresql.org/docs/current/runtime-config-query.html
- [PG4] https://www.postgresql.org/docs/current/kernel-resources.html (shared memory; "Linux Memory Overcommit")
- [PG5] https://www.postgresql.org/docs/current/view-pg-settings.html (the `context` values)
- [PG6] https://www.postgresql.org/docs/current/config-setting.html
- [PG7] https://www.postgresql.org/docs/current/runtime-config-wal.html
- [PG8] https://www.postgresql.org/docs/current/runtime-config-autovacuum.html
- [PG9] https://www.postgresql.org/docs/current/runtime-config-error-handling.html
- [PG10] https://www.postgresql.org/docs/current/app-postgres.html
- [PG11] https://www.postgresql.org/docs/current/server-shutdown.html
- [PG12] https://github.com/postgres/postgres/blob/master/src/backend/utils/misc/guc_parameters.dat (context and built-in default of each parameter)
- [PG13] https://www.postgresql.org/docs/current/wal-intro.html

PostgreSQL wiki (secondary)
- [PGW] https://wiki.postgresql.org/wiki/Tuning_Your_PostgreSQL_Server

MariaDB manual
- [M1] https://mariadb.com/docs/server/server-usage/storage-engines/innodb/innodb-buffer-pool
- [M2] https://mariadb.com/docs/server/server-usage/storage-engines/innodb/innodb-system-variables
- [M3] https://mariadb.com/docs/server/server-management/variables-and-modes/server-system-variables
- [M4] https://mariadb.com/docs/server/server-management/install-and-upgrade-mariadb/configuring-mariadb/mariadb-performance-advanced-configurations/configuring-mariadb-for-optimal-performance
- [M5] https://mariadb.com/docs/server/ha-and-performance/mariadb-memory-allocation
- [M6] https://mariadb.com/docs/server/reference/system-tables/performance-schema/performance-schema-system-variables
- [M7] https://mariadb.com/docs/server/reference/system-tables/performance-schema/performance-schema-overview
- [M8] https://mariadb.com/docs/server/server-usage/storage-engines/aria/aria-system-variables
- [M9] https://mariadb.com/docs/server/server-usage/storage-engines/myisam-storage-engine/myisam-system-variables
- [M10] https://mariadb.com/docs/server/server-management/install-and-upgrade-mariadb/configuring-mariadb/configuring-mariadb-with-option-files
- [M11] https://mariadb.com/docs/server/server-usage/storage-engines/innodb/innodb-redo-log

Docker and the kernel
- [D1] https://docs.docker.com/engine/containers/resource_constraints/ (read from its source, https://github.com/docker/docs/blob/main/content/manuals/engine/containers/resource_constraints.md)
- [D2] https://docs.docker.com/reference/cli/docker/container/run/ (read from its source, https://github.com/docker/cli/blob/master/docs/reference/commandline/container_run.md)
- [D3] https://docs.docker.com/engine/containers/start-containers-automatically/ (read from its source, https://github.com/docker/docs/blob/main/content/manuals/engine/containers/start-containers-automatically.md)
- [D4] https://github.com/moby/moby/blob/master/api/swagger.yaml (Engine API: `ShmSize`, `NanoCpus`, `MemorySwap`, `State.OOMKilled`, `ContainerUpdate`, `StopTimeout`)
- [D5] https://docs.docker.com/reference/cli/dockerd/ (`--default-shm-size`, `--default-stop-timeout`)
- [K1] https://docs.kernel.org/admin-guide/cgroup-v2.html (`memory.max`, `memory.oom.group`, `memory.events`, `memory.stat`, `cpu.max`, `cpu.stat`)

Official images
- [PI1] https://github.com/docker-library/docs/blob/master/postgres/content.md (the body of postgres/README.md)
- [PI2] https://github.com/docker-library/postgres/blob/master/docker-entrypoint.sh
- [PI3] https://github.com/docker-library/postgres/blob/master/Dockerfile-debian.template
- [MI1] https://github.com/docker-library/docs/blob/master/mariadb/content.md (the body of mariadb/README.md)
- [MI2] https://github.com/MariaDB/mariadb-docker/blob/master/docker-entrypoint.sh
- [MI3] https://github.com/MariaDB/mariadb-docker/blob/master/Dockerfile.template
