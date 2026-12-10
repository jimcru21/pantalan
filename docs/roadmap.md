# Roadmap

A possible order for what comes next, written 2026-12-10. It is a direction, not a commitment: each item becomes a GitHub issue before it is built, and items with an issue link to it.

## Phase 1: Safe for real workloads

Data safety and stability, so an App can run on Pantalan for real.

- Persistent volumes for Apps (#231)
- CPU and memory limits for Apps (#234)
- Copy Backups to S3-compatible storage (#232)
- Notify the Admin when something fails (#233)
- Serve the Dashboard on its own domain through the proxy (#159)

## Phase 2: Day-to-day running

- App health check settings: path, timeout, grace period
- Scheduled jobs: cron commands run in an App's image
- A web terminal into a container (ADR 0003 expects it to be cheap)
- Searchable App Logs kept across restarts
- Redis or Valkey as a third Database engine
- Bring the README's note on Dashboard App management up to date

## Phase 3: Developer workflow

- Preview Deployments: one temporary App per pull request, on a test domain, removed when the pull request closes
- Docker Compose stacks (`internal/compose/` in [architecture](architecture.md#where-it-grows))
- Builds from GitLab, Gitea and plain git with deploy keys
- A deploy hook URL for CI outside GitHub
- Templates: one-click Apps such as Plausible, Uptime Kuma or n8n

## Phase 4: Security and access

- Rate limiting and a WAF in the proxy (#235), see [the proxy research](research/app-proxy-and-waf.md)
- More users, roles and scoped API keys (`internal/auth/`)
- An audit log of who changed what
- Two-factor sign-in
- Wildcard and DNS-01 Certificates, by moving to CertMagic

## Phase 5: Several Nodes

- A node agent (`cmd/pantalan-agent/`, gRPC over WireGuard)
- A Project pinned to one Node, since a bridge network does not span hosts
- One proxy per Node, with shared Certificate storage once a Domain is served from more than one Node
- Moving Apps and Databases between Nodes (ADR 0008 keeps Databases ready for it)
