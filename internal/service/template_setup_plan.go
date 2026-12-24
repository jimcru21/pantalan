package service

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

const unsupportedSetup = "This version can set up one Image App with one Volume, without Domains, Databases, readiness checks or environment settings."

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
			Volumes                        []struct{ MountPath string }
			Domains, Settings              []json.RawMessage
			Readiness                      json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &d); err != nil || len(d.Apps) != 1 || len(d.Databases) != 0 {
		return setupDeclaration{}, unsupportedSetup
	}
	a := d.Apps[0]
	if len(a.Volumes) != 1 || len(a.Domains) != 0 || len(a.Settings) != 0 || a.Readiness != nil {
		return setupDeclaration{}, unsupportedSetup
	}
	for _, input := range d.Inputs {
		if input.Name != d.Project && input.Name != a.Node && input.Name != a.DisplayName {
			return setupDeclaration{}, unsupportedSetup
		}
	}
	app := domain.App{Name: a.Name, Image: a.Image, BuildType: domain.BuildImage, Port: a.HTTPPort}
	volume := domain.Volume{Path: a.Volumes[0].MountPath}
	if err := domain.CheckVolume(nil, volume); err != nil {
		return setupDeclaration{}, "This Template declares a Volume path Pantalan cannot use."
	}
	if err := domain.ValidateRef(app.Image); err != nil {
		return setupDeclaration{}, "This Template declares an Image reference Pantalan cannot deploy."
	}
	return setupDeclaration{name: d.Name, app: app, volume: volume, node: a.Node, displayName: a.DisplayName, inputs: d.Inputs}, ""
}

type setupDeclaration struct {
	name              string
	app               domain.App
	volume            domain.Volume
	node, displayName string
	inputs            []setupInput
}

type setupInput struct {
	Name    string
	Default json.RawMessage
}

func (d setupDeclaration) resolve(project, name string, inputs map[string]string) (domain.App, error) {
	for input := range inputs {
		if input != d.node && (d.displayName == "" || input != d.displayName) {
			return domain.App{}, domain.InvalidField("inputs", "Use only the inputs from this Template review.")
		}
	}
	app := d.app
	app.ProjectID, app.NodeID = project, inputs[d.node]
	if app.NodeID == "" {
		return domain.App{}, domain.InvalidField("node_id", "Choose an App Node.")
	}
	if d.displayName != "" {
		if name != "" {
			return domain.App{}, domain.InvalidField("name", "Set the App name using its declared Template input.")
		}
		name = inputs[d.displayName]
		if name == "" {
			for _, input := range d.inputs {
				if input.Name == d.displayName && input.Default != nil {
					if err := json.Unmarshal(input.Default, &name); err != nil {
						return domain.App{}, fmt.Errorf("read App name default: %w", err)
					}
				}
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
