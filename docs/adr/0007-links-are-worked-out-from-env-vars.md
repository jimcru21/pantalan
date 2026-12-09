---
status: accepted
---

# Links are worked out from env vars, never declared

The Project page draws a Link between two Apps of one Project. Pantalan works each Link out: App X links to App Y when one of X's env var values addresses Y's Internal name as a hostname. The Admin never declares one, because that is how Apps in a Project really reach each other, so a declared Link could only repeat the env vars or disagree with them, and it would be one more thing to keep up to date.

## Considered Options

- **Declared by the Admin**, a "connects to" setting on each App: exact, but it drifts from the env vars the moment either changes, and an App with nothing declared looks standalone when it isn't.

## Consequences

- Only the fact of a Link leaves the server. Env var values stay behind the env endpoint.
- A Link can be wrong: an Internal name that appears as a hostname in an unrelated value draws one, and an App reached through its public Domain draws none.
- Links are not stored, so renaming an App or editing env vars changes them with no migration.
