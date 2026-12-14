---
status: accepted
---

# An Upgrade runs the new Release's installer as root

The service runs as the unprivileged `pantalan` user and can neither replace `/usr/local/bin/pantalan` nor restart itself, so a Dashboard **Upgrade** only asks for one: it writes the target **Release** to a file in the data directory, and a root-owned systemd `.path` unit the installer sets up starts a oneshot unit that runs that Release's `install.sh --version vX.Y.Z`. An Upgrade from the Dashboard is then exactly the manual upgrade: the same checksum check, database snapshot, unit rewrite, pinned Railpack and refusal to downgrade, with one code path to test.

## Considered Options

- **A sudoers rule letting `pantalan` run one command**: the same root step, but it needs sudo installed and configured on every Node, and `NoNewPrivileges=yes` in the unit forbids it anyway.
- **The service replacing its own binary**: no root step, but it skips everything else the installer does, so Railpack, the unit file and the database snapshot would drift from what a manual upgrade leaves.

## Consequences

- The `pantalan` user chooses only which Release; what runs as root comes from the fixed release URL, checked against that Release's `SHA256SUMS`, the same trust as a manual install.
- An install made before this exists has no such unit: its first Upgrade is the manual one.
- An Upgrade that fails after the new binary is in place can leave the Dashboard down; it is fixed the manual way, over SSH.
