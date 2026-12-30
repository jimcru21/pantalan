// Links into the project's own docs, for "Learn more" beside what they explain.
const base = "https://github.com/jimcru21/pantalan/blob/main/docs/";

export const docs = {
  firewall: `${base}installation.md#firewall`,
  firewallPage: `${base}administration.md#firewall`,
  adminAccount: `${base}administration.md#admin-account`,
  authenticatorRecovery: `${base}administration.md#lost-password-or-authenticator`,
  dashboardDomain: `${base}administration.md#dashboard-domain`,
  upgrades: `${base}administration.md#upgrades`,
  backupDestination: `${base}administration.md#database-backup-destination`,
  installationBackupVerification: `${base}administration.md#submit-a-verification-receipt`,
  // Cloudflare's own page for making an API token; the docs have no Cloudflare section.
  cloudflareTokens: "https://dash.cloudflare.com/profile/api-tokens",
  buildNode: `${base}installation.md#add-a-build-node`,
};
