package domain

// BackupObject identifies one exact S3 object, independently of Backup history.
// VersionID is optional when the destination does not record an object version.
type BackupObject struct {
	Endpoint  string `json:"endpoint"`
	Bucket    string `json:"bucket"`
	Region    string `json:"region"`
	Key       string `json:"key"`
	VersionID string `json:"version_id,omitempty"`
}
