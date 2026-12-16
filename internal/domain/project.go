package domain

import (
	"fmt"
	"strings"
	"time"
)

// Project groups Apps that belong together. Its name is unique without
// regard to case.
type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	// NodeID is the App Node its Apps run on, set when it is created and
	// never changed.
	NodeID string `json:"node_id"`
	// UploadLimitMB is its Upload limit: the largest file, in MB, the
	// Admin can upload to its phpMyAdmin.
	UploadLimitMB int `json:"upload_limit_mb"`
}

// The Upload limit a Project starts with, and the range the Admin may
// set it in, in MB.
const (
	DefaultUploadLimitMB = 512
	MinUploadLimitMB     = 2
	MaxUploadLimitMB     = 10240
)

// Validate checks user-supplied fields, returning a *FieldError.
func (p Project) Validate() error {
	if strings.TrimSpace(p.Name) == "" {
		return InvalidField("name", "name is required")
	}
	if p.UploadLimitMB < MinUploadLimitMB || p.UploadLimitMB > MaxUploadLimitMB {
		return InvalidField("upload_limit_mb", fmt.Sprintf("the Upload limit must be from %d to %d MB", MinUploadLimitMB, MaxUploadLimitMB))
	}
	return nil
}
