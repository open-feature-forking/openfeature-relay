package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	stdsync "sync"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/secret"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync/fetching"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// otherHost is the same server under another host name: "localhost" for the 127.0.0.1 an httptest server announces.
func otherHost(t *testing.T, s *httptest.Server) string {
	t.Helper()
	u, err := url.Parse(s.URL)
	require.NoError(t, err)
	return "http://localhost:" + u.Port()
}

type recorder struct {
	*httptest.Server
	mu   stdsync.Mutex
	seen []http.Header
}

func newRecorder(t *testing.T, handler http.HandlerFunc) *recorder {
	t.Helper()
	r := &recorder{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.seen = append(r.seen, req.Header.Clone())
		r.mu.Unlock()
		handler(w, req)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *recorder) last(t *testing.T) http.Header {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	require.NotEmpty(t, r.seen, "the server received no request")
	return r.seen[len(r.seen)-1]
}

func serveFlags(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(bodyA))
}

func secretFetcher(t *testing.T, uri string) sync.Fetcher {
	t.Helper()
	t.Setenv("RELAY_TEST_API_KEY", "key-from-env")
	f, err := Factory{}.CreateFetcher(sync.Settings{
		Source: sync.SourceConfig{
			URI: uri, AuthHeader: "Bearer bearer-secret",
			Headers:     map[string]string{"X-Static": "static-secret"},
			HeadersFrom: map[string]secret.Ref{"X-Api-Key": {Env: "RELAY_TEST_API_KEY"}},
		},
		Logger: logger.NewLogger(nil, false),
	})
	require.NoError(t, err)
	return f
}

func TestRedirectToAnotherHostDropsTheSecrets(t *testing.T) {
	target := newRecorder(t, serveFlags)
	origin := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherHost(t, target.Server)+"/flags", http.StatusFound)
	})

	_, err := secretFetcher(t, origin.URL+"/flags").Fetch(context.Background(), "")
	require.NoError(t, err)

	sent := origin.last(t)
	require.Equal(t, "key-from-env", sent.Get("X-Api-Key"))
	require.Equal(t, "static-secret", sent.Get("X-Static"))

	got := target.last(t)
	for _, name := range []string{"X-Api-Key", "X-Static", "Authorization"} {
		require.Empty(t, got.Values(name), "%s reached another host on a redirect", name)
	}
	require.Equal(t, []string{"application/json", "application/yaml"}, got.Values("Accept"), "the request itself is kept")
}

func TestRedirectOnTheSameHostKeepsTheSecrets(t *testing.T) {
	var origin *recorder
	origin = newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusFound)
			return
		}
		serveFlags(w, r)
	})

	_, err := secretFetcher(t, origin.URL+"/old").Fetch(context.Background(), "")
	require.NoError(t, err)

	got := origin.last(t)
	require.Equal(t, "key-from-env", got.Get("X-Api-Key"))
	require.Equal(t, "static-secret", got.Get("X-Static"))
	require.Equal(t, "Bearer bearer-secret", got.Get("Authorization"))
}

