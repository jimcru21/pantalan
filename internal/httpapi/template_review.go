package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// TemplateReview is a read-only projection of an accepted Template in an existing Project.
type TemplateReview struct {
	Identity     domain.TemplateReviewIdentity `json:"identity"`
	Project      domain.Project                `json:"project"`
	Declaration  TemplateReviewDeclaration     `json:"declaration"`
	AppNodes     []TemplateReviewNode          `json:"app_nodes"`
	SetupBlocker string                        `json:"setup_blocker,omitempty"`
}

type TemplateReviewDeclaration struct {
	Name      string                   `json:"name"`
	Inputs    []TemplateReviewInput    `json:"inputs"`
	Apps      []TemplateReviewApp      `json:"apps"`
	Databases []TemplateReviewDatabase `json:"databases,omitempty"`
}

type TemplateReviewInput struct {
	Name         string          `json:"name"`
	Type         string          `json:"type"`
	Required     bool            `json:"required"`
	Group        string          `json:"group,omitempty"`
	RequiredWith string          `json:"requiredWith,omitempty"`
	Default      json.RawMessage `json:"default,omitempty"`
	Choices      []string        `json:"choices,omitempty"`
}

type TemplateReviewApp struct {
	Name        string                 `json:"name"`
	DisplayName string                 `json:"displayName,omitempty"`
	Node        string                 `json:"node"`
	Image       string                 `json:"image"`
	Volumes     []TemplateReviewVolume `json:"volumes,omitempty"`
	Domains     []TemplateReviewDomain `json:"domains,omitempty"`
}

type TemplateReviewVolume struct {
	Name      string `json:"name"`
	MountPath string `json:"mountPath"`
}

type TemplateReviewDomain struct {
	Name     string `json:"name"`
	Scheme   string `json:"scheme"`
	Hostname string `json:"hostname"`
}

type TemplateReviewDatabase struct {
	Name         string `json:"name"`
	Node         string `json:"node"`
	Engine       string `json:"engine"`
	Version      string `json:"version"`
	Username     string `json:"username,omitempty"`
	DatabaseName string `json:"databaseName,omitempty"`
	Persistence  *bool  `json:"persistence,omitempty"`
}

type TemplateReviewNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type InternalNamePreviewRequest struct {
	Name string `json:"name"`
}

type InternalNamePreview struct {
	InternalName string `json:"internal_name"`
}

func (h *handler) previewInternalName(w http.ResponseWriter, r *http.Request) {
	var req InternalNamePreviewRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, domain.InvalidField(domain.TemplateFieldName, "Enter a name to preview."))
		return
	}
	h.writeJSON(w, http.StatusOK, InternalNamePreview{InternalName: domain.InternalName(req.Name)})
}

func (h *handler) reviewTemplate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	project, err := h.deps.Projects.Get(ctx, r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	snapshot, err := h.deps.Catalog.Read(ctx)
	if err != nil {
		h.writeError(w, err)
		return
	}
	slug := r.PathValue("slug")
	raw, err := snapshot.TemplateDefinition(slug)
	if err != nil {
		h.writeError(w, err)
		return
	}
	var template struct {
		TemplateReviewDeclaration
		Revision int64 `json:"revision"`
	}
	if err := json.Unmarshal(raw, &template); err != nil {
		h.writeError(w, fmt.Errorf("read accepted Template: %w", err))
		return
	}
	nodes, err := h.deps.Nodes.List(ctx)
	if err != nil {
		h.writeError(w, err)
		return
	}
	eligible := []TemplateReviewNode{}
	for _, node := range nodes {
		if h.deps.Nodes.CanPlaceApp(node) {
			eligible = append(eligible, TemplateReviewNode{ID: node.ID, Name: node.Name})
		}
	}
	h.writeJSON(w, http.StatusOK, TemplateReview{
		Identity: domain.TemplateReviewIdentity{Repository: snapshot.Repository, Tag: snapshot.Tag, SHA256: snapshot.SHA256, Slug: slug, Revision: template.Revision},
		Project:  project, Declaration: template.TemplateReviewDeclaration, AppNodes: eligible,
		SetupBlocker: service.TemplateSetupOffer(raw),
	})
}
