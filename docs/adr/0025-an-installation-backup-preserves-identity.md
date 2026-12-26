# An Installation Backup preserves identity for one replacement Node

Node agents trust the Dashboard's public key and authenticate with individual secrets. An Installation Backup preserves the corresponding private key and Node registrations so surviving Nodes can reconnect without fresh enrollment when the Dashboard is reachable at the address they know. A changed address may require updating that address; it does not by itself require a new identity.

Restoration replaces an installation, never clones it. The original must stay offline before the replacement takes control, or both could manage the same workloads. Admin credentials survive, but Dashboard sessions do not.

Because the copy carries this authority and external credentials off the Node, it requires authenticated encryption with recovery material the Admin keeps independently of Pantalan. In particular, a Cloudflare token may travel in the encrypted copy, not as a credential available to storage providers or Node agents (ADR 0015).
