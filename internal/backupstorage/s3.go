// Package backupstorage uploads validated, staged Database Backups to S3.
package backupstorage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// Upload streams a staged Backup to the configured HTTPS S3 origin. The caller
// owns the file and must keep it unchanged until Upload returns.
func Upload(ctx context.Context, endpoint, region, bucket, key, accessKey, secretKey string, file *os.File) error {
	return uploadTo(ctx, nil, endpoint, region, bucket, key, accessKey, secretKey, file)
}

func uploadTo(ctx context.Context, transport http.RoundTripper, endpoint, region, bucket, key, accessKey, secretKey string, file *os.File) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return errors.New("S3 endpoint must be an HTTPS origin")
	}
	info, err := file.Stat()
	if err != nil {
		return errors.New("could not read staged Backup size")
	}
	client := s3.New(s3.Options{
		BaseEndpoint:               aws.String(endpoint),
		Region:                     region,
		Credentials:                credentials.NewStaticCredentialsProvider(accessKey, secretKey, ""),
		UsePathStyle:               true,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		HTTPClient: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	})

	size := info.Size()
	b, k := aws.String(bucket), aws.String(key)
	const minPartSize = 8 << 20
	const maxParts = 10_000
	if size <= minPartSize {
		result, err := client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: b, Key: k, Body: io.NewSectionReader(file, 0, size), ContentLength: &size,
		})
		if err != nil || aws.ToString(result.ETag) == "" {
			return uploadError(ctx, "S3 did not confirm the Backup upload")
		}
		return nil
	}

	// Seekable sections are streamed one at a time; even larger parts need no part-sized buffers.
	partSize := max(minPartSize, (size-1)/maxParts+1)
	if partSize > 5<<30 {
		return errors.New("staged Backup exceeds the S3 multipart upload limit")
	}
	init, err := client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: b, Key: k}, func(o *s3.Options) {
		// If the response is lost, retrying would create another upload whose predecessor cannot be aborted.
		o.Retryer = aws.NopRetryer{}
	})
	if err != nil || aws.ToString(init.UploadId) == "" {
		return uploadError(ctx, "S3 did not confirm the start of the multipart upload")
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
			return uploadError(ctx, "S3 did not confirm a Backup upload part")
		}
		parts = append(parts, types.CompletedPart{PartNumber: &num, ETag: part.ETag})
		offset += length
	}
	result, err := client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: b, Key: k, UploadId: init.UploadId,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	if err != nil || aws.ToString(result.ETag) == "" {
		return uploadError(ctx, "S3 did not confirm completion of the multipart upload")
	}
	complete = true
	return nil
}

func uploadError(ctx context.Context, message string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// SDK errors can include arbitrary provider response text. Never expose them to callers.
	return errors.New(message)
}
