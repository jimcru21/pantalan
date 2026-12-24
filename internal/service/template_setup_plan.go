package service

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

const unsupportedSetup = "This version can set up Image Apps with Volumes, Domains and HTTP readiness checks, without Databases or environment settings other than HTTPS origins."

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
		Databases []json.RawMessage
		Inputs    []setupInput
		Apps      []struct {
			Name, DisplayName, Node, Image string
			HTTPPort                       int `json:"httpPort"`
			Volumes                        []struct{ Name, MountPath string }
			Domains                        []setupDomainDeclaration
			Settings                       []setupOriginSetting
			Readiness                      struct{ Path string }
		}
	}
	if err := json.Unmarshal(raw, &d); err != nil || len(d.Apps) == 0 || len(d.Databases) != 0 {
		return setupDeclaration{}, unsupportedSetup
	}
	out := setupDeclaration{name: d.Name, apps: make([]setupAppDeclaration, 0, len(d.Apps)), inputs: make(map[string]setupInput, len(d.Inputs))}
	used := map[string]bool{d.Project: true}
	for _, a := range d.Apps {
		for _, setting := range a.Settings {
			if setting.Source != "domain-https-origin" {
				return setupDeclaration{}, unsupportedSetup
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
			domains: a.Domains, origins: a.Settings,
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
	for _, input := range d.Inputs {
		if !used[input.Name] {
			return setupDeclaration{}, unsupportedSetup
		}
		if input.Name != d.Project {
			out.inputs[input.Name] = input
		}
	}
	return out, ""
}

type setupDeclaration struct {
	name   string
	apps   []setupAppDeclaration
	inputs map[string]setupInput
}

type setupAppDeclaration struct {
	app               domain.App
	volumes           []domain.Volume
	node, displayName string
	domains           []setupDomainDeclaration
	origins           []setupOriginSetting
}

type setupInput struct {
	Name, Type string
	Default    json.RawMessage
}

func (d setupDeclaration) validateInputs(name string, names, inputs map[string]string) error {
	for input := range inputs {
		if _, ok := d.inputs[input]; !ok {
			return domain.InvalidField("inputs", "Use only the inputs from this Template review.")
		}
	}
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
			return domain.InvalidField("names", "Provide names only for Apps without a declared name input.")
		}
	}
	return nil
}

func (d setupDeclaration) resolveApp(a setupAppDeclaration, project, name string, inputs map[string]string) (domain.App, error) {
	app := a.app
	app.ProjectID, app.NodeID = project, inputs[a.node]
	if app.NodeID == "" {
		return domain.App{}, domain.InvalidField("node_id", "Choose an App Node.")
	}
	if a.displayName != "" {
		if name != "" {
			return domain.App{}, domain.InvalidField("name", "Set the App name using its declared Template input.")
		}
		name = inputs[a.displayName]
		if def := d.inputs[a.displayName].Default; name == "" && def != nil {
			if err := json.Unmarshal(def, &name); err != nil {
				return domain.App{}, fmt.Errorf("read App name default: %w", err)
			}
		}
		if strings.TrimSpace(name) == "" {
			return domain.App{}, domain.InvalidField("name", "Enter an App name.")
		}
	}
	if name != "" {
		app.Name = strings.TrimSpace(name)
	}
	return app, nil
}

func (d setupDeclaration) appField(a setupAppDeclaration, field string) string {
	if len(d.apps) == 1 {
		return field
	}
	switch field {
	case "name":
		if a.displayName != "" {
			return "inputs." + a.displayName
		}
		return "names." + a.app.Name
	case "node_id":
		return "inputs." + a.node
	}
	return field
}
