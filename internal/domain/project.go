package domain

import (
	"strings"
	"time"
)

// Project groups Apps that belong together. Its name is unique without
// regard to case.
type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Validate checks user-supplied fields, returning a *FieldError.
func (p Project) Validate() error {
	if strings.TrimSpace(p.Name) == "" {
		return InvalidField("name", "name is required")
	}
	return nil
}
