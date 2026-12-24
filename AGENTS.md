# Repository Guidelines

## Project Overview

Pantalan deploys Apps from Git repositories or Docker images to operator-owned Nodes. One Go binary serves the React Dashboard, `/api/v1`, deployment workers, and a Host-based reverse proxy.

## Architecture & Data Flow

Pantalan uses ports and adapters. `cmd/pantalan/serve.go` constructs concrete adapters and passes them as `pantalan.Edges` to `internal/pantalan.Start`. Production and HTTP tests share this wiring. Keep `domain` free of internal imports and `service` independent of adapters. Define dependencies in `internal/service/ports.go` and inject them through `Edges`.

A deploy request reaches `service.Deployer.Start` through `internal/httpapi`. It saves the Deployment in SQLite, queues its ID in memory, and returns `202`. Workers serialize deployments per App, build or pull an image, then start and health-check the replacement before switching routes. Report later failures through Deployment status and logs. When changing states, update `internal/service/recovery.go`: recovery runs before workers start.

## Key Directories

- `internal/domain/` owns validation and sentinel errors; `internal/service/` owns use cases. Use `service.AppNodes` for local and remote operations. Placement belongs to each App or Database, not its Project.
- `internal/store/sqlite/` owns migrations and persistence. `internal/build/`, `internal/runtime/docker/`, `internal/nodelink/`, and `internal/proxy/` implement infrastructure ports.
- `web/app/src/` contains Dashboard routes, API hooks, and components. `deploy/` contains the installer, release scripts, and installer harness; `dev/` configures local development.

## Development Commands

Run from the repository root unless noted.

| Task | Command |
| --- | --- |
| Hot reload with a private Docker daemon | `docker compose up` — Dashboard at `https://localhost:5173`, API at `https://localhost:8443`, App proxy on `:8080` |
| Run on the host | Start `make run` first to create TLS files, then `make web-dev` in another terminal. Keep the fixed `dev` API token private. |
| Build the embedded Dashboard and binary | `make build` → `bin/pantalan`. Plain `go build ./cmd/pantalan` embeds existing assets without refreshing them. |
| Test and lint | `make test` runs Go race tests. `make check` adds vet, gofmt checks, TypeScript, ESLint, Prettier, and Vitest. Run `make shellcheck` separately for scripts. |

## Code Conventions & Common Patterns

- Format Go with `gofmt` and Dashboard code with `npm run format` in `web/app`. Use `GLOSSARY.md` names such as App Node and Build Node. Commit titles follow `fix(proxy): preserve the previous route` (72 characters maximum).
- Wrap sentinel errors with `%w`. Map them to public responses in `internal/httpapi/respond.go`; keep unexpected error details out of 500 responses. Pass `context.Context` through blocking calls. Use worker lifetimes for jobs that outlive requests.
- Keep server state in TanStack Query hooks, drafts in local React state, and streamed logs in `web/app/src/api/streams.tsx`. Reuse the UI SDK-backed shadcn components. Production CSP blocks injected `<style>` elements.

## Important Files

- `cmd/pantalan/main.go` dispatches CLI commands. See `compose.yaml` and `.env.example` for local configuration.
- `tygo.yaml` maps Go API types to TypeScript. Extend the existing package’s `include_files` (duplicate package entries are ignored), run `make types`, and commit `web/app/src/api/generated/` changes. CI runs `make types-check` separately.
- Consult `docs/architecture.md` and `docs/adr/` before changing boundaries, `DESIGN.md` for UI work, and `docs/development.md` for installer and release workflows.

## Runtime/Tooling Preferences

Use Go 1.26+ and a C compiler for race tests. Go-only work needs no Node.js. For the Dashboard use Node.js 24.22.2 (`web/app/.nvmrc`) and npm; `make web-deps` runs `npm ci --ignore-scripts` from the lockfile. Host deployments need Git and Docker; Railpack builds also need Railpack and buildx.

## Testing & QA

Cover changed behavior at the lowest layer that exercises it. CI has no numeric coverage threshold. Report skipped cases separately.

- **Go:** `go test -race ./internal/httpapi -run 'TestName'`. Use `newSeam` in `internal/httpapi/seam_test.go` for real handlers, services, and temporary SQLite with external adapters faked.
- **Dashboard:** In `web/app`, run `npm test -- path/to/file.test.tsx`. Use Vitest and React Testing Library’s route harness in `src/test/render.tsx`; stub `fetch` and `EventSource`, not hooks or components.
- **Browser:** `make smoke` runs Playwright Chromium against the built binary. Use it for native dialogs, cookies, and CSP; Vite bypasses the production page gate.
- **Installer:** `INSTALLTEST_DISTROS=debian-12 make installtest` uses privileged systemd containers. For actual reboot coverage use `INSTALLTEST_VM_REQUIRED=1 make installtest-vm` on a KVM host so missing prerequisites fail rather than skip.
