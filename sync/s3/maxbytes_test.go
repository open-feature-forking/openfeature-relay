package s3

import (
	"context"
	"strings"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync/blobfetch"
	"github.com/stretchr/testify/require"
)

func TestAnObjectAboveTheLimitFailsTheFetchAndItsLimitCanBeRaised(t *testing.T) {
	s, options := startStub(t)
	uri := "s3://bucket/dir/flags.json" + options
	big := flagsA + strings.Repeat(" ", 4096)
	s.set(big)
	ctx := context.Background()

	limited := newFetcherWith(t, uri, 1024)
	require.NoError(t, limited.Init(ctx))
	_, err := limited.Fetch(ctx, "")
	require.ErrorIs(t, err, sync.ErrPayloadTooLarge)
	require.Contains(t, err.Error(), "1024 bytes (maxBytes)")

	raised := newFetcherWith(t, uri, 8192)
	res, err := raised.Fetch(ctx, "")
	require.NoError(t, err)
	require.Equal(t, big, string(res.Data))
}

func newFetcherWith(t *testing.T, uri string, maxBytes int64) *blobfetch.Fetcher {
	t.Helper()
	f, err := NewFactory().CreateFetcher(sync.Settings{
		Source: sync.SourceConfig{URI: uri, MaxBytes: maxBytes}, Logger: logger.NewLogger(nil, false),
	})
	require.NoError(t, err)
	return f.(*blobfetch.Fetcher)
}
