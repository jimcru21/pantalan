// Plain first sentences for the errors the deployer and Let's Encrypt
// are known to give, matched by their wording. The raw error still shows
// under them: it has the detail. Unknown errors get no sentence.

/** What a deploy error means, and the App setting that fixes it, if one does. */
export type Explained = { says: string; edit?: string };

const deployErrors: [RegExp, Explained][] = [
  [
    /^pull: /,
    { says: "Docker couldn't pull the Image: check its name and tag.", edit: "Change the Image" },
  ],
  [
    /^fetch source: |no GitHub Connection can read/,
    {
      says: "Couldn't fetch the repository: check its URL, branch and access.",
      edit: "Change the Source",
    },
  ],
  [
    /is not in the repository|leads outside the repository/,
    { says: "The Dockerfile path isn't in the repository.", edit: "Change the Source" },
  ],
  [/^build: /, { says: "The build failed: its Deployment Log shows which step." }],
  [
    /set the App's port/,
    { says: "Couldn't tell which port the App listens on: set its port.", edit: "Set the port" },
  ],
  [
    /upgrade the Node agent before deploying/,
    { says: "Upgrade this App Node's agent before deploying with custom health settings." },
  ],
  [
    /the replacement container (restarted|stopped) during startup/,
    { says: "The replacement stopped or restarted before it was ready." },
  ],
  [
    /^readiness check on port/,
    {
      says: "The readiness path didn't return a direct 2xx response before the deadline.",
      edit: "Change the health check",
    },
  ],
  [
    /not healthy after|health check on port/,
    {
      says: "The App started but didn't answer on its port: check the port it listens on.",
      edit: "Change the port",
    },
  ],
  [/stopped within .* of starting/, { says: "The App exited right after starting." }],
];

/** A failed Deployment's error in plain words; undefined for one not known here. */
export function explainDeployError(error: string | undefined): Explained | undefined {
  return error ? deployErrors.find(([re]) => re.test(error))?.[1] : undefined;
}

const certificateErrors = [
  {
    matches: /DNS problem|NXDOMAIN|no valid A records/i,
    kind: "dns",
    says: "Its DNS doesn't point at this Node yet.",
  },
  {
    matches: /rateLimited|too many/i,
    kind: "rate-limit",
    says: "Let's Encrypt's rate limit was reached; it retries later.",
  },
  {
    matches: /timeout|connection refused|unauthorized|invalid response/i,
    kind: "http",
    says: "Let's Encrypt couldn't reach this Node on port 80.",
  },
] as const;

export function certificateProblem(error: string | undefined) {
  return error ? certificateErrors.find(({ matches }) => matches.test(error)) : undefined;
}

const releaseCheckErrors: [RegExp, string][] = [
  [/rate limit/i, "GitHub's API rate limit was reached. Check again later."],
  [
    /no such host|server misbehaving|lookup|dial tcp|timeout|connection refused|network is unreachable/i,
    "Pantalan couldn't reach GitHub: check the Node's DNS and outbound network.",
  ],
];

/** A failed check for a newer Release in plain words; undefined for one not known here. */
export function explainReleaseCheckError(error: string | undefined): string | undefined {
  return error ? releaseCheckErrors.find(([re]) => re.test(error))?.[1] : undefined;
}

/** A failed Certificate's error in plain words; undefined for one not known here. */
export function explainCertificateError(error: string | undefined): string | undefined {
  return certificateProblem(error)?.says;
}
