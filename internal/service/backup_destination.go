package service

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/pantalan/pantalan/internal/domain"
)

type BackupUploader func(ctx context.Context, config domain.BackupDestinationConfig, key string, file *os.File) error

type VersionedBackupUploader func(ctx context.Context, config domain.BackupDestinationConfig, key string, file *os.File) (versionID string, err error)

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

var (
	backupBucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	backupRegionName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,62}$`)
)

func normalizeBackupObject(object domain.BackupObject) (domain.BackupObject, error) {
	endpoint, err := domain.BackupEndpoint(object.Endpoint)
	if err != nil {
		return domain.BackupObject{}, err
	}
	object.Endpoint = endpoint
	if !backupBucketName.MatchString(object.Bucket) || !backupRegionName.MatchString(object.Region) {
		return domain.BackupObject{}, domain.InvalidField("object", "Supply the exact S3 bucket and signing region.")
	}
	if object.Key == "" || len(object.Key) > 1024 || !utf8.ValidString(object.Key) || strings.ContainsRune(object.Key, 0) {
		return domain.BackupObject{}, domain.InvalidField("key", "Supply the exact S3 object key.")
	}
	return object, nil
}

func (c BackupReadCredentials) validate() error {
	if strings.TrimSpace(c.AccessKey) == "" || strings.TrimSpace(c.SecretKey) == "" {
		return domain.InvalidField("read_credentials", "Supply both S3 read keys.")
	}
	return nil
}

func (s *DatabaseService) SaveBackupDestination(ctx context.Context, c domain.BackupDestinationConfig) (*domain.BackupDestination, error) {
	d := &c.Destination
	switch d.Provider {
	case domain.BackupProviderUpCloud, domain.BackupProviderHetzner, domain.BackupProviderCustom:
	default:
		return nil, domain.InvalidField("provider", "Choose an S3-compatible provider.")
	}
	endpoint, err := domain.BackupEndpoint(d.Endpoint)
	if err != nil {
		return nil, err
	}
	d.Endpoint = endpoint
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
