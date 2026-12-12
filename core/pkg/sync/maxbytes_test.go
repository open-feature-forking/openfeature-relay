package sync_test

import (
	"errors"
	"io"
	"math"
	"runtime"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/stretchr/testify/require"
)

// endless produces bytes on demand, never ends, and counts what was read.
type endless struct{ read int64 }

func (e *endless) Read(p []byte) (int, error) {
	e.read += int64(len(p))
	return len(p), nil
}

func TestMaxBytesIsOptIn(t *testing.T) {
	require.EqualValues(t, 64<<20, sync.RecommendedMaxBytes)
	require.Equal(t, sync.NoLimit, sync.MaxBytesOf(sync.SourceConfig{}), "a source without maxBytes has no limit")
	require.EqualValues(t, 1<<30, sync.MaxBytesOf(sync.SourceConfig{MaxBytes: 1 << 30}))
	require.NoError(t, sync.ValidateMaxBytes(sync.SourceConfig{}))
	require.NoError(t, sync.ValidateMaxBytes(sync.SourceConfig{MaxBytes: 1}))
	err := sync.ValidateMaxBytes(sync.SourceConfig{URI: "https://x.example", MaxBytes: -1})
	require.ErrorContains(t, err, "https://x.example")
	require.ErrorContains(t, err, "maxBytes must not be negative")
}

func TestAMaxInt64LimitReadsTheWholePayload(t *testing.T) {
	data, err := sync.ReadAllLimited(io.LimitReader(&endless{}, 1<<16), math.MaxInt64, -1)
	require.NoError(t, err)
	require.Len(t, data, 1<<16, "the limit plus one must not overflow into an empty read")

}

func TestReadAllLimitedStopsAnEndlessBodyJustAboveTheLimit(t *testing.T) {
	src := &endless{}
	_, err := sync.ReadAllLimited(src, 4096, -1)

	var tooLarge *sync.PayloadTooLargeError
	require.ErrorAs(t, err, &tooLarge)
	require.ErrorIs(t, err, sync.ErrPayloadTooLarge)
	require.EqualValues(t, 4096, tooLarge.Limit)
	require.EqualValues(t, 4097, tooLarge.Seen)
	require.True(t, tooLarge.AtLeast)
	require.Contains(t, err.Error(), "4096 bytes (maxBytes)")
	require.Contains(t, err.Error(), "at least 4097 bytes")
	require.LessOrEqual(t, src.read, int64(4097+512), "reading stops at the limit; it does not drain the body")
}

func TestReadAllLimitedBelowAndAtTheLimit(t *testing.T) {
	for _, size := range []int{0, 10, 4096} {
		data, err := sync.ReadAllLimited(io.LimitReader(&endless{}, int64(size)), 4096, -1)
		require.NoError(t, err)
		require.Len(t, data, size)
	}
}

func TestReadAllLimitedTrustsADeclaredSizeBeforeReading(t *testing.T) {
	src := &endless{}
	_, err := sync.ReadAllLimited(src, 4096, 10_000)
	var tooLarge *sync.PayloadTooLargeError
	require.True(t, errors.As(err, &tooLarge))
	require.EqualValues(t, 10_000, tooLarge.Seen)
	require.False(t, tooLarge.AtLeast)
	require.Zero(t, src.read, "a declared size above the limit is refused without reading")
}

func TestReadAllLimitedWithoutALimit(t *testing.T) {
	data, err := sync.ReadAllLimited(io.LimitReader(&endless{}, 1<<20), -1, -1)
	require.NoError(t, err)
	require.Len(t, data, 1<<20)
}

func TestReadAllLimitedKeepsReadErrors(t *testing.T) {
	boom := errors.New("boom")
	_, err := sync.ReadAllLimited(io.MultiReader(io.LimitReader(&endless{}, 10), errReader{boom}), 4096, -1)
	require.ErrorIs(t, err, boom)
	require.NotErrorIs(t, err, sync.ErrPayloadTooLarge)
	runtime.GC()
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
