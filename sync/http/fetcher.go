package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/secret"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/utils"
	"go.uber.org/zap"
)

// Provider is the provider name of http sources.
const Provider = "http"

// Fetcher reads a flag configuration with a conditional GET. Its source version holds the digest of the body and the
// ETag the server gave: a new ETag for the same body is unchanged.
type Fetcher struct {
	uri        string
	logger     *logger.Logger
	authHeader string
	// authHeaderPath, when set, takes precedence over authHeader
	authHeaderPath string
	headers        map[string]string
	timeoutS       time.Duration
	maxBytes       int64

	client          Client
	oauthCredential *oauthCredentialHandler
}

var _ sync.Fetcher = (*Fetcher)(nil)

// NewFetcher creates the fetcher of an http source. The configuration sets the authorization header, headers, OAuth
// credentials and timeout. It sends Headers as they are; the factory reads HeadersFrom first (sync.ResolveHeaders).
func NewFetcher(config sync.SourceConfig, log *logger.Logger) *Fetcher {
	var oauthCredential *oauthCredentialHandler
	if config.OAuth != nil {
		oauthCredential = &oauthCredentialHandler{
			clientId:           config.OAuth.ClientID,
			clientSecret:       config.OAuth.ClientSecret,
			tokenUrl:           config.OAuth.TokenURL,
			folderSource:       config.OAuth.Folder,
			reloadDelaySeconds: config.OAuth.ReloadDelayS,
			lastUpdate:         time.Now(),
		}
	}

	canonicalHeaders := make(map[string]string, len(config.Headers))
	for k, v := range config.Headers {
		canonicalHeaders[http.CanonicalHeaderKey(k)] = v
	}

	fetchLogger := log.WithFields(
		zap.String("component", "sync"),
		zap.String("sync", Provider),
	)
	if config.AuthHeader != "" && config.AuthHeaderPath != "" {
		fetchLogger.Warn(fmt.Sprintf("both authHeader and authHeaderPath are set for %s, authHeader is ignored", secret.SourceName(config.URI)))
	}

	return &Fetcher{
		uri:             config.URI,
		logger:          fetchLogger,
		authHeader:      config.AuthHeader,
		authHeaderPath:  config.AuthHeaderPath,
		headers:         canonicalHeaders,
		timeoutS:        time.Duration(config.TimeoutS),
		maxBytes:        sync.MaxBytesOf(config),
		oauthCredential: oauthCredential,
	}
}

// getAuthHeader reads authHeaderPath on every request so rotated secrets are picked up
func (f *Fetcher) getAuthHeader() (string, error) {
	if f.authHeaderPath == "" {
		return f.authHeader, nil
	}
	value, err := os.ReadFile(f.authHeaderPath)
	if err != nil {
		return "", fmt.Errorf("error reading authHeaderPath %s: %w", f.authHeaderPath, err)
	}
	// mounted secrets often end with a newline
	return strings.TrimSpace(string(value)), nil
}

// joinVersion and splitVersion build and read the source version: "<digest> <etag>".
func joinVersion(digest, etag string) string { return digest + " " + etag }

func splitVersion(version string) (digest, etag string) {
	digest, etag, _ = strings.Cut(version, " ")
	return digest, etag
}

