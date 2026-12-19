package httpapi

import "github.com/pantalan/pantalan/internal/domain"

// App is how every App response shows an App: its settings, its state,
// its Internal name (read-only: it follows the name), and the names of
// its env vars, sorted. Values may be secrets, so they appear only in the
// env endpoint's answer (AppEnv), never here.
type App struct {
	domain.App `tstype:",extends"`
	// State is worked out from the App's Deployments each time the App
	// is read, never stored: a stored copy would have to follow every
	// Deployment that goes live or fails.
	State        domain.AppState `json:"state" tstype:"domain.AppState"`
	InternalName string          `json:"internal_name"`
	EnvNames     []string        `json:"env_names"`
	// PublicIP is that of the App Node the App's Project is on, which its
	// Domains' A records must point at; missing while it is unknown, and
	// in the list of Apps.
	PublicIP string `json:"public_ip,omitempty"`
	// DeploymentSummary and ServingPublicIP are supplied by GET of one App.
	DeploymentSummary *domain.AppDeployments `json:"deployment_summary,omitempty" tstype:"domain.AppDeployments"`
	ServingPublicIP   string                 `json:"serving_public_ip,omitempty"`
}

func appOf(a domain.App, state domain.AppState) App {
	return App{App: a, State: state, InternalName: domain.InternalName(a.Name), EnvNames: domain.EnvNames(a.Env)}
}

// UpdatedApp is the answer to PUT /api/v1/apps/{id}: the App, and when
// the edit moved it to a Project on another App Node, that Node's Public
// IP, which its Domains' A records must now point at ("" while unknown).
type UpdatedApp struct {
	App             `tstype:",extends"`
	MovedToPublicIP string `json:"moved_to_public_ip,omitempty"`
}

// AppListItem is one row of GET /api/v1/apps: the App, and its newest
// Deployment so the list can show each App's status without a request per
// App. LatestDeployment is missing for an App never deployed. Links are
// the IDs of the Apps and Databases it links to (ADR 0007), sorted, empty
// for none.
type AppListItem struct {
	App              `tstype:",extends"`
	Links            []string           `json:"links"`
	LatestDeployment *domain.Deployment `json:"latest_deployment,omitempty" tstype:"domain.Deployment"`
}
