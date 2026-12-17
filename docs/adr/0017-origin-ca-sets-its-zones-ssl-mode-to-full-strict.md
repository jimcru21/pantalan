---
status: accepted
---

# Cloudflare Origin CA sets its Zone's SSL mode to Full (strict)

When a **Domain** goes on Cloudflare Origin CA, added with it or switched to it, Pantalan sets the SSL mode of the Domain's **Zone** to Full (strict) through the **Cloudflare Connection**, and does the same for every Zone holding such a Domain when the token is saved or replaced. Anything else breaks the Domain: in Flexible, Cloudflare reaches it over plain HTTP and Pantalan's redirect to HTTPS loops, and Full doesn't check the certificate. Leaving the switch to the **Admin** in Cloudflare's dashboard was the one step left between adding a Domain and having it work. Pantalan never puts the mode back, as it can't know what relied on the old one or now relies on strict.

## Considered Options

- **Read the mode and warn, never write it** (#360). We did this, and dropped it: the warning only told the Admin to make a change Pantalan can make itself.
- **A button on the warning that sets it**, so the Admin agrees to each zone-wide change. Dropped for adding a step to every new Zone.
- **A Cloudflare Configuration Rule per Domain** setting Full (strict) for its hostname only. Nothing else in the Zone changes, but the token needs a rules permission and Pantalan has to keep one rule per Domain in step with it.

## Consequences

- The mode covers the whole Zone, so another proxied site in it whose origin has no valid certificate starts failing with Cloudflare's 526.
- The token needs Zone Settings Edit, in place of Zone Settings Read. Without it, Origin CA still works and the Domain's row warns about the mode, as before.
- A failed write isn't retried or notified: the row keeps warning until the mode is Full (strict), however it gets there.
