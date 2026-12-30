# Local Upgrade recovery is explicit and offline

A migration snapshot may not exist and cannot restore a Release, its settings or its identity. Before each Upgrade, Pantalan preserves them together with consistent installation state in a root-only Local recovery point, so the Admin can recover over SSH without a working Dashboard, active binary, network download or Recovery Key.

Only the Admin initiates recovery. Restoring older state can revive credentials and conflict with newer workloads, so it invalidates Dashboard sessions and enters Recovery Mode (ADR 0027) without reverting workload data. Without a usable Local recovery point, use an Installation Backup on a clean Node after fencing the original (ADR 0025), never an in-place overwrite.

If the saved Release cannot enforce two-factor enrollment, it is never
booted. The verified recovery helper retained by the installer runs the
restored state in Recovery Mode without downloading a Release.
