package domain

import (
	"encoding/json"
	"fmt"
)

// TemplateDefinition returns the full v1 declaration for slug from this accepted
// snapshot. Confirmation must compare the snapshot identity and revision before use.
func (s CatalogSnapshot) TemplateDefinition(slug string) (json.RawMessage, error) {
	var catalog struct {
		Templates []struct{ Definition json.RawMessage }
	}
	if err := json.Unmarshal(s.Bytes, &catalog); err != nil {
		return nil, fmt.Errorf("read accepted Catalog: %w", err)
	}
	for _, entry := range catalog.Templates {
		var template struct{ Slug string }
		if err := json.Unmarshal(entry.Definition, &template); err != nil {
			return nil, fmt.Errorf("read accepted Template: %w", err)
		}
		if template.Slug == slug {
			return entry.Definition, nil
		}
	}
	return nil, ErrNotFound
}