func TestRedirectToAnotherHostDropsTheOAuthToken(t *testing.T) {
	target := newRecorder(t, serveFlags)
	tokens := newRecorder(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"oauth-secret","token_type":"Bearer","expires_in":3600}`))
	})
	origin := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherHost(t, target.Server)+"/flags", http.StatusFound)
	})

	f := NewFetcher(sync.SourceConfig{
		URI:   origin.URL + "/flags",
		OAuth: &sync.OAuthCredentialHandler{ClientID: "id", ClientSecret: "s", TokenURL: tokens.URL},
	}, logger.NewLogger(nil, false))
	_, err := f.Fetch(context.Background(), "")
	require.NoError(t, err)

	require.Equal(t, "Bearer oauth-secret", origin.last(t).Get("Authorization"), "the origin gets the token")
	require.Empty(t, target.last(t).Values("Authorization"), "the OAuth token reached another host on a redirect")
}

func TestErrorsAndLogsOfAFetchHoldNoCredentialOfTheURI(t *testing.T) {
	const raw = "http://user:pa55word@127.0.0.1:1/flags.json?token=tok3n&X-Amz-Signature=s1gnature"
	f := NewFetcher(sync.SourceConfig{URI: raw}, logger.NewLogger(nil, false))

	_, err := f.Fetch(context.Background(), "")
	require.Error(t, err)
	for _, secretValue := range []string{"pa55word", "tok3n", "s1gnature"} {
		require.False(t, strings.Contains(err.Error(), secretValue), "%q in the error %q", secretValue, err)
	}
	require.Contains(t, err.Error(), "127.0.0.1:1/flags.json", "the error still names the source")
}

// TestSyncLogsHoldNoCredentialOfTheURI runs the http source of a distribution against a host that is not there and
// reads everything it logs, at every level.
func TestSyncLogsHoldNoCredentialOfTheURI(t *testing.T) {
	const raw = "http://user:pa55word@127.0.0.1:1/flags.json?token=tok3n&X-Amz-Signature=s1gnature"
	core, logs := observer.New(zap.DebugLevel)
	log := logger.NewLogger(zap.New(core), false)

	fetcher, err := Factory{}.CreateFetcher(sync.Settings{
		Source: sync.SourceConfig{URI: raw, Provider: Provider, AuthHeader: "a", AuthHeaderPath: "/nope"}, Logger: log,
	})
	require.NoError(t, err)
	provider := fetching.New(fetching.Options{
		Fetcher: fetcher, Logger: log, Source: raw, SourceType: Provider, Interval: time.Millisecond, Timeout: time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	go func() { _ = provider.Sync(ctx, make(chan sync.DataSync, 4)) }()
	<-ctx.Done()
	time.Sleep(50 * time.Millisecond)

	var shown strings.Builder
	for _, entry := range logs.All() {
		shown.WriteString(entry.Message + "\n")
		for _, field := range entry.Context {
			shown.WriteString(field.String + "\n")
		}
	}
	require.Contains(t, shown.String(), "127.0.0.1:1/flags.json", "the source is still named")
	for _, value := range []string{"pa55word", "tok3n", "s1gnature"} {
		require.False(t, strings.Contains(shown.String(), value), "%q reached the log:\n%s", value, shown.String())
	}
}

// TestRequestCreationErrorHoldsNoQueryToken covers the *url.Error that http.NewRequestWithContext returns for a URI it
// cannot parse: it embeds the raw URI, query included.
func TestRequestCreationErrorHoldsNoQueryToken(t *testing.T) {
	f := NewFetcher(sync.SourceConfig{URI: "http://user:pa55word@host.example/%zz/flags.json?token=tok3n"}, logger.NewLogger(nil, false))

	_, err := f.Fetch(context.Background(), "")
	require.Error(t, err)
	for _, value := range []string{"pa55word", "tok3n"} {
		require.False(t, strings.Contains(err.Error(), value), "%q in the error %q", value, err)
	}
}

// TestRedirectGuardRule pins what the guard treats as the host of the source. It is stricter than Go's redirect
// policy, which sends Authorization to subdomains, and to http after https; it is as lax as Go's about the port.
func TestRedirectGuardRule(t *testing.T) {
	for name, tt := range map[string]struct {
		source, target string
		same           bool
	}{
		"same host":                {"https://example.test/a", "https://example.test/b", true},
		"same host, other case":    {"https://Example.test/a", "https://example.TEST/b", true},
		"same host, other port":    {"https://example.test:8443/a", "https://example.test:9443/b", true},
		"http upgraded to https":   {"http://example.test/a", "https://example.test/b", true},
		"subdomain":                {"https://example.test/a", "https://api.example.test/b", false},
		"parent domain":            {"https://api.example.test/a", "https://example.test/b", false},
		"another host":             {"https://example.test/a", "https://example.org/b", false},
		"https downgraded to http": {"https://example.test/a", "http://example.test/b", false},
	} {
		t.Run(name, func(t *testing.T) {
			origin, err := url.Parse(tt.source)
			require.NoError(t, err)
			target, err := url.Parse(tt.target)
			require.NoError(t, err)
			require.Equal(t, tt.same, (&redirectGuard{origin: origin}).sameOrigin(target))
		})
	}
}

func TestTooLargeBodyErrorHoldsNoCredentialOfTheURI(t *testing.T) {
	server := newRecorder(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(strings.Repeat("x", 100))) })
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	f := NewFetcher(sync.SourceConfig{
		URI: "http://user:pa55word@" + u.Host + "/f.json?token=tok3n", MaxBytes: 10,
	}, logger.NewLogger(nil, false))

	_, err = f.Fetch(context.Background(), "")

	require.ErrorIs(t, err, sync.ErrPayloadTooLarge)
	require.NotContains(t, err.Error(), "pa55word")
	require.NotContains(t, err.Error(), "tok3n")
}
