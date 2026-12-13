// Package blobfetch is what the fetchers of the blob stores (Google Cloud Storage, Azure Blob Storage, Amazon S3)
// have in common: how a source URI names a bucket and an object, how the object's identity and content make up the
// source version, and the factory around a cloud's store. A cloud's module supplies only the Store, on its own SDK.
package blobfetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/secret"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync/bloburi"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/utils"
	"go.uber.org/zap"
)

// Store is one object of a blob store.
type Store interface {
	// Identity says which version of the object the store holds now: its ETag or generation, or when it has none,
	// the time it was modified.
	Identity(ctx context.Context) (etag string, modified time.Time, err error)
	// Read opens the object's content, which the caller reads and closes, and returns, when the store knows it, its
	// content type and its size (negative when unknown). The caller bounds how much it reads: a store must not read
	// the object into memory itself.
	Read(ctx context.Context) (body io.ReadCloser, contentType string, size int64, err error)
}

// Fetcher reads a flag configuration from an object of a blob store. Its source version holds what identifies the
// object, its ETag or else its modification time, and the digest of its content: an object whose identity moved
// while its content did not is unchanged.
type Fetcher struct {
	bucket string
	object string
	store  Store
	logger *logger.Logger
	// maxBytes is the largest object accepted, as sync.SourceConfig.MaxBytes
	maxBytes int64
}

var (
	_ sync.Fetcher             = (*Fetcher)(nil)
	_ sync.InitializingFetcher = (*Fetcher)(nil)
)

// New creates the fetcher of the object named by a bucket URL and an object name, which bloburi.Split makes of a
// source URI. kind names the cloud in logs. A nil store fails Init, and so does a source without bucket or object.
func New(kind, bucket, object string, store Store, log *logger.Logger) *Fetcher {
	return &Fetcher{
		bucket:   bucket,
		object:   object,
		store:    store,
		logger:   log.WithFields(zap.String("component", "sync"), zap.String("sync", kind)),
		maxBytes: sync.NoLimit,
	}
}

// WithMaxBytes sets the largest object the fetcher accepts, as sync.SourceConfig.MaxBytes does: an object above it
// fails the fetch. New starts without a limit, and so does a negative one.
func (f *Fetcher) WithMaxBytes(limit int64) *Fetcher {
	f.maxBytes = limit
	return f
}

// Bucket is the URL of the bucket, with the options of the source's URI.
func (f *Fetcher) Bucket() string { return f.bucket }

// Object is the name of the object in the bucket.
func (f *Fetcher) Object() string { return f.object }

// Init checks that the source names a bucket and an object.
func (f *Fetcher) Init(context.Context) error {
	if f.bucket == "" {
		return errors.New("no bucket string set")
	}
	if f.object == "" {
		return errors.New("no object string set")
	}
	return nil
}

// utf8BOM is the byte order mark some editors and tools put in front of a text.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

const modTimePrefix = "mod:"

// splitVersion reads the source version, "<identity> <digest>".
func splitVersion(version string) (identity, digest string) {
	identity, digest, _ = strings.Cut(version, " ")
	return identity, digest
}

