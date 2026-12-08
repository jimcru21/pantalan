---
status: accepted
---

# A Project is a private network

Each Project gets its own Docker network, and every App in it joins under a name derived from the App's name, so Apps in one Project reach each other by name, and Apps in different Projects share no private network (they can still reach each other through their public domains, like anyone else). We chose this so a Project means something at runtime, e.g. a web App calling its API App by name, rather than being a folder in the Dashboard. The proxy still reaches each App through its published loopback port, so routing is unaffected.

## Considered Options

- **A Project only groups Apps, as in Dokploy.** Rejected: every App could still reach every other App, and Apps would have no stable name to call each other by, because the container name changes with each Deployment.
- **One shared network for all Apps.** Rejected: names would work, but nothing would separate unrelated Apps.

## Consequences

- An App's name must give a DNS name that is unique within its Project, so creating, renaming or moving an App can be refused on a clash.
- Moving or renaming an App reconnects its live container straight away. If Docker refuses, the change is not saved. Both are refused while the App has a Deployment in progress.
- During a Deployment, the outgoing and incoming containers both answer to the App's name for a moment.
