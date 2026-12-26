package backupstorage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"syscall"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Download streams one complete object using only the supplied credentials. The
// caller is responsible for allowing saved credentials on these coordinates.
func Download(ctx context.Context, object domain.BackupObject, creds service.VolumeRestoreCredentials, out io.Writer) error {
	return downloadFrom(ctx, nil, object, creds, out)
}

func downloadFrom(ctx context.Context, transport http.RoundTripper, object domain.BackupObject, creds service.VolumeRestoreCredentials, out io.Writer) error {
	endpoint, err := domain.BackupEndpoint(object.Endpoint)
	if err != nil {
		return err
	}
	client := newS3Client(transport, endpoint, object.Region, creds.AccessKey, creds.SecretKey, creds.SessionToken)
	in := s3.GetObjectInput{Bucket: &object.Bucket, Key: &object.Key}
	if object.VersionID != "" {
		in.VersionId = &object.VersionID
	}
	result, err := client.GetObject(ctx, &in)
	if err != nil {
		var response interface{ HTTPStatusCode() int }
		if ctx.Err() == nil && errors.As(err, &response) {
			switch response.HTTPStatusCode() {
			case http.StatusNotFound:
				return fmt.Errorf("%w: %w", service.ErrBackupObjectNotFound,
					domain.InvalidField("object", "S3 could not find the object. Check the bucket, key, and version."))
			case http.StatusForbidden, http.StatusUnauthorized:
				return fmt.Errorf("%w: %w", service.ErrBackupObjectDenied,
					domain.InvalidField("read_credentials", "S3 denied read access. Check the signing region and object read credentials."))
			}
		}
		return s3Error(ctx, "could not read the exact S3 object; check the coordinates and use one-operation read credentials if needed")
	}
	defer result.Body.Close()
	if object.VersionID != "" && aws.ToString(result.VersionId) != object.VersionID {
		return fmt.Errorf("%w: %w", service.ErrBackupObjectIncomplete,
			domain.InvalidField("object", "S3 did not confirm the requested object version."))
	}
	n, err := io.Copy(out, result.Body)
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return fmt.Errorf("%w: %w", service.ErrBackupDownloadSpace,
			domain.ConflictingField("storage", "Not enough space on Pantalan's Node to download the Backup."))
	}
	if err != nil || (result.ContentLength != nil && n != *result.ContentLength) {
		return fmt.Errorf("%w: %w", service.ErrBackupObjectIncomplete, s3Error(ctx, "could not download the complete S3 object"))
	}
	return nil
}
