package sync

import (
	"errors"
	"fmt"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/secret"
	"io"
	"math"
)

// RecommendedMaxBytes is the limit the documentation recommends for a source: 64 MiB, the bound configformat/flagd
// puts on the expansion of $ref. The largest fixtures of the test harness, the benchmarks and the load test are about
// 150 KiB. No source has it unless it sets maxBytes: released flagd has no limit, and so has a source by default.
const RecommendedMaxBytes int64 = 64 << 20

// NoLimit is the limit of a source that sets no maxBytes, as ReadAllLimited reads it.
const NoLimit int64 = -1

// MaxBytesOf is the limit of a source: its maxBytes when that is positive, NoLimit when it is zero (absent). A negative
// maxBytes is no setting: ValidateMaxBytes rejects it when the source is built, and it counts as no limit here.
func MaxBytesOf(config SourceConfig) int64 {
	if config.MaxBytes <= 0 {
		return NoLimit
	}
	return config.MaxBytes
}

// ValidateMaxBytes rejects a negative maxBytes, which names no size.
func ValidateMaxBytes(config SourceConfig) error {
	if config.MaxBytes < 0 {
		return fmt.Errorf("source %q: maxBytes must not be negative, got %d (zero or absent sets no limit)", secret.SourceName(config.URI), config.MaxBytes)
	}
	return nil
}

// ErrPayloadTooLarge is wrapped by the error of a fetched payload above the limit of its source.
var ErrPayloadTooLarge = errors.New("payload exceeds the size limit")

// PayloadTooLargeError says which limit a payload went over and how many bytes were seen when reading stopped.
type PayloadTooLargeError struct {
	// Limit is the limit in bytes.
	Limit int64
	// Seen is the size in bytes known when reading stopped: the declared size when the source declares one, else the
	// bytes read, which is one above the limit because reading stops there.
	Seen int64
	// AtLeast is true when Seen is a lower bound, not the size of the payload.
	AtLeast bool
}

func (e *PayloadTooLargeError) Error() string {
	seen := fmt.Sprintf("%d bytes", e.Seen)
	if e.AtLeast {
		seen = "at least " + seen
	}
	return fmt.Sprintf("payload exceeds the size limit of %d bytes (maxBytes): %s seen; raise maxBytes of the source if it is legitimate", e.Limit, seen)
}

func (e *PayloadTooLargeError) Unwrap() error { return ErrPayloadTooLarge }

// ReadAllLimited reads r to its end like io.ReadAll, and fails with a *PayloadTooLargeError once more than limit bytes
// are there, without reading further. A negative limit reads without one. declared is the size the source announced,
// or negative when it announced none; one above the limit fails before any byte is read.
func ReadAllLimited(r io.Reader, limit, declared int64) ([]byte, error) {
	if limit < 0 {
		return io.ReadAll(r)
	}
	if declared > limit {
		return nil, &PayloadTooLargeError{Limit: limit, Seen: declared}
	}
	// one byte above the limit is read to tell a payload at the limit from one above it; a limit at the top of int64
	// has no byte above it, so it reads to the end
	read := limit
	if limit < math.MaxInt64 {
		read = limit + 1
	}
	data, err := io.ReadAll(io.LimitReader(r, read))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, &PayloadTooLargeError{Limit: limit, Seen: int64(len(data)), AtLeast: true}
	}
	return data, nil
}
