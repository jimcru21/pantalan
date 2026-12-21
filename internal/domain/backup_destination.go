package domain

// BackupDestination is the Admin's S3-compatible destination for new Backups.
type BackupDestination struct {
	Provider string `json:"provider"`
	Endpoint string `json:"endpoint"`
	Bucket   string `json:"bucket"`
	Region   string `json:"region"`
}

// BackupDestinationConfig is stored with integration credentials, never sent to the Dashboard.
type BackupDestinationConfig struct {
	Destination BackupDestination
	AccessKey   string `json:"-"`
	SecretKey   string `json:"-"`
}
