// Package backupstorage transfers Backups to and from S3.
package backupstorage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/pantalan/pantalan/internal/domain"
)

// Upload streams a staged Backup to the configured HTTPS S3 origin. The caller
// owns the file and must keep it unchanged until Upload returns.
func Upload(ctx context.Context, config domain.BackupDestinationConfig, key string, file *os.File) error {
	_, err := uploadTo(ctx, nil, config, key, file, false)
	return err
}

// UploadVersion returns the version in the successful S3 receipt, if addressable.
func UploadVersion(ctx context.Context, config domain.BackupDestinationConfig, key string, file *os.File) (string, error) {
	return uploadTo(ctx, nil, config, key, file, true)
}

func uploadTo(ctx context.Context, transport http.RoundTripper, config domain.BackupDestinationConfig, key string, file *os.File, wantVersion bool) (string, error) {
	d := config.Destination
	endpoint, err := domain.BackupEndpoint(d.Endpoint)
	if err != nil {
		return "", err
	}
	info, err := file.Stat()
	if err != nil {
		return "", errors.New("could not read staged Backup size")
	}
	client := newS3Client(transport, endpoint, d.Region, config.AccessKey, config.SecretKey, "")

	size := info.Size()
	b, k := aws.String(d.Bucket), aws.String(key)
	const minPartSize = 8 << 20
	const maxParts = 10_000
	if size <= minPartSize {
		result, err := client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: b, Key: k, Body: io.NewSectionReader(file, 0, size), ContentLength: &size,
		})
		if err != nil || aws.ToString(result.ETag) == "" {
			return "", s3Error(ctx, "S3 did not confirm the Backup upload")
		}
		return uploadVersion(ctx, client, b, result.VersionId, wantVersion), nil
	}

	// Seekable sections are streamed one at a time; even larger parts need no part-sized buffers.
	partSize := max(minPartSize, (size-1)/maxParts+1)
	if partSize > 5<<30 {
		return "", errors.New("staged Backup exceeds the S3 multipart upload limit")
	}
	init, err := client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: b, Key: k}, func(o *s3.Options) {
		// If the response is lost, retrying would create another upload whose predecessor cannot be aborted.
		o.Retryer = aws.NopRetryer{}
	})
	if err != nil || aws.ToString(init.UploadId) == "" {
		return "", s3Error(ctx, "S3 did not confirm the start of the multipart upload")
	}
	complete := false
	defer func() {
		if !complete {
			abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_, _ = client.AbortMultipartUpload(abortCtx, &s3.AbortMultipartUploadInput{Bucket: b, Key: k, UploadId: init.UploadId})
		}
	}()

	parts := make([]types.CompletedPart, 0, (size-1)/partSize+1)
	for offset := int64(0); offset < size; {
		length := min(partSize, size-offset)
		num := int32(len(parts) + 1)
		part, err := client.UploadPart(ctx, &s3.UploadPartInput{
			Bucket: b, Key: k, UploadId: init.UploadId, PartNumber: &num,
			Body: io.NewSectionReader(file, offset, length), ContentLength: &length,
		})
		if err != nil || aws.ToString(part.ETag) == "" {
			return "", s3Error(ctx, "S3 did not confirm a Backup upload part")
		}
		parts = append(parts, types.CompletedPart{PartNumber: &num, ETag: part.ETag})
		offset += length
	}
	result, err := client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: b, Key: k, UploadId: init.UploadId,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	if err != nil || aws.ToString(result.ETag) == "" {
		return "", s3Error(ctx, "S3 did not confirm completion of the multipart upload")
	}
	complete = true
	return uploadVersion(ctx, client, b, result.VersionId, wantVersion), nil
}

func uploadVersion(ctx context.Context, client *s3.Client, bucket, receipt *string, wanted bool) string {
	version := aws.ToString(receipt)
	if !wanted || version == "" {
		return ""
	}
	// Some unversioned stores (including Garage) send an internal write ID
	// that GetObject cannot select. Only discard it if the store confirms
	// versioning was never enabled; write-only credentials need not read it.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	state, err := client.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: bucket}, func(o *s3.Options) {
		o.Retryer = aws.NopRetryer{}
	})
	if err == nil && state.Status == "" {
		return ""
	}
	return version
}

func newS3Client(transport http.RoundTripper, endpoint, region, access, secret, session string) *s3.Client {
	return s3.New(s3.Options{
		BaseEndpoint:               aws.String(endpoint),
		Region:                     region,
		Credentials:                credentials.NewStaticCredentialsProvider(access, secret, session),
		UsePathStyle:               true,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		HTTPClient: &s3HTTPClient{origin: endpoint, Client: http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}},
	})
}

type s3HTTPClient struct {
	http.Client
	origin string
}

func (c *s3HTTPClient) Do(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme+"://"+req.URL.Host != c.origin || req.URL.User != nil {
		return nil, errors.New("S3 request left its configured HTTPS origin")
	}
	if req.Method == http.MethodGet {
		// Copy the object byte for byte, without net/http's automatic decompression.
		req.Header.Set("Accept-Encoding", "identity")
	}
	res, err := c.Client.Do(req)
	// S3 confirms uploads and full downloads with 200. Other successful
	// responses (such as 202 or 206) don't prove the operation succeeded.
	// DELETE is only multipart abort.
	if err == nil && req.Method != http.MethodDelete && res.StatusCode > http.StatusOK && res.StatusCode < http.StatusMultipleChoices {
		res.Body.Close()
		return nil, errors.New("unexpected S3 response status")
	}
	return res, err
}

func s3Error(ctx context.Context, message string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// SDK errors can include arbitrary provider response text. Never expose them to callers.
	return errors.New(message)
}
