package service

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/pantalan/pantalan/internal/domain"
)

// RestoreS3 restores an exact S3 object without creating a source Backup record.
func (s *DatabaseService) RestoreS3(ctx context.Context, id string, object domain.BackupObject, creds VolumeRestoreCredentials) (domain.Database, error) {
	endpoint, err := domain.BackupEndpoint(object.Endpoint)
	if err != nil {
		return domain.Database{}, err
	}
	object.Endpoint = endpoint
	if !backupBucketName.MatchString(object.Bucket) || !backupRegionName.MatchString(object.Region) {
		return domain.Database{}, domain.InvalidField("object", "Supply the exact S3 bucket and signing region.")
	}
	if object.Key == "" || len(object.Key) > 1024 || !utf8.ValidString(object.Key) || strings.ContainsRune(object.Key, 0) {
		return domain.Database{}, domain.InvalidField("key", "Supply the exact S3 object key.")
	}
	if strings.TrimSpace(creds.AccessKey) == "" || strings.TrimSpace(creds.SecretKey) == "" {
		return domain.Database{}, domain.InvalidField("read_credentials", "Supply both S3 read keys.")
	}
	if s.deps.BackupDownload == nil {
		return domain.Database{}, domain.ConflictingField("object", "Database S3 Restore is unavailable.")
	}

	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	db, err := s.databaseWithBackups(ctx, id)
	if err != nil {
		return domain.Database{}, err
	}
	if db.State != domain.DatabaseRunning {
		return domain.Database{}, errRestoreNotUp
	}
	rt, done, err := s.restoreTurn(ctx, db)
	if err != nil {
		return domain.Database{}, err
	}
	const cutOff = "Pantalan stopped while preparing the S3 restore. The restore did not replace any data."
	if err := s.deps.Databases.SetDatabaseRestoreError(ctx, id, cutOff); err != nil {
		done()
		return domain.Database{}, err
	}
	return s.launchRestore(db, done, func(ctx context.Context) string {
		f, reason := s.stageS3Backup(ctx, object, creds)
		creds = VolumeRestoreCredentials{}
		if reason != "" {
			return reason
		}
		defer f.Close()
		if reason := validateS3DatabaseDump(ctx, rt, db, f); reason != "" {
			return reason
		}
		before, destination, err := s.recordBackup(ctx, id, domain.BackupBeforeRestore)
		if err != nil {
			return `The restore didn't start: Pantalan couldn't create its "Before restore" Backup.`
		}
		if reason := s.protectRestore(ctx, rt, db, before, destination, true); reason != "" {
			return reason
		}
		if err := s.recordRestoreCutoff(ctx, db, before); err != nil {
			return "Pantalan couldn't record the start of the restore. The restore did not replace any data."
		}
		return s.load(ctx, rt, db, "", f, before)
	}), nil
}

func (s *DatabaseService) stageS3Backup(ctx context.Context, object domain.BackupObject, creds VolumeRestoreCredentials) (*os.File, string) {
	const stageFailed = "Pantalan couldn't stage the S3 Backup. Check local storage on Pantalan's Node."
	if err := os.MkdirAll(s.deps.BackupDir, 0o750); err != nil {
		return nil, stageFailed
	}
	f, err := os.CreateTemp(s.deps.BackupDir, ".database-restore-")
	if err != nil {
		return nil, stageFailed
	}
	// Unlink before writing any data so a restart also removes the staged dump.
	if err := os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, stageFailed
	}
	if err := s.deps.BackupDownload(ctx, object, creds, f); err != nil {
		f.Close()
		switch {
		case ctx.Err() != nil:
			return nil, "Downloading the S3 Backup timed out. Check the connection to the S3 endpoint and retry."
		case errors.Is(err, ErrBackupObjectNotFound):
			return nil, "The S3 Backup object was not found. Check the bucket, key, and any version ID."
		case errors.Is(err, ErrBackupObjectDenied):
			return nil, "Access to the S3 Backup was denied. Check the read credentials and object permissions."
		case errors.Is(err, ErrBackupObjectIncomplete):
			return nil, "Pantalan couldn't download the complete S3 Backup. Check the object version and connection and retry."
		case errors.Is(err, ErrBackupDownloadSpace):
			return nil, "Not enough space on Pantalan's Node to download the S3 Backup."
		default:
			return nil, "Could not read the S3 Backup. Check the endpoint, signing region, bucket, key, and read credentials."
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, stageFailed
	}
	return f, ""
}
