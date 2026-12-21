---
status: superseded by ADR-0023
---

# A Project lives on one App Node

With several **App Nodes**, the **Admin** picks the App Node when creating a **Project**, and all its **Apps** and **Databases** run there; it never changes. Placing each App on its own Node would split a Project's private network (ADR 0004) across servers, so a **Link** from an App on one Node to a Database on another would need a network between Nodes. Keeping a Project on one Node keeps Links, Internal names and the proxy's loopback route to each App exactly as they are on one Node.

## Considered Options

- **Each App picks its Node**, as first asked for. Dropped: it needs a private network spanning Nodes, a WireGuard mesh or a Swarm overlay, for each Project, which is a service to set up, secure and keep up on every Node.
- **An App runs on several Nodes at once.** Dropped for now: it needs the proxy to spread requests, and Volumes can't be shared across Nodes.

## Consequences

- An App moves to another App Node only by moving to a Project on it, and only if it has no **Volumes**, since nothing copies their files between Nodes. Moving a Project, or an App with Volumes, to another Node is a later feature.
- Each App Node runs its own proxy, the Node agent on added ones, and has its own **Public IP**, so a **Domain**'s DNS points at the App Node serving it (amended 2026-12-16, below).
- An App Node can't be removed while a Project is on it, and the Node Pantalan is installed on can never be.

## Amendment, 2026-12-16

A **Domain**'s DNS record, like its route and **Certificate**, follows the App Node **Serving** it, not the one its App's Project is on: while an App moves to a Project on another App Node, its Domains stay on the App Node it is live on until it is live on the new one, so they never point at a Node not serving them yet (#371). One on Cloudflare Origin CA switches only once the new App Node holds its Certificate, as Cloudflare's proxy would fail on a Node without it.
