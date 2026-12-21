---
status: accepted
---

# Apps and Databases choose their App Node independently

A **Project** groups **Apps** and **Databases** and defines their private access; it has no **App Node** or Node default. The **Admin** chooses one **App Node** for each App and Database so, for example, a backend can use a Database on another Node by its existing **Internal name**, without publishing the Database or sharing private access with other Projects.

This decision supersedes [ADR 0014](0014-a-project-lives-on-one-app-node.md) when implemented. It preserves the Project isolation of [ADR 0004](0004-a-project-is-a-private-network.md) and Database access through the runtime from [ADR 0008](0008-pantalan-reaches-a-database-only-through-the-runtime.md).

## Considered options

- **Place the whole Project on one App Node.** This kept private networking local, but forced the Admin to put Apps and Databases on the same Node or give up private access by Internal name.
- **Give the Project a default App Node with overrides.** Rejected: the Project has no placement responsibility. Each workload gets an explicit assignment, with the sole eligible App Node preselected when there is only one.
- **Require direct inbound connectivity between App Nodes.** Rejected: added App Nodes must still work behind NAT with no new inbound port. Pantalan may relay cross-Node traffic, accepting extra latency and a relay dependency; same-Node traffic stays local.

## Consequences

- On Upgrade, existing workloads take their Project's former App Node assignment without being moved or redeployed.
- An App can change Projects without changing Nodes. An App without **Volumes** can change Nodes through a **Deployment**; a failed move keeps its original assignment, and its live Deployment and **Domains** stay on the original Node until cutover. A Database or App with Volumes cannot move Nodes.
- An unreachable Node or relay does not trigger workload moves or public fallback. Other Nodes keep running their workloads.
