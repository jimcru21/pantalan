package service

import (
	"context"
	"errors"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

type BackupUploader func(ctx context.Context, endpoint, region, bucket, key, accessKey, secretKey string, file *os.File) error

type BackupDestinations interface {
	BackupDestination(context.Context) (domain.BackupDestinationConfig, error)
	SaveBackupDestination(context.Context, domain.BackupDestinationConfig) error
	DeleteBackupDestination(context.Context) error
}

func (s *DatabaseService) backupDestination(ctx context.Context) (domain.BackupDestinationConfig, error) {
	c, err := s.deps.BackupDestinations.BackupDestination(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.BackupDestinationConfig{}, nil
	}
	if err != nil {
		return domain.BackupDestinationConfig{}, errors.New("couldn't read the Backup destination")
	}
	return c, nil
}

func (s *DatabaseService) BackupDestination(ctx context.Context) (*domain.BackupDestination, error) {
	c, err := s.backupDestination(ctx)
	if err != nil || c.Destination.Bucket == "" {
		return nil, err
	}
	return &c.Destination, nil
}

var backupBucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
var backupRegionName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,62}$`)

func (s *DatabaseService) SaveBackupDestination(ctx context.Context, c domain.BackupDestinationConfig) (*domain.BackupDestination, error) {
	d := &c.Destination
	switch d.Provider {
	case "upcloud", "hetzner", "custom":
	default:
		return nil, domain.InvalidField("provider", "Choose an S3-compatible provider.")
	}
	endpoint := strings.TrimSpace(d.Endpoint)
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(endpoint, "?#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return nil, domain.InvalidField("endpoint", "Enter the HTTPS endpoint without a bucket, credentials, query, or fragment.")
	}
	d.Endpoint = strings.TrimSuffix(u.String(), "/")
	d.Bucket = strings.TrimSpace(d.Bucket)
	if !backupBucketName.MatchString(d.Bucket) {
		return nil, domain.InvalidField("bucket", "Enter a bucket name with 3 to 63 lowercase letters, digits, dots, or hyphens.")
	}
	d.Region = strings.TrimSpace(d.Region)
	if !backupRegionName.MatchString(d.Region) {
		return nil, domain.InvalidField("region", "Enter the S3 signing region.")
	}
	c.AccessKey, c.SecretKey = strings.TrimSpace(c.AccessKey), strings.TrimSpace(c.SecretKey)
	if c.AccessKey == "" {
		return nil, domain.InvalidField("access_key", "Enter the access key.")
	}
	if c.SecretKey == "" {
		return nil, domain.InvalidField("secret_key", "Enter the secret key.")
	}
	if err := s.deps.BackupDestinations.SaveBackupDestination(ctx, c); err != nil {
		return nil, errors.New("couldn't save the Backup destination")
	}
	return d, nil
}

func (s *DatabaseService) DeleteBackupDestination(ctx context.Context) error {
	if err := s.deps.BackupDestinations.DeleteBackupDestination(ctx); err != nil {
		return errors.New("couldn't remove the Backup destination")
	}
	return nil
}
