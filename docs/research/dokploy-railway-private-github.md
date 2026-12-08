# How Dokploy and Railway deploy from private GitHub repos

Research for [#95](https://github.com/jimcru21/pantalan/issues/95). Sources: Dokploy's GitHub source at commit [`5c7ae73`](https://github.com/Dokploy/dokploy/tree/5c7ae73db3158d4d5b352751fecf0f820994d138) (7 December 2026), Dokploy's docs, Railway's docs and GitHub's docs, all read on 8 December 2026. Pantalan terms (Admin, App, Deployment, Node) are used where they map onto the other platforms.

## Answer in brief

- **Dokploy (self-hosted)** offers two paths. The main one is a GitHub App that **each install creates for itself** through GitHub's manifest flow. Dokploy stores the App's private key and webhook secret in its own Postgres and mints a short-lived installation token for every clone. The second is a **generic "Git" source**: any git URL, plus an optional SSH key that the operator adds to GitHub as a deploy key, with push deploys through a per-App webhook URL that the operator sets up by hand. The GitHub provider has no personal access token option.
- **Railway (SaaS)** uses **one shared GitHub App that Railway owns** ([`railway-app`](https://github.com/apps/railway-app)). Each Railway user links their GitHub account, and the App's installation scope decides which private repos are visible. The docs mention no deploy keys or personal access tokens for git sources. Without GitHub, `railway up` uploads local code.
- **No public URL:** Dokploy's App creation, repo listing and cloning only need **outbound** HTTPS from the instance, plus a browser that can reach the Dashboard. Push deploys need GitHub to reach `/api/deploy/github`. When GitHub can't deliver, nothing deploys: GitHub does not retry failed deliveries, and Dokploy has no polling fallback (none found in the source). Deploys still work by hand or through the API.

## Dokploy

### GitHub App: creation (manifest flow)

- The "Create GitHub App" dialog builds a [GitHub App manifest](https://docs.github.com/en/apps/sharing-github-apps/registering-a-github-app-from-a-manifest) in the browser and POSTs it to `https://github.com/settings/apps/new`. For an organisation it posts to `/organizations/<org>/settings/apps/new` instead, with `state=gh_init:<orgId>:<userId>` ([add-github-provider.tsx](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/settings/git/github/add-github-provider.tsx#L33-L60)). GitHub Enterprise base URLs are also accepted.
- Manifest contents (same file):
  - `name: Dokploy-<date>-<random>`, `public: false`, `request_oauth_on_install: true`
  - `redirect_url: <origin>/api/providers/github/setup?...`, `callback_urls: [<origin>/api/providers/github/setup]`
  - `hook_attributes.url: <origin>/api/deploy/github`
  - `default_permissions: { contents: read, metadata: read, emails: read, pull_requests: write }`
  - `default_events: [pull_request, push]`
  - `<origin>` is the browser's `document.location.origin`, so the URLs come from whatever address the Admin used to open the Dashboard. No server-side "public URL" setting is involved.
- `pull_requests: write` exists for preview Deployments: Dokploy posts a comment on the PR when it blocks a preview whose author lacks write access ([routes/deploy/github.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/routes/deploy/github.ts)).
- **Setup handler** ([setup.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/routes/providers/github/setup.ts)): on `state=gh_init`, Dokploy calls `POST /app-manifests/{code}/conversions` and saves `id`, `client_id`, `client_secret`, `webhook_secret` and `pem` (the private key). The Dashboard then shows an **Install** button. It links to `<app html_url>/installations/new?state=gh_setup:<githubId>` ([show-git-providers.tsx](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/src/components/dashboard/settings/git/show-git-providers.tsx#L236)). Because `request_oauth_on_install` is true, GitHub sends the browser back to the callback URL with `installation_id`, and the handler stores it on the `github` row. GitHub requires all three manifest steps to finish within one hour ([GitHub docs](https://docs.github.com/en/apps/sharing-github-apps/registering-a-github-app-from-a-manifest)).
- The Admin chooses all repos or selected repos when installing ([Dokploy docs: GitHub](https://docs.dokploy.com/docs/core/github)).

### Where the secrets live

- Table `github` ([schema/github.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/github.ts#L9-L22)) holds `githubAppId`, `githubClientId`, `githubClientSecret`, `githubInstallationId`, `githubPrivateKey`, `githubWebhookSecret` and `githubUrl`.
- The private key and webhook secret are **plain `text` columns**. SSH private keys, by contrast, use `encryptedText`, which encrypts with `ENCRYPTION_KEY` or `BETTER_AUTH_SECRET` ([schema/ssh-key.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/ssh-key.ts#L18), [Dokploy docs: SSH Keys](https://docs.dokploy.com/docs/core/ssh-keys)). Conclusion from the schema: the GitHub App private key is stored unencrypted. No other encryption layer was found.

### Installation tokens for clone

- `authGithub` builds an Octokit with `@octokit/auth-app` `createAppAuth` from `{appId, privateKey, installationId}`. `getGithubToken` requests an `installation` token ([utils/providers/github.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/utils/providers/github.ts#L72-L106)). A token is minted for each clone and is not stored. GitHub installation tokens expire after one hour ([GitHub docs](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-an-installation-access-token-for-a-github-app)).
- The clone is `git -c http.<origin>/.extraHeader="Authorization: Basic base64(oauth2:<token>)" clone --branch <b> --depth 1 <https url>`. Sending the token as a header "keeps the token out of build logs" ([utils/providers/git.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/utils/providers/git.ts#L22-L26), [github.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/utils/providers/github.ts#L236)).

### Repo and branch picking

- Repos come from `apps.listReposAccessibleToInstallation` and branches from `repos.listBranches`, both called with the installation token ([github.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/utils/providers/github.ts#L240-L290)). The tRPC router ([routers/github.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/github.ts#L45-L59)) serves them to `save-github-provider.tsx`, where the user picks a provider, then a repo, then a branch.
- Each Application is bound to one repo and one branch. For several environments, the docs say to make one Application per branch ([Dokploy docs: GitHub](https://docs.dokploy.com/docs/core/github)).

### Push webhooks

- One endpoint per GitHub App, `POST /api/deploy/github` ([routes/deploy/github.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/routes/deploy/github.ts)):
  1. Require `x-hub-signature-256`.
  2. Find the `github` row by `payload.installation.id`.
  3. Verify the HMAC with that row's `githubWebhookSecret` (`@octokit/webhooks`).
  4. Skip commits marked `[skip ci]` and similar.
  5. On `push`, queue a Deployment for every Application or Compose with `autoDeploy`, `triggerType=push` and a matching owner, repo, branch and `githubId`. Watch paths filter this further. A tag push deploys Apps that have `triggerType=tag`.
  6. `pull_request` events drive preview Deployments.
- For the GitHub App path the docs say auto-deploy is on by default and needs no configuration ([Dokploy docs: Auto Deploy](https://docs.dokploy.com/docs/core/auto-deploy)).
- **Generic webhook:** each Application also has its own URL, `/api/deploy/<refreshToken>`, matched on `applications.refreshToken` ([refresh-token.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/routes/deploy/refresh-token.ts#L41-L56)). The operator pastes it into the repo's webhook settings by hand. It covers the "Git", GitLab, Bitbucket, Gitea and DockerHub sources, and it rejects pushes from other branches with "Branch Not Match" ([Auto Deploy docs](https://docs.dokploy.com/docs/core/auto-deploy)).
- **API deploy:** `POST /api/application.deploy` with an `x-api-key` token ([Auto Deploy docs](https://docs.dokploy.com/docs/core/auto-deploy)).
- **When GitHub can't reach the instance:** GitHub records the delivery as failed and **does not redeliver automatically**. Redelivery is manual, or a script calls the deliveries REST API ([GitHub docs](https://docs.github.com/en/webhooks/using-webhooks/handling-failed-webhook-deliveries)). I found no polling of GitHub anywhere in the Dokploy source, so those pushes never deploy unless someone deploys by hand or through the API.

### Without a public URL

- What still works, inferred from the code paths above:
  - Creating and installing the App: the GitHub-to-Dokploy legs are browser redirects, and the code exchange is an outbound call from Dokploy to the GitHub API.
  - Listing repos and branches, and cloning: all outbound.
- What breaks: push and PR webhooks, because the hook URL is the browser origin. With `http://10.0.0.5:3000` it can never be delivered.
- Not confirmed: whether GitHub refuses a manifest whose `hook_attributes.url` is a private address or `localhost`. Dokploy's docs do not cover the no-public-URL case.

### Deploy keys (SSH) and personal access tokens

- **SSH (deploy key) path:** the "Git" source type takes any `customGitUrl` and branch plus an optional `customGitSSHKeyId` ([utils/providers/git.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/utils/providers/git.ts#L27-L100)).
  - SSH keys are generated (RSA 2048 or Ed25519) or pasted under **SSH Keys**, encrypted at rest, and their private key is visible only to owners and admins. The docs say they are "only for `Git` provider" ([Dokploy docs: SSH Keys](https://docs.dokploy.com/docs/core/ssh-keys)).
  - At clone time Dokploy writes the key to `/tmp/id_rsa`, runs `ssh-keyscan` (best effort) and clones with `StrictHostKeyChecking=accept-new`.
  - On GitHub the operator adds the public key as a [deploy key](https://docs.github.com/en/authentication/connecting-to-github-with-ssh/managing-deploy-keys): one repo per key, read-only unless write is granted.
  - No repo or branch picker: the URL and branch are typed in. Push deploys need the manual per-App webhook URL above.
- **Personal access tokens:** the GitHub provider has none (no field in the `github` schema). The docs mention no PAT path for GitHub. A token embedded in an HTTPS `customGitUrl` might work, since git would honour it, but it is not a documented feature. (The GitLab, Gitea and Bitbucket providers have their own token fields. They were not examined.)

### Credential scope

- A GitHub App (`git_provider` row) belongs to one Dokploy **organization** (`organizationId`) and is owned by the **user** who created it (`userId`). Other users see it only if `sharedWithOrganization` is true, if they are org owners or admins, or if it is assigned to them ([schema/git-provider.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/db/schema/git-provider.ts#L24-L39), [services/git-provider.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/packages/server/src/services/git-provider.ts#L104-L157)). Per-member assignment (`allForPermissions`) requires an enterprise licence ([routers/git-provider.ts](https://github.com/Dokploy/dokploy/blob/5c7ae73db3158d4d5b352751fecf0f820994d138/apps/dokploy/server/api/routers/git-provider.ts#L116-L124)).
- On the GitHub side, one App installation covers whatever repos were picked on one GitHub account or org. Several providers, meaning several Apps, can exist side by side.
- Each Application or Compose references one provider (`githubId`) or one SSH key (`customGitSSHKeyId`), so selection happens per service. SSH keys are organization-scoped.

## Railway

- **Mechanism:** Railway's own shared GitHub App, the [Railway GitHub App](https://github.com/apps/railway-app). "Railway requires a valid GitHub account to be linked", and the user is prompted to link one when deploying from a GitHub repo ([Quick Start](https://docs.railway.com/quick-start)). Private repos are granted through Account Settings: Account Integrations, GitHub, **Edit Scope** ([Templates: private repo support](https://docs.railway.com/templates/create)). Other Railway features say the Railway GitHub App "needs access to the repository, and your account needs GitHub connected" ([Automations](https://docs.railway.com/ai/automations)).
- **Permissions requested:** not listed in Railway's docs. **Not confirmed.**
- **Deploy keys and personal access tokens:** not documented for git sources. The only PAT in Railway's docs is a classic PAT for pulling images from GHCR ([Services guide](https://docs.railway.com/guides/services)). **Not offered, as far as the docs show.** The alternative is the CLI: `railway up` "Deploy current directory" ([CLI guide](https://docs.railway.com/guides/cli)).
- **Push deploys** ([GitHub autodeploys](https://docs.railway.com/deployments/github-autodeploys)):
  - Services linked to a repo deploy automatically on new commits to the connected branch.
  - Autodeploy needs at least one **project member** whose connected GitHub account has contributor access.
  - Optional "Wait for CI" holds a deployment until GitHub Actions check suites finish, with a two-hour cap. It needs updated App permissions.
  - Pushes from repo members without a linked Railway account become a **Deployment Approval** instead of deploying ([Services guide](https://docs.railway.com/guides/services)).
- **When delivery fails:** the troubleshooting advice is to "check the Railway and GitHub status pages for known webhook delivery issues". The manual fallback is "Deploy Latest Commit" from the command palette. Whether Railway reconciles missed pushes by polling is **not documented**. Railway is SaaS, so the public-URL problem does not arise.
- **Repo and branch picking:** search and pick the repo in the "Deploy from GitHub repo" flow or under Service Settings, Connect Repo. The trigger branch is chosen in Service Settings ([Quick Start](https://docs.railway.com/quick-start), [Services guide](https://docs.railway.com/guides/services), [GitHub autodeploys](https://docs.railway.com/deployments/github-autodeploys)).
- **Scope:**
  - The GitHub link belongs to the **user account**. Repo visibility is the App installation's scope on GitHub.
  - The link to a repo and branch is per **service**.
  - Autodeploy eligibility depends on the **project's** members.
  - Workspace admins can restrict deployments to approved GitHub orgs, chosen from orgs where the Railway App is installed ([Guardrails](https://docs.railway.com/enterprise/guardrails)).

## What each method costs a self-hosted install

| Method | Setup for the Admin | Secrets Pantalan must hold | Needs inbound reachability from GitHub | Repo/branch picker | Push deploys |
|---|---|---|---|---|---|
| Per-install GitHub App (Dokploy model) | Two clicks plus a GitHub round-trip, within one hour | App private key (PEM), webhook secret, client secret. Long-lived; Dokploy keeps them unencrypted | Only for webhooks | Yes, via the installation token | Automatic, one webhook per App, HMAC-verified |
| Shared vendor App (Railway model) | Link the account | None on the instance: the vendor holds the key | Vendor's endpoint | Yes | Automatic |
| SSH deploy key ("Git" source) | Generate the key, paste it into each repo's Deploy keys, type the URL and branch | One SSH private key per repo (GitHub allows a deploy key on only one repo) | Only for the manual webhook | No | Manual webhook per App. The only secret is the random token in the URL: the generic route checks no signature |
| PAT | Not offered by either platform for GitHub | n/a | n/a | n/a | n/a |

A shared vendor App does not fit a self-hosted install: the App's private key would have to ship to every instance. That is why Dokploy has each install register its own App.
