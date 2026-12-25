package service

import (
	"encoding/json"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

const unsupportedSetup = "This version cannot set up a Template without an Image App or with unused inputs."

type setupWorkKind uint8

const (
	setupWorkloadBatch setupWorkKind = iota
	setupVolume
	setupDomain
	setupAdmission
)

type setupWork struct {
	kind          setupWorkKind
	app, resource int // Indexes into Apps and, for a Volume or Domain, that App's resource slice.
}

const setupWorkloads = 1

// checkpoints yields the durable checkpoint earned by each piece of work.
// This ordering must also interpret plans written by older Releases.
func (p TemplateSetupPlan) checkpoints(yield func(int, setupWork) bool) {
	step := setupWorkloads
	if !yield(step, setupWork{kind: setupWorkloadBatch}) {
		return
	}
	for i, a := range p.Apps {
		for j := range a.Volumes {
			step++
			if !yield(step, setupWork{kind: setupVolume, app: i, resource: j}) {
				return
			}
		}
		for j := range a.Domains {
			step++
			if !yield(step, setupWork{kind: setupDomain, app: i, resource: j}) {
				return
			}
		}
	}
	for i := range p.Apps {
		step++
		if !yield(step, setupWork{kind: setupAdmission, app: i}) {
			return
		}
	}
}

func (p TemplateSetupPlan) provisionedStep() int {
	var last int
	for step, work := range p.checkpoints {
		if work.kind == setupAdmission {
			break
		}
		last = step
	}
	return last
}

// TemplateSetupOffer is also used by confirmation, so the review never offers
// to apply a declaration the Setup worker cannot fully provision.
func TemplateSetupOffer(raw json.RawMessage) string {
	_, reason := templateSetupDeclaration(raw)
	return reason
}

func templateSetupDeclaration(raw json.RawMessage) (setupDeclaration, string) {
	var d struct {
		Name      string
		Project   string
		Databases []struct {
			Name, Node, Version, Username, DatabaseName, PasswordInput string
			Engine                                                     domain.Engine
			Persistence                                                *bool
		}
		Inputs []setupInput
		Apps   []struct {
			Name, DisplayName, Node, Image string
			HTTPPort                       int `json:"httpPort"`
			Volumes                        []struct{ Name, MountPath string }
			Domains                        []setupDomainDeclaration
			Settings                       []setupSetting
			Readiness                      struct{ Path string }
		}
	}
	if err := json.Unmarshal(raw, &d); err != nil || len(d.Apps) == 0 {
		return setupDeclaration{}, unsupportedSetup
	}
	out := setupDeclaration{name: d.Name, apps: make([]setupAppDeclaration, 0, len(d.Apps))}
	used := map[string]bool{d.Project: true}
	for _, a := range d.Apps {
		for _, setting := range a.Settings {
			if setting.Source == "input" {
				used[setting.Input] = true
			}
		}
		for _, d := range a.Domains {
			used[d.Hostname] = true
		}
		used[a.Node], used[a.DisplayName] = true, true
		app := setupAppDeclaration{
			app:  domain.App{Name: a.Name, Image: a.Image, BuildType: domain.BuildImage, Port: a.HTTPPort, HTTPHealthPath: a.Readiness.Path},
			node: a.Node, displayName: a.DisplayName,
			volumes: make([]domain.Volume, 0, len(a.Volumes)),
			domains: a.Domains, settings: a.Settings,
		}
		if err := domain.ValidateRef(app.app.Image); err != nil {
			return setupDeclaration{}, "This Template declares an Image reference Pantalan cannot deploy."
		}
		for _, v := range a.Volumes {
			volume := domain.Volume{ID: v.Name, Path: v.MountPath}
			if err := domain.CheckVolume(app.volumes, volume); err != nil {
				return setupDeclaration{}, "This Template declares a Volume path Pantalan cannot use."
			}
			app.volumes = append(app.volumes, volume)
		}
		out.apps = append(out.apps, app)
	}
	for _, db := range d.Databases {
		used[db.Node], used[db.PasswordInput] = true, true
		out.databases = append(out.databases, setupDatabaseDeclaration{
			database: domain.Database{Name: db.Name, Engine: db.Engine, Version: db.Version, Username: db.Username, DatabaseName: db.DatabaseName, Persistence: db.Persistence},
			node:     db.Node, passwordInput: db.PasswordInput,
		})
	}
	for _, input := range d.Inputs {
		if !used[input.Name] {
			return setupDeclaration{}, unsupportedSetup
		}
		if input.Name != d.Project {
			out.inputs = append(out.inputs, input)
		}
	}
	return out, ""
}

type setupDeclaration struct {
	name      string
	apps      []setupAppDeclaration
	databases []setupDatabaseDeclaration
	inputs    []setupInput
}

type setupAppDeclaration struct {
	app               domain.App
	volumes           []domain.Volume
	node, displayName string
	domains           []setupDomainDeclaration
	settings          []setupSetting
}

type setupDatabaseDeclaration struct {
	database            domain.Database
	node, passwordInput string
}

func (d setupDeclaration) validateNames(name string, names map[string]string) error {
	if name != "" && (len(d.apps) != 1 || len(names) != 0) {
		return domain.InvalidField("names", "Provide names by declared App for this Template.")
	}
	for key := range names {
		found := false
		for _, app := range d.apps {
			if app.app.Name == key && app.displayName == "" {
				found = true
				break
			}
		}
		if !found {
			for _, db := range d.databases {
				if db.database.Name == key {
					found = true
					break
				}
			}
		}
		if !found {
			return domain.InvalidField("names", "Provide names only for declared Databases or Apps without a declared name input.")
		}
	}
	return nil
}

func (d setupDeclaration) resolveApp(a setupAppDeclaration, project, name string, inputs map[string]string) (domain.App, error) {
	app := a.app
	app.ProjectID, app.NodeID = project, inputs[a.node]
	if app.NodeID == "" {
		return domain.App{}, domain.InvalidField(domain.TemplateFieldNode, "Choose an App Node.")
	}
	if a.displayName != "" {
		if name != "" {
			return domain.App{}, domain.InvalidField(domain.TemplateFieldName, "Set the App name using its declared Template input.")
		}
		name = inputs[a.displayName]
		if strings.TrimSpace(name) == "" {
			return domain.App{}, domain.InvalidField(domain.TemplateFieldName, "Enter an App name.")
		}
	}
	if name != "" {
		app.Name = strings.TrimSpace(name)
	}
	return app, nil
}

func (d setupDeclaration) appField(a setupAppDeclaration, field string) string {
	if len(d.apps) == 1 && len(d.databases) == 0 {
		return field
	}
	switch field {
	case domain.TemplateFieldName:
		if a.displayName != "" {
			return domain.TemplateFieldInputs + a.displayName
		}
		return domain.TemplateFieldNames + a.app.Name
	case domain.TemplateFieldNode:
		return domain.TemplateFieldInputs + a.node
	}
	return field
}
