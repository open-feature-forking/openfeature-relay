package sync

import (
	"errors"
	"fmt"
	"io"
)

// DefaultMaxBytes is the limit on a fetched flag configuration when the source sets no maxBytes: 64 MiB, the bound
// configformat/flagd puts on the expansion of $ref. The largest fixtures of the test harness, the benchmarks and the
// load test are about 150 KiB, so no realistic configuration reaches it.
const DefaultMaxBytes int64 = 64 << 20

// MaxBytesOf is the limit of a source: its maxBytes, DefaultMaxBytes when that is zero, and no limit (a negative
// result) when it is negative.
func MaxBytesOf(config SourceConfig) int64 {
	if config.MaxBytes == 0 {
		return DefaultMaxBytes
	}
	return config.MaxBytes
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
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, &PayloadTooLargeError{Limit: limit, Seen: int64(len(data)), AtLeast: true}
	}
	return data, nil
}
