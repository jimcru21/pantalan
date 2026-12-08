---
status: accepted
---

# Private repos go through a GitHub App each install registers

Pantalan reads private GitHub repos only through GitHub Connections: from the Dashboard the Admin has GitHub create a private GitHub App owned by their account or organization (GitHub's manifest flow), then installs it on the repos they choose. Pantalan keeps the App's private key and mints a one-hour installation token for each fetch, passed to git as a header so it never appears in a URL or a Deployment Log. There is one Connection per GitHub account or organization, shared by the whole Node, and Pantalan picks one by the owner in the repo URL. The App asks only to read contents and repo metadata, and subscribes to push events so a push deploys without a webhook on each repo.

We chose this over the per-App deploy keys that `internal/source/git.go` once suggested because one Connection covers every repo of an account, tokens are short-lived, and it opens the way to a repo picker and push events without the Admin pasting keys or webhooks into each repo.

## Considered Options

- **Per-App SSH deploy keys.** Rejected: GitHub allows a deploy key on only one repo, so the Admin pastes a key per App, with no picker and no webhook setup.
- **A personal access token.** Rejected: long-lived and broad; neither Dokploy nor Railway offers it for GitHub.
- **One GitHub App shared by every install, as on Railway.** Rejected: its private key would have to ship with every install.
- **One public App installed on several accounts.** Rejected: anyone could install it and point their pushes at the Node; a private App per account avoids that.

## Consequences

- Each Connection's App private key and webhook secret are long-lived secrets on the Node.
- Public repos still deploy from a pasted URL with no Connection; private repo URLs must be `https://github.com/owner/repo`, since Pantalan holds no SSH key.
- Removing a Connection, or uninstalling the App on GitHub, is allowed; Apps that relied on it fail their next Deployment with a clear message.
- Connecting needs GitHub to send the browser back to the Dashboard's own address, which may be private (untested at the time of writing).
