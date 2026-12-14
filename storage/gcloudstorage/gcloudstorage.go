package gcloudstorage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"cloud.google.com/go/storage"
	"github.com/kumparan/imagor"
	"github.com/kumparan/imagor/imagorpath"
)

// GCloudStorage Google Cloud Storage implements imagor.Storage interface
type GCloudStorage struct {
	BaseDir    string
	PathPrefix string
	ACL        string
	SafeChars  string
	Expiration time.Duration
	client     *storage.Client
	Bucket     string

	safeChars imagorpath.SafeChars
}

// New creates GCloudStorage
func New(client *storage.Client, bucket string, options ...Option) *GCloudStorage {
	s := &GCloudStorage{client: client, Bucket: bucket}
	for _, option := range options {
		option(s)
	}
	s.safeChars = imagorpath.NewSafeChars(s.SafeChars)
	return s
}

// resolve returns the resolved (bucket, key, ok) for the given image path.
// When Bucket is "*", the first path segment is used as the bucket name and
// the remainder as the key — enabling dynamic bucket-from-path routing.
func (s *GCloudStorage) resolve(image string) (bucket, key string, ok bool) {
	if s.Bucket == "*" {
		trimmed := strings.TrimPrefix(image, "/")
		idx := strings.Index(trimmed, "/")
		if idx == -1 {
			return "", "", false
		}
		bucket = trimmed[:idx]
		rest := trimmed[idx:] // e.g. "/images/photo.jpg"
		if bucket == "" {
			return "", "", false
		}
		key, ok = s.pathFromNormalized(rest)
		return bucket, key, ok
	}
	key, ok = s.Path(image)
	return s.Bucket, key, ok
}

func (s *GCloudStorage) resolveRequest(ctx context.Context, image string) (bucket, key string, ok bool) {
	if source := imagor.SourceImageKeyFromContext(ctx); source != "" {
		bucket, _, ok = s.resolve(source)
		if !ok {
			return "", "", false
		}
		key, ok = s.Path(image)
		if !ok {
			return "", "", false
		}
		return bucket, key, true
	}
	return s.resolve(image)
}

// pathFromNormalized computes the storage key from an already-slash-prefixed path,
// applying PathPrefix and BaseDir transformations.
func (s *GCloudStorage) pathFromNormalized(image string) (string, bool) {
	image = "/" + imagorpath.Normalize(strings.TrimPrefix(image, "/"), s.safeChars)
	if !strings.HasPrefix(image, s.PathPrefix) {
		return "", false
	}
	joinedPath, ok := imagorpath.ConfineJoin(s.BaseDir, strings.TrimPrefix(image, s.PathPrefix))
	if !ok {
		return "", false
	}
	return joinedPath, true
}

// Get implements imagor.Storage interface
func (s *GCloudStorage) Get(r *http.Request, image string) (imageData *imagor.Blob, err error) {
	ctx := r.Context()
	bucket, image, ok := s.resolveRequest(ctx, image)
	if !ok {
		return nil, imagor.ErrInvalid
	}
	object := s.client.Bucket(bucket).Object(image)
	attrs, err := object.Attrs(ctx)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotExist) {
			return nil, imagor.ErrNotFound
		}
		return nil, err
	}
	if s.Expiration > 0 {
		if attrs != nil && time.Since(attrs.Updated) > s.Expiration {
			return nil, imagor.ErrExpired
		}
	}
	blob := imagor.NewBlob(func() (reader io.ReadCloser, size int64, err error) {
		if err = ctx.Err(); err != nil {
			return
		}
		// Do NOT pass size for gzip-encoded objects as attrs.Size contains the compressed size,
		// but the GCS reader auto-decompresses on the fly, resulting in a size mismatch.
		// This causes the fanoutreader to allocate an undersized buffer leading to truncated reads.
		// By passing size=0, we disable the fanoutreader optimization and create new readers instead,
		// which correctly handles the decompressed stream without size constraints.
		if attrs != nil && attrs.ContentEncoding != "gzip" {
			size = attrs.Size
		}
		reader, err = object.NewReader(ctx)
		if err != nil || reader == nil {
			// Explicitly return nil reader with error to prevent nil pointer dereference.
			// NewReader can return (nil, err) if context is cancelled or GCS API fails.
			return nil, 0, err
		}
		return
	})
	if attrs != nil {
		blob.SetContentType(attrs.ContentType)
		blob.Stat = &imagor.Stat{
			Size:         attrs.Size,
			ETag:         attrs.Etag,
			ModifiedTime: attrs.Updated,
		}
	}
	return blob, blob.Err()
}

// Put implements imagor.Storage interface
func (s *GCloudStorage) Put(ctx context.Context, image string, blob *imagor.Blob) (err error) {
	bucket, image, ok := s.resolveRequest(ctx, image)
	if !ok {
		return imagor.ErrInvalid
	}
	reader, size, err := blob.NewReader()
	if err != nil {
		return err
	}
	defer func() {
		_ = reader.Close()
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	objectHandle := s.client.Bucket(bucket).Object(image)
	writer := objectHandle.NewWriter(ctx)
	if s.ACL != "" {
		writer.PredefinedACL = s.ACL
	}
	writer.ContentType = blob.ContentType()
	n, copyErr := io.Copy(writer, reader)
	if copyErr == nil && size > 0 && n != size {
		// A short read ends cleanly; only the declared size shows it.
		copyErr = fmt.Errorf("gcloudstorage: truncated upload, %d of %d bytes", n, size)
	}
	if copyErr != nil {
		cancel() // Close alone would commit the partial upload.
		_ = writer.Close()
		return copyErr
	}
	return writer.Close()
}

// Delete implements imagor.Storage interface
func (s *GCloudStorage) Delete(ctx context.Context, image string) error {
	bucket, image, ok := s.resolveRequest(ctx, image)
	if !ok {
		return imagor.ErrInvalid
	}
	return s.client.Bucket(bucket).Object(image).Delete(ctx)
}

// Path transforms and validates image key for storage path
func (s *GCloudStorage) Path(image string) (string, bool) {
	image = "/" + imagorpath.Normalize(image, s.safeChars)

	if !strings.HasPrefix(image, s.PathPrefix) {
		return "", false
	}
	joinedPath, ok := imagorpath.ConfineJoin(s.BaseDir, strings.TrimPrefix(image, s.PathPrefix))
	if !ok {
		return "", false
	}
	return joinedPath, true
}

// Stat implements imagor.Storage interface
func (s *GCloudStorage) Stat(ctx context.Context, image string) (stat *imagor.Stat, err error) {
	bucket, image, ok := s.resolveRequest(ctx, image)
	if !ok {
		return nil, imagor.ErrInvalid
	}
	object := s.client.Bucket(bucket).Object(image)
	attrs, err := object.Attrs(ctx)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotExist) {
			return nil, imagor.ErrNotFound
		}
		return nil, err
	}
	return &imagor.Stat{
		Size:         attrs.Size,
		ETag:         attrs.Etag,
		ModifiedTime: attrs.Updated,
	}, nil
}
