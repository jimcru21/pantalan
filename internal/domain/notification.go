package domain

import "time"

// NotificationKind is what failed, for a Notification.
type NotificationKind string

const (
	// NotificationDeploymentFailed is a Deployment that ended failed; its
	// subject is the App.
	NotificationDeploymentFailed NotificationKind = "deployment_failed"
)

// NotificationSubject is what a Notification is about, as it was named
// when the Notification was recorded: the thing may since be renamed or
// deleted.
type NotificationSubject struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
}

// Notification is a short message Pantalan keeps for the Admin when
// something fails while nobody is watching (see GLOSSARY.md).
type Notification struct {
	ID        string              `json:"id"`
	Kind      NotificationKind    `json:"kind"`
	Subject   NotificationSubject `json:"subject"`
	Message   string              `json:"message"`
	CreatedAt time.Time           `json:"created_at"`
	// Seen is true once the Admin has opened the Notifications page
	// since it was recorded.
	Seen bool `json:"seen"`
}
