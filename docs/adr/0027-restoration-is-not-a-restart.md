# Restoration is not a restart

An Installation Backup can predate workloads still running on added Nodes. Replaying a queue, cleaning up interrupted work or publishing saved routes as on a normal restart could replace newer workloads or send traffic to the wrong service. Restoration therefore enters Recovery Mode: Pantalan preserves definitions and history, interrupts unfinished operations without replaying them, and suspends automatic changes until the Admin completes recovery.

The Admin can inspect surviving workloads without replacing them. Missing persistent data requires restoration or explicit acceptance of empty storage. An unavailable Node can be acknowledged without removing its registrations or moving its workloads. The replacement Node keeps its own host protections, and managed DNS changes require confirmation of its Public IP.

Completing recovery releases only resolved resources. Acknowledging a discrepancy lets the rest of the installation resume without authorizing changes to that resource, even after a restart.
