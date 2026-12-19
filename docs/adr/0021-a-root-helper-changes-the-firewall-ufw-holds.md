---
status: accepted
---

# A root helper changes the Firewall, and ufw alone holds its rules

The **Admin** sees and changes each **Node**'s **Firewall** from the Dashboard, but reading or changing ufw takes root, and on the Node Pantalan is installed on the service runs as the unprivileged `pantalan` user. There the installer sets up a root helper that the service asks over a local socket. It can only read the Firewall, open a port, edit or remove a rule, and turn the Firewall on or off; on an added Node the **Node agent**, already root, does the same itself. Pantalan keeps no copy of the rules: it reads them from ufw each time and writes each change straight back, so a rule changed over SSH shows, and no stale copy can undo it.

## Considered Options

- **A request file and a root `.path` unit**, as an **Upgrade** does (ADR 0013): it passes a request one way, and the Dashboard needs the rules, and the reason a change failed, back.
- **A privileged container on the host's network**, through the Docker access the service already has: nothing for the installer to add, but it goes around the service's hardening, and needs an image on the Node to change a port.
- **A sudoers rule**: `NoNewPrivileges=yes` in the service's unit forbids it.
- **Keeping the rules in the SQLite file and applying them to ufw**: they could be shown while a Node can't be reached, but the copy goes stale whenever someone uses ufw by hand, as with a Zone's DNS records (ADR 0016).

## Consequences

- The Firewall of an added Node whose Node agent isn't connected can't be shown or changed.
- A Node whose firewall something other than ufw manages (firewalld, or an nftables ruleset of the operator's) shows that instead, and can't be changed from the Dashboard.
- The installer no longer overrules the Admin: after the first install, a run of it, an **Upgrade** included, neither turns ufw back on nor adds an SSH rule that is missing. It still keeps the rules of the **Required ports** matched to the settings. An Admin who moves SSH to another port opens that port themselves.
- Turning the Firewall on from the Dashboard on a Node installed with `--no-firewall` sets `PANTALAN_FIREWALL` to `ufw`: otherwise moving the Dashboard's port later would leave the new one blocked.
- Pantalan refuses to reduce access to a Required port. It won't enable ufw or claim it reopened a Required port if an earlier rule can still restrict it. The Admin must remove the blocking rule first.
- The Dashboard lists running containers' ports Docker publishes on wildcard IPv4 or IPv6 addresses. Docker forwards those ports ahead of ufw; bindings to individual addresses aren't listed.
