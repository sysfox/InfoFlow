package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/google/uuid"
)

const (
	defaultS3OpTimeout   = 30 * time.Second
	maxInMemorySpoolSize = 8 << 20 // 8 MiB
	deleteBatchSize      = 1000
)

// S3Config configures an S3-compatible object store (including Tencent Cloud COS).
type S3Config struct {
	Provider             string
	Endpoint             string
	Region               string
	Bucket               string
	ForcePathStyle       bool
	AccessKeyID          string
	SecretAccessKey      string
	AllowPrivateEndpoint bool
	OpTimeout            time.Duration
	HTTPClient           *http.Client
}

// S3Store implements ObjectDriver against Tencent Cloud COS or any S3-compatible endpoint.
type S3Store struct {
	bucket    string
	region    string
	endpoint  string
	opTimeout time.Duration
	client    *s3.Client
	presigner *s3.PresignClient
}

// NewS3Store constructs an S3Store configured for COS/S3 compatibility:
//   - Disables AWS SDK v2 automatic CRC32 request/response checksum calculation/validation.
//   - Pins resolved IPs and disables redirects (SSRF protection) unless AllowPrivateEndpoint is true.
func NewS3Store(cfg S3Config) (*S3Store, error) {
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		return nil, invalidSettingsError("bucket is required")
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		return nil, invalidSettingsError("region is required")
	}
	ak := strings.TrimSpace(cfg.AccessKeyID)
	sk := strings.TrimSpace(cfg.SecretAccessKey)
	if ak == "" || sk == "" {
		return nil, invalidSettingsError("access_key_id and secret_access_key are required")
	}

	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint != "" {
		normalized, err := ValidateEndpoint(endpoint, cfg.AllowPrivateEndpoint)
		if err != nil {
			return nil, err
		}
		endpoint = normalized
	}

	opTimeout := cfg.OpTimeout
	if opTimeout <= 0 {
		opTimeout = defaultS3OpTimeout
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		if cfg.AllowPrivateEndpoint {
			httpClient = &http.Client{
				Transport: &http.Transport{
					TLSHandshakeTimeout:   10 * time.Second,
					ResponseHeaderTimeout: opTimeout,
					MaxIdleConns:          64,
					MaxIdleConnsPerHost:   16,
					IdleConnTimeout:       90 * time.Second,
				},
				CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}
		} else {
			httpClient = newSafeHTTPClient(opTimeout)
		}
	}

	awsCfg := aws.Config{
		Region:                     region,
		Credentials:                credentials.NewStaticCredentialsProvider(ak, sk, ""),
		HTTPClient:                 httpClient,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	}

	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.UsePathStyle = cfg.ForcePathStyle
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
	})

	return &S3Store{
		bucket:    bucket,
		region:    region,
		endpoint:  endpoint,
		opTimeout: opTimeout,
		client:    client,
		presigner: s3.NewPresignClient(client),
	}, nil
}

// Bucket returns the configured bucket name.
func (s *S3Store) Bucket() string {
	return s.bucket
}

func (s *S3Store) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, s.opTimeout)
}

func isS3NotFound(err error) bool {
	if err == nil {
		return false
	}
	var noSuchKey *types.NoSuchKey
	if errors.As(err, &noSuchKey) {
		return true
	}
	var notFound *types.NotFound
	if errors.As(err, &notFound) {
		return true
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code := apiErr.ErrorCode()
		if code == "NoSuchKey" || code == "NotFound" || code == "404" {
			return true
		}
	}
	return false
}

