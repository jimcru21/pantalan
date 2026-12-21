---
status: accepted
---

# Pantalan reaches a Database only through the runtime

Pantalan never connects to a Database over the network and never reads its files from disk. Health checks, dumps, restores and password changes run as commands inside the Database's container, with their input and output streamed through the runtime. There is one Node today, but a Database must keep working unchanged when it lives on a different machine from Pantalan, and the runtime is the only thing that will reach that machine.

## Considered Options

- **Connect to the database port** from Pantalan with a client library: simpler health checks and no reliance on tools inside the image, but it needs a published port and a network path from Pantalan to every Database, and one client per engine.
- **Read the volume from the host** for backups: fast, but it only works while Pantalan and the Database share a disk, and copying live data files is not a consistent backup.

## Consequences

- A Database publishes no port, not even on the Node's loopback. Only its Project's network reaches it.
- Backup files are streamed out of the container into Pantalan's own data directory, so they sit on the machine Pantalan runs on, not necessarily the Database's.
- A Project's admin tools run on the Dashboard Node with an isolated Databases network. They reach Databases on other App Nodes through their Node agents without publishing Database ports (ADR 0023).
- Pantalan depends on the client tools each engine's image ships.
- No Node is recorded on a Database or an App yet. Both gain one together when a second Node exists.