// Fetch asks the store which version of the object it holds, then reads the object unless that is the version of the
// previous fetch.
func (f *Fetcher) Fetch(ctx context.Context, previous string) (sync.FetchResult, error) {
	etag, modified, err := f.store.Identity(ctx)
	if err != nil {
		return sync.FetchResult{}, fmt.Errorf("couldn't get object attributes: error fetching attributes for object %s/%s: %w",
			secret.SourceName(f.bucket), f.object, err)
	}
	identity := etag
	if identity == "" {
		identity = modTimePrefix + strconv.FormatInt(modified.UnixNano(), 10)
	}
	previousIdentity, previousDigest := splitVersion(previous)
	if previous != "" && identity == previousIdentity {
		f.logger.Debug("configuration hasn't changed, skipping fetching full object")
		return sync.FetchResult{Unchanged: true}, nil
	}

	data, contentType, err := f.read(ctx)
	if err != nil {
		return sync.FetchResult{}, fmt.Errorf("couldn't get object: error downloading object %s/%s: %w", secret.SourceName(f.bucket), f.object, err)
	}

	if len(bytes.TrimSpace(bytes.TrimPrefix(data, utf8BOM))) == 0 {
		// An object that is empty, or only whitespace or a byte order mark, is what an upload that truncates it or a
		// touch leaves for a moment. It is not a configuration: the source keeps the flags it has. The version
		// keeps the digest of the last configuration, so that the same object is not warned about again and a
		// restored copy of that configuration is not delivered again.
		f.logger.Warn(fmt.Sprintf("object %s/%s is empty, keeping the current flags", secret.SourceName(f.bucket), f.object))
		return sync.FetchResult{Unchanged: true, Version: identity + " " + previousDigest}, nil
	}

	digest := utils.GenerateSha(data)
	version := identity + " " + digest
	if previous != "" && digest == previousDigest {
		f.logger.Debug("configuration hasn't changed, skipping publishing")
		return sync.FetchResult{Unchanged: true, Version: version}, nil
	}
	return sync.FetchResult{
		Data: data, Extension: filepath.Ext(f.object), ContentType: contentType, Version: version,
	}, nil
}

// read reads the object, up to the limit.
func (f *Fetcher) read(ctx context.Context) ([]byte, string, error) {
	body, contentType, size, err := f.store.Read(ctx)
	if err != nil {
		return nil, "", err
	}
	defer body.Close()
	data, err := sync.ReadAllLimited(body, f.maxBytes, size)
	if err != nil {
		return nil, "", err
	}
	return data, contentType, nil
}

// Factory creates the fetchers of the blob sources of one cloud.
type Factory struct {
	// Kind is the provider name, such as "gcs".
	Kind string
	// Prefix is the scheme of the cloud's sources, such as "gs://".
	Prefix string
	// Scheme matches through the first "/" after the scheme, such as "^gs://.+?/".
	Scheme *regexp.Regexp
	// Open validates what the cloud needs for a source, such as the options in its bucket URL, and returns the
	// store of its object. It is not called for a source without a bucket, which the fetcher's Init rejects.
	Open func(bucket, object string) (Store, error)
}

var (
	_ sync.FetcherFactory = Factory{}
	_ sync.SourceTyper    = Factory{}
)

// Type is the provider name of the cloud.
func (f Factory) Type() string { return f.Kind }

// SourceType is the type the sync metrics record: every cloud is a blob store.
func (f Factory) SourceType() string { return sync.SourceBlob }

// Schemes is the scheme of the cloud's sources.
func (f Factory) Schemes() []string { return []string{f.Prefix} }

// ParseURI claims the cloud's URIs as they are.
func (f Factory) ParseURI(uri string) (sync.SourceConfig, bool) {
	if strings.HasPrefix(uri, f.Prefix) {
		return sync.SourceConfig{URI: uri, Provider: f.Kind}, true
	}
	return sync.SourceConfig{}, false
}

// CreateFetcher creates the fetcher of a source. Bucket and object are those of bloburi.Split.
func (f Factory) CreateFetcher(settings sync.Settings) (sync.Fetcher, error) {
	bucket, object := bloburi.Split(settings.Source.URI, f.Scheme)
	var store Store
	if bucket != "" {
		var err error
		if store, err = f.Open(bucket, object); err != nil {
			return nil, err
		}
	}
	return New(f.Kind, bucket, object, store, settings.Logger).WithMaxBytes(sync.MaxBytesOf(settings.Source)), nil
}

// Close closes the store when it is an io.Closer, which the fetching sync provider calls on shutdown.
func (f *Fetcher) Close() error {
	if closer, ok := f.store.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}
