package blobfetch

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/stretchr/testify/require"
)

// endlessStore holds an object that never ends and produces its bytes on demand.
type endlessStore struct {
	size int64 // announced size, negative for none
	read int64
}

func (s *endlessStore) Identity(context.Context) (string, time.Time, error) {
	return "etag", time.Time{}, nil
}

func (s *endlessStore) Read(context.Context) (io.ReadCloser, string, int64, error) {
	return io.NopCloser(readerFunc(func(p []byte) (int, error) { s.read += int64(len(p)); return len(p), nil })), "", s.size, nil
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestAnObjectAboveTheLimitFailsTheFetch(t *testing.T) {
	for name, size := range map[string]int64{"without a size": -1, "with a size": 1 << 40} {
		t.Run(name, func(t *testing.T) {
			store := &endlessStore{size: size}
			f := New("mock", "mock://bucket", "flags.json", store, logger.NewLogger(nil, false)).WithMaxBytes(1024)
			_, err := f.Fetch(context.Background(), "")
			require.ErrorIs(t, err, sync.ErrPayloadTooLarge)
			require.Contains(t, err.Error(), "mock://bucket")
			require.Contains(t, err.Error(), "1024 bytes (maxBytes)")
			require.LessOrEqual(t, store.read, int64(1024+512*1024), "the object is not read past the limit")
		})
	}
}

func TestTheFactoryAppliesTheLimitOfTheSource(t *testing.T) {
	store := &fakeStore{}
	store.set("etag-1", flagsA)
	create := func(maxBytes int64) *Fetcher {
		f, err := factoryOf(store).CreateFetcher(sync.Settings{
			Source: sync.SourceConfig{URI: sourceURI, MaxBytes: maxBytes}, Logger: logger.NewLogger(nil, false),
		})
		require.NoError(t, err)
		return f.(*Fetcher)
	}
	require.Equal(t, sync.NoLimit, create(0).maxBytes, "a source without maxBytes has no limit, as in released flagd")
	require.EqualValues(t, 10, create(10).maxBytes)

	_, err := create(int64(len(flagsA)-1)).Fetch(context.Background(), "")
	require.ErrorIs(t, err, sync.ErrPayloadTooLarge)
	res, err := create(int64(len(flagsA))).Fetch(context.Background(), "")
	require.NoError(t, err)
	require.Equal(t, flagsA, string(res.Data))
}
