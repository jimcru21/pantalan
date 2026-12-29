# Upgrades follow supported paths and require recovery evidence

A newer Release is not necessarily a safe next step: historical migrations can discard workloads. Each Release declares which Releases it accepts, discovery offers the next supported step, and the shared installer (ADR 0013) enforces the path and requires a fresh Verification receipt before changing the installation, regardless of who requested the Upgrade.

Only entry into the designated bootstrap Release from supported older installations is exempt from the receipt requirement, because those installations cannot produce one. There is no general override. An unmet prerequisite defers an automatic Upgrade; an attempted Upgrade that fails suspends automatic Upgrades until the Admin explicitly resumes them.
