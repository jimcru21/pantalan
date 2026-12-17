---
status: accepted
---

# A Zone's DNS records live only in Cloudflare

The **Admin** changes any DNS record of a **Zone** the **Cloudflare Connection** sees from the Dashboard, and Pantalan keeps no copy of them: it reads a Zone's records from Cloudflare when the Zone is opened and writes each change straight back. Cloudflare stays the one place a record lives, so a change made in Cloudflare's own dashboard shows the next time the Zone is opened, and no stale copy can write over it. Changing a **Domain**'s record there sets it by hand, the same as keeping the records in conflict when adding the Domain: Pantalan stops keeping it until the Admin has it replace them.

## Considered Options

- **Keep a copy of each Zone's records in the SQLite file, synced on a timer.** A Zone would open while Cloudflare is down, but the copy goes stale whenever someone uses Cloudflare's dashboard, and a write made from a stale copy can undo their change.
- **Lock a Domain's record in the Zone**, so it changes only from its App's Domains tab. Dropped because the Admin sometimes needs a Domain to point where Pantalan wouldn't put it, such as a CDN or a failover address, and Pantalan already has a set-by-hand state for that.

## Consequences

- A Zone can't be opened or changed while Cloudflare can't be reached; the Dashboard says so instead of showing old records.
- The token's DNS Edit permission now reaches every record of every Zone the Connection sees, not only the Domains' A records. ADR 0015 still holds: only Pantalan's **Node** holds the token.
- A Domain set by hand no longer follows its **App** to another **App Node**: the Admin repoints it, or has Pantalan replace it.