// spoolUpload reads r up to maxBytes (if > 0) into a seekable body so PutObject
// always sends an exact Content-Length (avoiding aws-chunked rejections on COS).
func spoolUpload(r io.Reader, maxBytes int64) (body io.ReadSeeker, size int64, cleanup func(), err error) {
	cleanup = func() {}

	var reader io.Reader = r
	if maxBytes > 0 {
		reader = io.LimitReader(r, maxBytes+1)
	}

	var buf bytes.Buffer
	limit := int64(maxInMemorySpoolSize)
	if maxBytes > 0 && maxBytes+1 < limit {
		limit = maxBytes + 1
	}

	n, copyErr := io.Copy(&buf, io.LimitReader(reader, limit))
	if copyErr != nil {
		return nil, 0, cleanup, copyErr
	}
	if maxBytes > 0 && n > maxBytes {
		return nil, 0, cleanup, fmt.Errorf("file exceeds maximum allowed size of %d bytes", maxBytes)
	}

	// Fits in memory if we read strictly less than the in-memory cap.
	if n < limit {
		return bytes.NewReader(buf.Bytes()), n, cleanup, nil
	}

	// Probe whether there is more data beyond the in-memory buffer.
	var one [1]byte
	m, probeErr := reader.Read(one[:])
	if probeErr != nil && probeErr != io.EOF {
		return nil, 0, cleanup, probeErr
	}
	if m == 0 {
		return bytes.NewReader(buf.Bytes()), n, cleanup, nil
	}

	// Spool larger payloads to a temp file.
	tmp, err := os.CreateTemp("", "infoflow-s3-put-*")
	if err != nil {
		return nil, 0, cleanup, err
	}
	cleanup = func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		cleanup()
		return nil, 0, func() {}, err
	}
	if _, err := tmp.Write(one[:m]); err != nil {
		cleanup()
		return nil, 0, func() {}, err
	}
	total := n + int64(m)
	if maxBytes > 0 && total > maxBytes {
		cleanup()
		return nil, 0, func() {}, fmt.Errorf("file exceeds maximum allowed size of %d bytes", maxBytes)
	}
	rest, err := io.Copy(tmp, reader)
	if err != nil {
		cleanup()
		return nil, 0, func() {}, err
	}
	total += rest
	if maxBytes > 0 && total > maxBytes {
		cleanup()
		return nil, 0, func() {}, fmt.Errorf("file exceeds maximum allowed size of %d bytes", maxBytes)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, 0, func() {}, err
	}
	return tmp, total, cleanup, nil
}

func (s *S3Store) Put(ctx context.Context, key string, r io.Reader, opts PutOptions) (int64, error) {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return 0, err
	}
	body, size, cleanup, err := spoolUpload(r, opts.MaxBytes)
	if err != nil {
		return 0, err
	}
	defer cleanup()

	input := &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(cleaned),
		Body:          body,
		ContentLength: aws.Int64(size),
	}
	if opts.ContentType != "" {
		input.ContentType = aws.String(opts.ContentType)
	}
	if opts.ContentDisposition != "" {
		input.ContentDisposition = aws.String(opts.ContentDisposition)
	}
	if len(opts.Metadata) > 0 {
		input.Metadata = opts.Metadata
	}

	callCtx, cancel := s.withTimeout(ctx)
	defer cancel()
	if _, err := s.client.PutObject(callCtx, input); err != nil {
		return 0, fmt.Errorf("s3 put %s: %w", cleaned, err)
	}
	return size, nil
}

func (s *S3Store) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return nil, err
	}
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(cleaned),
	})
	if err != nil {
		if isS3NotFound(err) {
			return nil, ErrObjectNotFound
		}
		return nil, fmt.Errorf("s3 get %s: %w", cleaned, err)
	}
	return out.Body, nil
}

func (s *S3Store) Head(ctx context.Context, key string) (HeadResult, error) {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return HeadResult{}, err
	}
	callCtx, cancel := s.withTimeout(ctx)
	defer cancel()
	out, err := s.client.HeadObject(callCtx, &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(cleaned),
	})
	if err != nil {
		if isS3NotFound(err) {
			return HeadResult{}, ErrObjectNotFound
		}
		return HeadResult{}, fmt.Errorf("s3 head %s: %w", cleaned, err)
	}
	return HeadResult{
		SizeBytes:   aws.ToInt64(out.ContentLength),
		ContentType: aws.ToString(out.ContentType),
		ETag:        strings.Trim(aws.ToString(out.ETag), `"`),
	}, nil
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return err
	}
	callCtx, cancel := s.withTimeout(ctx)
	defer cancel()
	_, err = s.client.DeleteObject(callCtx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(cleaned),
	})
	if err != nil && !isS3NotFound(err) {
		return fmt.Errorf("s3 delete %s: %w", cleaned, err)
	}
	return nil
}

