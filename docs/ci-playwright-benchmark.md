# Playwright provisioning benchmark

**Keep installing Chromium on the runner.** In [#499](https://github.com/jimcru21/pantalan/issues/499), the pinned Playwright image added 9–13 seconds to both cold jobs. It saved 38 and 5 seconds in the warm jobs, but the larger saving included about 24 seconds in the Docker-backed pgAdmin test, outside browser provisioning. In the repeat, pulling the image was 1 second slower than installing Chromium. Provisioning was slower with the image in three of four pairs, and the four-job median was 177 seconds with the image versus 173 seconds on the host (rounded). The samples do not establish a repeatable overall speedup.

## Hosted timings

Both rounds used fresh GitHub-hosted Ubuntu 24.04 x64 runners (runner image `20261129.29.1`). Cold jobs missed isolated npm, Go module and Go build cache keys; warm jobs restored those same keys for their respective modes. Neither mode persisted a browser or Docker image across jobs. Image jobs checked that the Playwright image was absent before pulling it.

The host ran `npx playwright install --with-deps chromium` and `make smoke`. The image jobs pulled `mcr.microsoft.com/playwright:v1.66.0-noble` to match the locked `@playwright/test` version, then ran the existing `make smoke-docker` target. All image pulls resolved to `sha256:34fd38488e4367bb217f88795119f8f07eb2822ee8684d7f24d3430945319bbe`. The job times include setup and cache handling, but not queue time.

| Round | Cache | Browser | Provision (s) | Build and test (s) | Job (s) |
| --- | --- | --- | ---: | ---: | ---: |
| [1](https://github.com/jimcru21/pantalan/actions/runs/50553582267/job/155987885839) | Cold | Host | 26 | 121 | 177 |
| [1](https://github.com/jimcru21/pantalan/actions/runs/50553582267/job/155987885622) | Cold | Image | 36 | 119 | 186 |
| [1](https://github.com/jimcru21/pantalan/actions/runs/50553582267/job/155988807627) | Warm | Host | 23 | 107 | 162 |
| [1](https://github.com/jimcru21/pantalan/actions/runs/50553582267/job/155988807625) | Warm | Image | 16 | 76 | 124 |
| [2](https://github.com/jimcru21/pantalan/actions/runs/50554001497/job/155989217315) | Cold | Host | 24 | 120 | 173 |
| [2](https://github.com/jimcru21/pantalan/actions/runs/50554001497/job/155989217547) | Cold | Image | 36 | 120 | 186 |
| [2](https://github.com/jimcru21/pantalan/actions/runs/50554001497/job/155990183295) | Warm | Host | 26 | 112 | 172 |
| [2](https://github.com/jimcru21/pantalan/actions/runs/50554001497/job/155990183283) | Warm | Image | 27 | 108 | 167 |

## Coverage and failure diagnostics

All eight timing jobs passed all 12 unchanged tests against the built binary with its embedded Dashboard. That includes sign-in and session-cookie requests through the cross-origin guard, CSP enforcement, and real Docker-backed Deployments and App Logs. Both modes used one Playwright worker sharing one Admin, with zero retries. Both used read-only repository permissions, did not persist checkout credentials, and ran Docker only on the ephemeral runner. The image used the same runner Docker daemon via the existing socket mount, not a separate privileged service.

The [host](https://github.com/jimcru21/pantalan/actions/runs/50553582267/job/155987885594) and [image](https://github.com/jimcru21/pantalan/actions/runs/50553582267/job/155987885344) failure probes each passed the 12 regular tests, failed the one intentional browser assertion and uploaded a trace. Both the [host artifact](https://github.com/jimcru21/pantalan/actions/runs/50553582267/artifacts/17336615147) and the [image artifact](https://github.com/jimcru21/pantalan/actions/runs/50553582267/artifacts/17335898344) were downloaded before their seven-day expiry; each contained a valid `trace.zip` recording the intended assertion failure.
