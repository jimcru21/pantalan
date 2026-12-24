package domain

import "time"

// TemplateReviewIdentity identifies exactly the accepted Template being reviewed.
type TemplateReviewIdentity struct {
	Repository string `json:"repository"`
	Tag        string `json:"tag"`
	SHA256     string `json:"sha256"`
	Slug       string `json:"slug"`
	Revision   int64  `json:"revision"`
}

const (
	TemplateInputProject  = "project"
	TemplateInputAppNode  = "app-node"
	TemplateInputHostname = "hostname"
	TemplateInputEmail    = "email"
	TemplateInputSecret   = "secret"
	TemplateInputInteger  = "integer"
	TemplateInputPort     = "port"
	TemplateInputBoolean  = "boolean"
	TemplateInputEnum     = "enum"
	TemplateInputString   = "string"
	TemplateGroupAdvanced = "advanced"
	TemplateSchemeHTTP    = "http"
	TemplateSchemeHTTPS   = "https"

	TemplateBooleanTrue     = "true"
	TemplateBooleanFalse    = "false"
	TemplateFieldAttempt    = "id"
	TemplateFieldIdentity   = "identity"
	TemplateFieldName       = "name"
	TemplateFieldNode       = "node_id"
	TemplateFieldInputs     = "inputs."
	TemplateFieldNames      = "names."
	TemplateFieldExtraEnv   = "extra_env."
	TemplateFieldAuthority  = "certificate_authority."
	TemplateFieldReplaceDNS = "replace_dns_record."
)

type TemplateSetupStatus string

const (
	TemplateSetupPending   TemplateSetupStatus = "pending"
	TemplateSetupBlocked   TemplateSetupStatus = "blocked"
	TemplateSetupComplete  TemplateSetupStatus = "complete"
	TemplateSetupAbandoned TemplateSetupStatus = "abandoned"
)

type TemplateDomainOptions struct {
	CertificateAuthority CertificateAuthority `json:"certificate_authority,omitempty"`
	ReplaceDNSRecord     *bool                `json:"replace_dns_record,omitempty"`
	DNSConflictToken     string               `json:"dns_conflict_token,omitempty"`
}

// TemplateSetup reports accepted work and the identities of resources it created.
type TemplateSetup struct {
	ID           string                  `json:"id"`
	ProjectID    string                  `json:"project_id"`
	Identity     TemplateReviewIdentity  `json:"identity"`
	TemplateName string                  `json:"template_name"`
	Apps         []TemplateSetupApp      `json:"apps"`
	Databases    []TemplateSetupDatabase `json:"databases,omitempty"`
	Status       TemplateSetupStatus     `json:"status"`
	Blocker      string                  `json:"blocker,omitempty"`
	CreatedAt    time.Time               `json:"created_at"`
}

type TemplateSetupRecovery struct {
	App   string `json:"app"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// TemplateEnvEntry is a list entry so duplicate names cannot be silently merged.
type TemplateEnvEntry struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type TemplateSetupApp struct {
	Key             string                `json:"key"`
	Name            string                `json:"name"`
	NodeID          string                `json:"node_id"`
	ID              string                `json:"id,omitempty"`
	Volumes         []TemplateSetupVolume `json:"volumes"`
	DomainHostnames []string              `json:"domain_hostnames,omitempty"`
	DeploymentID    string                `json:"deployment_id,omitempty"`
}

type TemplateSetupDatabase struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	NodeID string `json:"node_id"`
	ID     string `json:"id,omitempty"`
}

type TemplateSetupVolume struct {
	Path string `json:"path"`
	ID   string `json:"id,omitempty"`
}