func (s *S3Store) DeletePrefix(ctx context.Context, prefix string) (int, error) {
	trimmed := strings.TrimLeft(strings.TrimSpace(prefix), "/")
	if trimmed == "" {
		return 0, invalidKeyError("delete prefix must not be empty")
	}
	if _, err := ValidateObjectKey(strings.TrimRight(trimmed, "/")); err != nil {
		return 0, err
	}

	var (
		deleted int
		token   *string
	)
	for {
		callCtx, cancel := s.withTimeout(ctx)
		listOut, err := s.client.ListObjectsV2(callCtx, &s3.ListObjectsV2Input{
			Bucket:            aws.String(s.bucket),
			Prefix:            aws.String(trimmed),
			ContinuationToken: token,
			MaxKeys:           aws.Int32(deleteBatchSize),
		})
		cancel()
		if err != nil {
			return deleted, fmt.Errorf("s3 list prefix %s: %w", trimmed, err)
		}

		if len(listOut.Contents) > 0 {
			objs := make([]types.ObjectIdentifier, 0, len(listOut.Contents))
			for _, obj := range listOut.Contents {
				if obj.Key != nil {
					objs = append(objs, types.ObjectIdentifier{Key: obj.Key})
				}
			}
			if len(objs) > 0 {
				delCtx, delCancel := s.withTimeout(ctx)
				delOut, err := s.client.DeleteObjects(delCtx, &s3.DeleteObjectsInput{
					Bucket: aws.String(s.bucket),
					Delete: &types.Delete{
						Objects: objs,
						Quiet:   aws.Bool(true),
					},
				})
				delCancel()
				if err != nil {
					return deleted, fmt.Errorf("s3 delete objects under %s: %w", trimmed, err)
				}
				if len(delOut.Errors) > 0 {
					e := delOut.Errors[0]
					return deleted, fmt.Errorf("s3 delete object %s failed: %s (%s)",
						aws.ToString(e.Key), aws.ToString(e.Message), aws.ToString(e.Code))
				}
				deleted += len(objs)
			}
		}

		if !aws.ToBool(listOut.IsTruncated) || listOut.NextContinuationToken == nil || *listOut.NextContinuationToken == "" {
			break
		}
		token = listOut.NextContinuationToken
	}

	return deleted, nil
}

func (s *S3Store) PresignPut(ctx context.Context, key string, opts PresignOptions) (string, time.Time, error) {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return "", time.Time{}, err
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	input := &s3.PutObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(cleaned),
	}
	if opts.ContentType != "" {
		input.ContentType = aws.String(opts.ContentType)
	}
	if opts.ContentLength > 0 {
		input.ContentLength = aws.Int64(opts.ContentLength)
	}
	if opts.ContentDisposition != "" {
		input.ContentDisposition = aws.String(opts.ContentDisposition)
	}

	expiresAt := time.Now().UTC().Add(ttl)
	req, err := s.presigner.PresignPutObject(ctx, input, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("s3 presign put %s: %w", cleaned, err)
	}
	return req.URL, expiresAt, nil
}

func (s *S3Store) PresignGet(ctx context.Context, key string, opts PresignOptions) (string, time.Time, error) {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return "", time.Time{}, err
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	input := &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(cleaned),
	}
	if opts.ContentDisposition != "" {
		input.ResponseContentDisposition = aws.String(opts.ContentDisposition)
	}
	if opts.ContentType != "" {
		input.ResponseContentType = aws.String(opts.ContentType)
	}

	expiresAt := time.Now().UTC().Add(ttl)
	req, err := s.presigner.PresignGetObject(ctx, input, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("s3 presign get %s: %w", cleaned, err)
	}
	return req.URL, expiresAt, nil
}

func (s *S3Store) CreateMultipartUpload(ctx context.Context, key string, opts PresignOptions) (string, error) {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return "", err
	}
	input := &s3.CreateMultipartUploadInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(cleaned),
	}
	if opts.ContentType != "" {
		input.ContentType = aws.String(opts.ContentType)
	}
	if opts.ContentDisposition != "" {
		input.ContentDisposition = aws.String(opts.ContentDisposition)
	}

	callCtx, cancel := s.withTimeout(ctx)
	defer cancel()
	out, err := s.client.CreateMultipartUpload(callCtx, input)
	if err != nil {
		return "", fmt.Errorf("s3 create multipart %s: %w", cleaned, err)
	}
	return aws.ToString(out.UploadId), nil
}

func (s *S3Store) PresignUploadPart(ctx context.Context, key, uploadID string, partNumber int32, ttl time.Duration) (string, error) {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return "", err
	}
	if uploadID == "" {
		return "", invalidKeyError("upload_id is required")
	}
	if partNumber <= 0 || partNumber > 10000 {
		return "", invalidKeyError("part_number must be between 1 and 10000")
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	req, err := s.presigner.PresignUploadPart(ctx, &s3.UploadPartInput{
		Bucket:     aws.String(s.bucket),
		Key:        aws.String(cleaned),
		UploadId:   aws.String(uploadID),
		PartNumber: aws.Int32(partNumber),
	}, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", fmt.Errorf("s3 presign upload part %d for %s: %w", partNumber, cleaned, err)
	}
	return req.URL, nil
}