// Fetch reads the source. With a previous version it sends the ETag in If-None-Match. A 304, and a body that has the
// digest it had, are reported as unchanged; so is an empty body, which is not a flag configuration.
func (f *Fetcher) Fetch(ctx context.Context, previous string) (sync.FetchResult, error) {
	if f.uri == "" {
		return sync.FetchResult{}, errors.New("no HTTP URL string set")
	}
	previousDigest, previousETag := splitVersion(previous)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.uri, http.NoBody)
	if err != nil {
		return sync.FetchResult{}, fmt.Errorf("error creating request for url %s: %w", secret.SourceName(f.uri), secret.RedactError(err))
	}
	req.Header.Add("Accept", "application/json")
	req.Header.Add("Accept", "application/yaml")
	authHeader, err := f.getAuthHeader()
	if err != nil {
		return sync.FetchResult{}, err
	}
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	if previousETag != "" {
		req.Header.Set("If-None-Match", previousETag)
	}
	for key, value := range f.headers {
		if http.CanonicalHeaderKey(key) == "Host" {
			req.Host = value
		} else {
			req.Header.Set(key, value)
		}
	}

	resp, err := f.getClient().Do(req)
	if err != nil {
		return sync.FetchResult{}, fmt.Errorf("error calling endpoint %s: %w", secret.SourceName(f.uri), secret.RedactError(err))
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			f.logger.Error(fmt.Sprintf("error closing the response body: %s", err.Error()))
		}
	}()

	if resp.StatusCode == http.StatusNotModified {
		f.logger.Debug("no changes detected")
		return sync.FetchResult{Unchanged: true}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return sync.FetchResult{}, fmt.Errorf("error fetching from url %s: %s", secret.SourceName(f.uri), resp.Status)
	}

	etag := resp.Header.Get("ETag")
	if etag == "" {
		etag = previousETag
	}
	body, err := sync.ReadAllLimited(resp.Body, f.maxBytes, resp.ContentLength)
	if err != nil {
		if errors.Is(err, sync.ErrPayloadTooLarge) {
			return sync.FetchResult{}, fmt.Errorf("the body of %s is too large: %w", secret.SourceName(f.uri), err)
		}
		return sync.FetchResult{}, fmt.Errorf("unable to read body to bytes: %w", err)
	}
	if len(body) == 0 {
		f.logger.Debug("configuration deleted")
		return sync.FetchResult{Unchanged: true, Version: joinVersion(previousDigest, etag)}, nil
	}

	digest := utils.GenerateSha(body)
	version := joinVersion(digest, etag)
	if previousDigest != "" && digest == previousDigest {
		return sync.FetchResult{Unchanged: true, Version: version}, nil
	}
	return sync.FetchResult{
		Data:        body,
		Extension:   getFileExtensions(f.uri),
		ContentType: resp.Header.Get("Content-Type"),
		Version:     version,
	}, nil
}

// getClient gives the HTTP client, creating it, and again once OAuth credentials need to be reloaded.
func (f *Fetcher) getClient() Client {
	if f.oauthCredential != nil {
		delta := time.Since(f.oauthCredential.lastUpdate).Seconds()
		if delta <= float64(f.oauthCredential.reloadDelaySeconds) && f.client != nil {
			return f.client
		}
	} else if f.client != nil {
		return f.client
	}
	client := &http.Client{Timeout: time.Second * f.timeoutS}
	if f.oauthCredential != nil {
		if c, err := f.oauthCredential.getOAuthClient(); err == nil {
			client = c
			client.Timeout = time.Second * f.timeoutS
			f.oauthCredential.lastUpdate = time.Now()
		} else {
			f.logger.Error(fmt.Sprintf("Cannot init OAuth. Default to normal HTTP client: %v", err))
		}
	}
	guardRedirects(client, f.uri, f.headers)
	f.client = client
	return client
}

// Factory creates the fetchers of http sources.
type Factory struct{}

var (
	_ sync.FetcherFactory = Factory{}
	_ sync.SourceTyper    = Factory{}
)

// Type is the provider name.
func (Factory) Type() string { return Provider }

// SourceType is the type the sync metrics record.
func (Factory) SourceType() string { return sync.SourceHTTP }

// Schemes are the prefixes of http sources.
func (Factory) Schemes() []string { return []string{"http://", "https://"} }

// ParseURI claims http and https URIs as they are.
func (Factory) ParseURI(uri string) (sync.SourceConfig, bool) {
	if strings.HasPrefix(uri, "http://") || strings.HasPrefix(uri, "https://") {
		return sync.SourceConfig{URI: uri, Provider: Provider}, true
	}
	return sync.SourceConfig{}, false
}

// CreateFetcher creates the fetcher of a source.
func (Factory) CreateFetcher(settings sync.Settings) (sync.Fetcher, error) {
	headers, err := sync.ResolveHeaders(settings.Source)
	if err != nil {
		return nil, err
	}
	config := settings.Source
	config.Headers, config.HeadersFrom = headers, nil
	return NewFetcher(config, settings.Logger), nil
}

// NewFactories returns the factories of the HTTP sync component, as a generated main of a distribution calls it.
func NewFactories() []sync.Factory { return []sync.Factory{Factory{}} }
