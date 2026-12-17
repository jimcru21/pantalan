---
status: accepted
---

# The Build Node keeps a registry for the App Node to pull from

A build on the **Build Node** pushes its image to a zot registry there, and the **App Node** Pantalan is installed on pulls it, so only the layers it doesn't already have cross the Node agent's link: `--load` sent the whole image every time. zot runs as a container Pantalan manages through the Build Node's Docker, pinned by digest in the code like BuildKit, and listens on the Build Node's `127.0.0.1` only, without auth. The App Node's Docker pulls from `127.0.0.1:<port>`, which Pantalan relays to it through the Node agent's link as it already relays the Build Node's Docker socket; Docker pulls from a loopback registry over plain HTTP, so there is no certificate, no open port and no `daemon.json` change. The pulled image is tagged `pantalan/<app>:<deployment>` and the registry's name untagged, so nothing after the pull changes. The registry only holds an image until it is pulled, since the App Node compares layers against its own images, never the registry's: zot deletes each tag 24 hours after its push, and Pantalan never deletes from it. A push or pull that fails fails the **Deployment**: there is no fallback to `--load`.

## Considered Options

- **`--load` into the App Node's Docker.** We did this, and dropped it: every Deployment sent the whole image, unchanged base layers included.
- **CNCF Distribution (`registry:3`).** The reference registry, but it frees space only stopped or read-only, so Pantalan would have to stop it between builds.
- **A registry served by the Node agent itself.** No image to pin, but Pantalan would carry the push side of the distribution API.
- **A registry on an open port of the Build Node.** Reachable from any Node without the link, but it needs TLS, auth and a firewall rule.

## Consequences

- Only the App Node Pantalan is installed on pulls from the registry. Another App Node still gets the image from it by save and load, until its Node agent can relay to the Build Node as well.
- zot's images take the Build Node's disk for up to a day after their push.
