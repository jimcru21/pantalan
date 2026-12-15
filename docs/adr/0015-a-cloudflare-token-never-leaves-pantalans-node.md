---
status: accepted
---

# The Cloudflare token never leaves Pantalan's Node

The **Cloudflare Connection**'s API token stays on the **Node** Pantalan is installed on. A Domain's Cloudflare Origin CA **Certificate** is still made on the **App Node** that serves the Domain: its Node agent generates the private key and sends only a CSR over its link, Pantalan has Cloudflare sign it, and the signed certificate goes back. DNS records are written only by Pantalan. This keeps ADR 0006's rule that private keys never cross a Node agent's link, and an added Node, which is the most exposed, never holds a token that can rewrite every DNS record in the account's zones.

## Considered Options

- **Give each Node agent the token**, so it gets and renews its Certificates on its own the way it does with Let's Encrypt. Dropped because a single compromised App Node would then control the account's DNS.
- **Generate the key on Pantalan's Node and send it to the App Node.** Dropped because it breaks ADR 0006.

## Consequences

- When Pantalan can't reach an App Node, that Node can't renew its Origin CA Certificates. They last 15 years, so this matters much less than it would for Let's Encrypt.
