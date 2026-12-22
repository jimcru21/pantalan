---
status: accepted
---

# Share service-scoped ban decisions, not Firewall rules

Pantalan keeps temporary IP ban decisions with their protected service, originating Node and original expiry. The authenticated Node agent link carries decisions, not failed sign-in counters: Fail2Ban still decides locally, and only the managed SSH boundary may install SSH bans, on verified OpenSSH listeners. A fleet-wide Firewall block would also deny unrelated Apps or the Dashboard access from the same IP, so shared decisions never change UFW or operator-owned jails (ADR 0012, ADR 0021).

An occurrence and a report that it is enforced are different facts. A disconnected Node may enforce only the unexpired remainder it knows about; a lift is durable and suppresses occurrences started before it, even if they arrive later. Bans already active when collection starts stay local. App bans belong at the public App proxy, never in the SSH boundary or the Firewall.
