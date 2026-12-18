---
status: accepted
---

# A Node agent is the pantalan binary, connecting out over HTTPS

Pantalan manages each added **Node** through a **Node agent**: the same `pantalan` binary in an agent mode, copied to the Node over SSH once, at setup, that connects out to the Dashboard's HTTPS listener with a secret made for that Node. SSH is used for nothing after setup, and while there is one **App Node** there is no registry: a **Build Node** sends each finished image back over its Node agent's link. Installing and upgrading stay one binary and one release, an added Node opens no port, and the first step into several Nodes, builds off the App Node, needs no service beside Pantalan.

## Considered Options

- **A separate agent over gRPC and WireGuard** (`cmd/pantalan-agent/`, the roadmap's earlier plan): a second binary to release and keep in step with Pantalan, and a tunnel and firewall rules to set up on every Node, for what one authenticated HTTPS connection carries.
- **SSH only, nothing installed**, which is how Coolify, Dokploy and Kamal reach a build server: no agent to install or upgrade, and `docker buildx` builds over SSH as it is. Dropped because an App Node needs Pantalan's proxy on it anyway, so there would be two ways to reach a Node.
- **A private registry the Build Node pushes to**, which those three tools all require: only the changed layers travel, but it is a service to run, to secure with HTTPS and a password (Docker accepts plain HTTP only from localhost) and to clean up, for a single puller.

## Consequences

- The whole image crosses the link on every build. With added **App Nodes** (ADR 0014) there is still no registry: an image for a Project on an added App Node is relayed from the builder through Pantalan over both Node agents' links, crossing twice. A registry comes back when images are too large for that (amended 2026-12-18, below).
- A Node agent always has Pantalan's version: after an upgrade Pantalan sends its new binary over the link and the Node agent restarts into it. Every Node therefore has the CPU architecture of the Node Pantalan is installed on, which a build needs too, since nothing is cross-built.
- A Node agent that fails to replace itself, or whose address for Pantalan stops working, is reached again only by setting the Node up again over SSH.
- The Node agent runs as root: it installs and upgrades Docker's packages on its Node.
- The source is still fetched on the Node Pantalan is installed on, so a **GitHub Connection**'s token never reaches a Build Node.
- A Node behind NAT works, but every Node must be able to reach Pantalan's Dashboard listener.

## Amendment, 2026-12-18

The registry came back: the **Build Node** keeps one, and every **App Node** pulls from it, so only the layers it lacks cross the links (ADR 0019). It needs neither HTTPS nor a password, as each Docker reaches it at its own loopback. Without a Build Node there is still none, and an image for an added App Node is relayed as above.
