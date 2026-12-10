package httpapi

import "github.com/pantalan/pantalan/internal/domain"

// App is how every App response shows an App: its settings, its Internal
// name (read-only: it follows the name), and the names of its env vars,
// sorted. Values may be secrets, so they appear only in the env
// endpoint's answer (AppEnv), never here.
type App struct {
	domain.App   `tstype:",extends"`
	InternalName string   `json:"internal_name"`
	EnvNames     []string `json:"env_names"`
}

func appOf(a domain.App) App {
	return App{App: a, InternalName: domain.InternalName(a.Name), EnvNames: domain.EnvNames(a.Env)}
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
