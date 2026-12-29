package domain

import "time"

// NotificationKind is what failed, for a Notification.
type NotificationKind string

const (
	// NotificationDeploymentFailed is a Deployment that ended failed; its
	// subject is the App.
	NotificationDeploymentFailed NotificationKind = "deployment_failed"
	// NotificationBackupFailed is a scheduled Backup that ended failed or
	// couldn't start; its subject is the Database.
	NotificationBackupFailed NotificationKind = "backup_failed"
	// NotificationInstallationBackupFailed is a failed or missed scheduled Installation Backup.
	NotificationInstallationBackupFailed NotificationKind = "installation_backup_failed"
	// Scheduled App Volume protection needs the Admin's attention.
	NotificationVolumeBackupFailed NotificationKind = "volume_backup_failed"
	NotificationVolumeBackupStale  NotificationKind = "volume_backup_stale"
	// NotificationOutOfMemory is a Database or an App Docker killed for
	// running out of memory; its subject is the Database, or the App with
	// AppID set.
	NotificationOutOfMemory NotificationKind = "out_of_memory"
	// NotificationCrashed is a Crash of a Database or an App other than an
	// out-of-memory kill; its subject is the Database, or the App with
	// AppID set.
	NotificationCrashed NotificationKind = "crashed"
	// NotificationCertificateFailed is a Domain's Certificate that can't be
	// obtained, or is near expiry unrenewed; its subject is the Domain.
	NotificationCertificateFailed NotificationKind = "certificate_failed"
	// NotificationDNSRecordFailed is a Domain's DNS record that Pantalan
	// can't keep pointing at its Public IP, or can't delete once the
	// Domain is removed; its subject is the Domain, with AppID set unless
	// it is removed.
	NotificationDNSRecordFailed NotificationKind = "dns_record_failed"
	// NotificationDashboardCertificateFailed is the Dashboard certificate
	// that can't be renewed.
	NotificationDashboardCertificateFailed NotificationKind = "dashboard_certificate_failed"
	// NotificationNodeStatusWorse is the Node's status level getting
	// worse; it is the one kind with no hourly limit.
	NotificationNodeStatusWorse NotificationKind = "node_status_worse"
	// NotificationNodeSetupFailed is an added Node's first setup that
	// failed, or was cut off by a stop, so the Node is gone; its subject
	// is that Node, whose setup log is still kept.
	NotificationNodeSetupFailed NotificationKind = "node_setup_failed"
	// NotificationUpgradeFailed is an automatic Upgrade that failed, read
	// from the root runner's result; an Upgrade the Admin started makes
	// none.
	NotificationUpgradeFailed NotificationKind = "upgrade_failed"
	// NotificationUpgradeDeferred is an unmet prerequisite for an automatic Upgrade.
	NotificationUpgradeDeferred NotificationKind = "upgrade_deferred"
	// NotificationImageCleanupFailed is a scheduled Local image cleanup failure on a reachable Node.
	NotificationImageCleanupFailed NotificationKind = "image_cleanup_failed"
)

// NotificationSubject is what a Notification is about, as it was named
// when the Notification was recorded: the thing may since be renamed or
// deleted.
type NotificationSubject struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	// AppID is the App of a Domain, the subject of a failed Certificate,
	// or the App itself, the subject of an out-of-memory kill or a Crash;
	// missing for any other subject.
	AppID string `json:"app_id,omitempty"`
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
