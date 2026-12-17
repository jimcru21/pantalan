---
status: accepted
---

# Builds see an App's env vars as build secrets, never as build arguments

Both build types see all of an **App**'s env vars while it builds: a Railpack build through its frontend, a Dockerfile build as BuildKit secrets the Dockerfile reads with `RUN --mount=type=secret,id=NAME,env=NAME`. They are never build arguments, because an `ARG`'s value is kept in the image's history and in its layers' metadata, where anyone who can pull the image reads it, and an App's env vars are mostly database passwords and API keys. BuildKit leaves secret values out of its cache, so each build also gets a sha256 of the values: Railpack's frontend takes it as `secrets-hash` and rebuilds the steps that use a changed secret, and a Dockerfile build gets it as the `PANTALAN_ENV_HASH` build argument, which a Dockerfile declares with `ARG PANTALAN_ENV_HASH` before the steps that should rebuild when a value changes.

## Considered Options

- **Dockerfile builds see no env vars.** We did this, and dropped it: values a frontend bundles at build time (`NEXT_PUBLIC_*`, `VITE_*`) had no way in.
- **Every env var as a `--build-arg`**, as Railway does. A plain `ARG` is enough and a changed value rebuilds by itself, but every value lands in the image.
- **The Admin marks which env vars a build sees.** Fewer secrets in each build, at the cost of a setting per env var to store and show, for a risk a secret mount already removes.
- **`--no-cache` when the env vars changed since the last Deployment.** Needs no line in the Dockerfile, but rebuilds everything on any change and needs the last hash stored.

## Consequences

- A Dockerfile that reads a secret without `ARG PANTALAN_ENV_HASH` before it keeps the old value after a change until something else busts the cache. The Dashboard's hint and the docs show the line.
- With `ARG PANTALAN_ENV_HASH`, any env var change rebuilds the steps after it, runtime-only ones included.
- Moving to build arguments later breaks every Dockerfile written with secret mounts.
