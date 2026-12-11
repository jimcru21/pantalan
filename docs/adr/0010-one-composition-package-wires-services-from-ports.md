---
status: accepted
---

# One composition package wires the services from ports

`internal/pantalan` builds every service and the HTTP handlers, runs startup recovery in order and starts the background workers, all from the adapters it is handed (issue #264). `cmd/pantalan` builds the real adapters and hands them in; the httpapi test seam hands in fakes. The package imports `domain`, `service`, `httpapi` and `dashboard`, never an adapter, so `cmd/pantalan` is still the only package that imports the adapters. This was decided so that the startup order and the workers live in one place, and every httpapi test runs the wiring production runs, because before this the wiring was typed out by hand in both `serve.go` and `seam_test.go`, and the two drifted.

## Considered Options

- **Move the httpapi seam tests into `cmd/pantalan`.** No new package, but about 60 test files leave the package they test and join one large test package.
- **Export the wiring from `httpapi`.** `httpapi` would then know every service and the startup order, which is not its job.
