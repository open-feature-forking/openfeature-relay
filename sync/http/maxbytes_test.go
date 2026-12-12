package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync/fetching"
	"github.com/stretchr/testify/require"
)

const (
	smallFlags = `{"flags":{"a":{"state":"ENABLED","variants":{"on":true},"defaultVariant":"on"}}}`
	limit      = 2048
)

// payloadServer serves what the test sets: a body the handler produces lazily, so no test allocates its size.
type payloadServer struct {
	mu       gosync.Mutex
	endless  bool   // an endless body without a Content-Length
	declared int    // when above zero, announce this Content-Length and send zeros lazily
	body     string // else this
	sent     atomic.Int64
}

func (p *payloadServer) set(f func(*payloadServer)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.endless, p.declared, p.body = false, 0, ""
	f(p)
}

func (p *payloadServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	endless, declared, body := p.endless, p.declared, p.body
	p.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	chunk := []byte(strings.Repeat(" ", 512))
	switch {
	case endless:
		for r.Context().Err() == nil {
			n, err := w.Write(chunk)
			p.sent.Add(int64(n))
			if err != nil {
				return
			}
		}
	case declared > 0:
		w.Header().Set("Content-Length", strconv.Itoa(declared))
		for sent := 0; sent < declared && r.Context().Err() == nil; sent += len(chunk) {
			if _, err := w.Write(chunk[:min(len(chunk), declared-sent)]); err != nil {
				return
			}
		}
	default:
		_, _ = w.Write([]byte(body))
	}
}

func newSource(t *testing.T, maxBytes int64) (*payloadServer, *Fetcher) {
	t.Helper()
	p := &payloadServer{body: smallFlags}
	server := httptest.NewServer(p)
	t.Cleanup(server.Close)
	return p, NewFetcher(sync.SourceConfig{URI: server.URL, TimeoutS: 5, MaxBytes: maxBytes}, logger.NewLogger(nil, false))
}

func TestAnEndlessBodyFailsTheFetchAtTheLimit(t *testing.T) {
	p, f := newSource(t, limit)
	p.set(func(p *payloadServer) { p.endless = true })

	start := time.Now()
	_, err := f.Fetch(context.Background(), "")

	require.ErrorIs(t, err, sync.ErrPayloadTooLarge)
	require.Contains(t, err.Error(), "2048 bytes (maxBytes)")
	require.Contains(t, err.Error(), "at least 2049 bytes")
	require.Contains(t, err.Error(), f.uri, "the error names the source")
	require.Less(t, time.Since(start), 3*time.Second, "the fetch ends at the limit, not at its deadline")
}

func TestADeclaredContentLengthAboveTheLimitFailsBeforeTheBodyIsRead(t *testing.T) {
	p, f := newSource(t, limit)
	p.set(func(p *payloadServer) { p.declared = 100_000 })

	_, err := f.Fetch(context.Background(), "")

	require.ErrorIs(t, err, sync.ErrPayloadTooLarge)
	require.Contains(t, err.Error(), "100000 bytes seen")
	require.NotContains(t, err.Error(), "at least")
}

func TestABodyAtTheLimitIsAccepted(t *testing.T) {
	p, f := newSource(t, limit)
	p.set(func(p *payloadServer) { p.body = smallFlags + strings.Repeat(" ", limit-len(smallFlags)) })
	res, err := f.Fetch(context.Background(), "")
	require.NoError(t, err)
	require.Len(t, res.Data, limit)
}

func TestTheLimitCanBeRaisedOrRemoved(t *testing.T) {
	for name, maxBytes := range map[string]int64{"raised": 4 * limit, "removed": -1} {
		t.Run(name, func(t *testing.T) {
			p, f := newSource(t, maxBytes)
			p.set(func(p *payloadServer) { p.body = smallFlags + strings.Repeat(" ", 2*limit) })
			res, err := f.Fetch(context.Background(), "")
			require.NoError(t, err)
			require.Greater(t, len(res.Data), limit)
		})
	}
}

func TestTheDefaultLimitApplies(t *testing.T) {
	_, f := newSource(t, 0)
	require.Equal(t, sync.DefaultMaxBytes, f.maxBytes)
}

// An oversized payload is a failed fetch for the source: the first fetch keeps it not ready, and a later one keeps
// the flags it has, with the source still ready.
func TestAnOversizedPayloadIsAFailedFetchOfTheSource(t *testing.T) {
	p, f := newSource(t, limit)
	p.set(func(p *payloadServer) { p.endless = true })

	provider := fetching.New(fetching.Options{
		Fetcher: f, Logger: logger.NewLogger(nil, false), Source: "http-source", SourceType: sync.SourceHTTP,
		Interval: 50 * time.Millisecond, Timeout: 3 * time.Second,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	data := make(chan sync.DataSync, 4)
	go func() { done <- provider.Sync(ctx, data) }()
	t.Cleanup(func() { cancel(); <-done })

	require.Never(t, provider.IsReady, 500*time.Millisecond, 20*time.Millisecond, "not ready on a payload above the limit")
	require.Empty(t, data, "nothing is delivered")

	p.set(func(p *payloadServer) { p.body = smallFlags })
	select {
	case got := <-data:
		require.JSONEq(t, smallFlags, got.FlagData)
	case <-time.After(5 * time.Second):
		t.Fatal("the source did not recover when the payload fits")
	}
	require.Eventually(t, provider.IsReady, time.Second, 10*time.Millisecond)

	// the upstream turns hostile: the flags stay and the source stays ready
	p.set(func(p *payloadServer) { p.endless = true })
	require.ErrorIs(t, provider.ReSync(ctx, data), sync.ErrPayloadTooLarge)
	require.Empty(t, data, "no flags are delivered, so the runtime keeps the ones it has")
	require.True(t, provider.IsReady(), "the source stays ready")
}