func (s *S3Store) CompleteMultipartUpload(ctx context.Context, key, uploadID string, parts []CompletedPart) error {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return err
	}
	if uploadID == "" {
		return invalidKeyError("upload_id is required")
	}
	if len(parts) == 0 {
		return invalidKeyError("at least one completed part is required")
	}
	sorted := make([]CompletedPart, len(parts))
	copy(sorted, parts)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].PartNumber < sorted[j].PartNumber
	})
	s3Parts := make([]types.CompletedPart, 0, len(sorted))
	for _, p := range sorted {
		etag := strings.TrimSpace(p.ETag)
		if etag == "" {
			return invalidKeyError(fmt.Sprintf("missing ETag for part %d", p.PartNumber))
		}
		if !strings.HasPrefix(etag, `"`) {
			etag = `"` + etag + `"`
		}
		s3Parts = append(s3Parts, types.CompletedPart{
			PartNumber: aws.Int32(p.PartNumber),
			ETag:       aws.String(etag),
		})
	}

	callCtx, cancel := s.withTimeout(ctx)
	defer cancel()
	_, err = s.client.CompleteMultipartUpload(callCtx, &s3.CompleteMultipartUploadInput{
		Bucket:   aws.String(s.bucket),
		Key:      aws.String(cleaned),
		UploadId: aws.String(uploadID),
		MultipartUpload: &types.CompletedMultipartUpload{
			Parts: s3Parts,
		},
	})
	if err != nil {
		return fmt.Errorf("s3 complete multipart %s: %w", cleaned, err)
	}
	return nil
}

func (s *S3Store) AbortMultipartUpload(ctx context.Context, key, uploadID string) error {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return err
	}
	if uploadID == "" {
		return invalidKeyError("upload_id is required")
	}
	callCtx, cancel := s.withTimeout(ctx)
	defer cancel()
	_, err = s.client.AbortMultipartUpload(callCtx, &s3.AbortMultipartUploadInput{
		Bucket:   aws.String(s.bucket),
		Key:      aws.String(cleaned),
		UploadId: aws.String(uploadID),
	})
	if err != nil && !isS3NotFound(err) {
		return fmt.Errorf("s3 abort multipart %s: %w", cleaned, err)
	}
	return nil
}

// HeadBucket checks whether the configured bucket is reachable with the current credentials.
func (s *S3Store) HeadBucket(ctx context.Context) error {
	callCtx, cancel := s.withTimeout(ctx)
	defer cancel()
	_, err := s.client.HeadBucket(callCtx, &s3.HeadBucketInput{
		Bucket: aws.String(s.bucket),
	})
	if err != nil {
		return fmt.Errorf("head bucket %s: %w", s.bucket, err)
	}
	return nil
}

// Probe performs a lightweight Put -> Head -> Delete round-trip on a temporary probe key.
func (s *S3Store) Probe(ctx context.Context, keyPrefix string) (bucketReachable bool, putHeadDeleteOK bool, err error) {
	if err := s.HeadBucket(ctx); err != nil {
		return false, false, err
	}
	bucketReachable = true

	normPrefix, err := NormalizePrefix(keyPrefix)
	if err != nil {
		return true, false, err
	}
	probeKey := ".infoflow-probe/" + uuid.NewString()
	if normPrefix != "" {
		probeKey = normPrefix + "/" + probeKey
	}

	const payload = "infoflow-storage-probe"
	if _, err := s.Put(ctx, probeKey, strings.NewReader(payload), PutOptions{
		ContentType: "text/plain",
		MaxBytes:    1024,
	}); err != nil {
		return true, false, fmt.Errorf("probe put: %w", err)
	}
	head, err := s.Head(ctx, probeKey)
	if err != nil {
		_ = s.Delete(ctx, probeKey)
		return true, false, fmt.Errorf("probe head: %w", err)
	}
	if head.SizeBytes != int64(len(payload)) {
		_ = s.Delete(ctx, probeKey)
		return true, false, fmt.Errorf("probe size mismatch: got %d, want %d", head.SizeBytes, len(payload))
	}
	if err := s.Delete(ctx, probeKey); err != nil {
		return true, false, fmt.Errorf("probe delete: %w", err)
	}
	return true, true, nil
}
