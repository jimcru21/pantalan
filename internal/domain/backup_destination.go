package domain

import (
	"net/url"
	"strings"
)

type BackupProvider string

const (
	BackupProviderUpCloud BackupProvider = "upcloud"
	BackupProviderHetzner BackupProvider = "hetzner"
	BackupProviderCustom  BackupProvider = "custom"
)

// BackupDestination is the Admin's S3-compatible destination for new Backups.
type BackupDestination struct {
	Provider BackupProvider `json:"provider"`
	Endpoint string         `json:"endpoint"`
	Bucket   string         `json:"bucket"`
	Region   string         `json:"region"`
}

// BackupDestinationConfig is stored with integration credentials, never sent to the Dashboard.
type BackupDestinationConfig struct {
	Destination BackupDestination
	AccessKey   string `json:"-"`
	SecretKey   string `json:"-"`
}

// BackupEndpoint validates and normalizes an S3 HTTPS origin.
func BackupEndpoint(endpoint string) (string, error) {
	endpoint = strings.TrimSpace(endpoint)
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(endpoint, "?#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return "", InvalidField("endpoint", "Enter the HTTPS endpoint without a bucket, credentials, query, or fragment.")
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}
