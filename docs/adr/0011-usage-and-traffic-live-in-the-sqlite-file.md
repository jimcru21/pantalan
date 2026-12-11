---
status: accepted
---

# Usage and Traffic live in the SQLite file

Pantalan collects the **Usage** of Apps, Databases and the Node, the **Traffic** of Apps and their **Crashes** itself, one point a minute, and keeps them for 7 days in the same SQLite file as everything else (ADR 0001). Installing Pantalan stays one binary and one file: an Admin gets charts on day one without running, securing or upgrading a metrics stack beside the Apps it was meant to serve.

## Considered Options

- **Prometheus and Grafana as containers on the Node**: long retention, PromQL and ready-made dashboards, but two more services to install, secure and keep running on a Node that may have only a little memory to spare, and a second place the Dashboard would have to read from and link into.
- **An embedded time-series store** (a separate file or library): better compression and rollups, but a second storage engine with its own backup and migration story, for data small enough that SQLite holds it easily.
- **Memory only**, as the Node's 10-minute ring already is: no writes at all, but every restart or upgrade of Pantalan erases the history the Admin came to look at.

## Consequences

- History is capped at 7 days of 1-minute points, with no rollups; anything longer means revisiting this decision.
- The collector writes every minute, so the SQLite file grows by a bounded amount (about 300k rows on a Node with around 30 containers) and an hourly cleanup removes what is older than 7 days.
- Nothing is exported: no `/metrics` endpoint, no outside dashboards. Adding one later doesn't change where the history lives.
