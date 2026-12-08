package domain

import "time"

// GitHubConnection is a private GitHub App on one GitHub account or
// organization, through which Pantalan reads that account's repos (ADR
// 0005). There is at most one per account. Its private key and webhook
// secret never leave the Node: no API answer carries them.
type GitHubConnection struct {
	ID          string `json:"id"`
	AccountName string `json:"account_name"`
	AccountType string `json:"account_type"` // "User" or "Organization", as GitHub says
	AppID       int64  `json:"app_id"`
	AppURL      string `json:"app_url"` // the App's page on GitHub
	// InstallationID is 0 until the App is installed. InstallationURL is
	// the installation's settings page, where the Admin picks repos.
	InstallationID  int64     `json:"installation_id"`
	InstallationURL string    `json:"installation_url"`
	WebhookURL      string    `json:"webhook_url"` // where GitHub sends the App's pushes
	PrivateKey      string    `json:"-"`           // PEM
	WebhookSecret   string    `json:"-"`
	CreatedAt       time.Time `json:"created_at"`
}

// GitHubRepository is a repo a GitHub Connection's installation can read.
type GitHubRepository struct {
	FullName      string `json:"full_name"` // owner/repo
	URL           string `json:"url"`       // https://github.com/owner/repo
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
}

// GitHubBranch is a branch of a GitHubRepository.
type GitHubBranch struct {
	Name string `json:"name"`
}

// GitHubManifest is what GitHub creates a GitHub App from (its manifest
// flow): the Dashboard posts it to GitHub as a form field.
type GitHubManifest struct {
	Name               string            `json:"name"`
	URL                string            `json:"url"`
	HookAttributes     GitHubHook        `json:"hook_attributes"`
	RedirectURL        string            `json:"redirect_url"` // where GitHub returns once the App exists
	SetupURL           string            `json:"setup_url"`    // where GitHub returns once it is installed
	Public             bool              `json:"public"`
	DefaultPermissions map[string]string `json:"default_permissions"`
	DefaultEvents      []string          `json:"default_events"`
}

// GitHubHook is a manifest's webhook.
type GitHubHook struct {
	URL    string `json:"url"`
	Active bool   `json:"active"`
}
