---
status: accepted
---

# Certificates live as files, outside the database

ADR 0001 puts all state in one SQLite file, but the Certificates Pantalan gets for Domains, their private keys and the ACME account keys live as files under `$DATA/certs/` instead; only each Domain's Certificate authority is in SQLite. The database is copied into `.bak-N` snapshots, which would multiply private keys, and a lost Certificate costs only a re-issue, so it does not need the database's durability. Files are also what `autocert`'s directory cache already writes, so there is no storage code.

## Consequences

- Restoring a database snapshot without `certs/` works: every Domain re-issues, within Let's Encrypt's rate limits.
- Each Certificate authority has its own directory, since the cache is keyed by hostname alone and a staging Certificate must never be served as a production one.
- Each App Node keeps the Certificates for the Domains it serves under its own `certs/`: an added App Node's Node agent gets and renews them there, so their private keys never cross a Node agent's link (ADR 0014).
