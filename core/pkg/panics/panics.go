// Package panics contains a panic of a component the runtime calls: a configuration format, an event sink, a fetch
// trigger. The panic becomes an error that carries its stack, and a counter records it.
package panics

import (
	"context"
	"fmt"
	"regexp"
	"runtime/debug"
	gosync "sync"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/telemetry"
)

// Metric counts the panics the runtime contained, with the attribute component.
const Metric = "feature_flag.flagd.panics_recovered"

// Components that are contained.
const (
	EventSink    = "event_sink"
	FetchTrigger = "fetch_trigger"
	Fetcher      = "fetcher"
)

// Error is a panic that was recovered.
type Error struct {
	Value any
	Stack []byte
}

// Error does not carry the panic value: a value may hold a source URI with credentials.
func (e *Error) Error() string { return "panic: " + e.Describe() }

// Describe is the type of the panic value and its message with every URI reduced to scheme, host and path (no
// userinfo, query or fragment). A secret that is not part of a URI cannot be found, so a component must not put one
// in a panic.
func (e *Error) Describe() string {
	return fmt.Sprintf("%T: %s", e.Value, Redact(fmt.Sprint(e.Value)))
}

var uriPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://[^\s"'<>]+`)

// Redact reduces every URI in text with sync.SanitizeURI; one that does not parse becomes "<uri>".
func Redact(text string) string {
	return uriPattern.ReplaceAllStringFunc(text, func(raw string) string {
		if clean := sync.SanitizeURI(raw); clean != "" {
			return clean
		}
		return "<uri>"
	})
}

// Throttle lets a panic that repeats be logged in full once, then as one line per interval with the count.
type Throttle struct {
	Interval time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu         gosync.Mutex
	last       time.Time
	logged     bool
	suppressed int
}

// Hit records a panic. It reports whether to log it, and how many panics since the last log line were left out;
// the first panic is logged in full (first), later ones as a count.
func (t *Throttle) Hit() (log, first bool, suppressed int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now
	if t.Now != nil {
		now = t.Now
	}
	switch {
	case !t.logged:
		t.logged, t.last = true, now()
		return true, true, 0
	case now().Sub(t.last) >= t.Interval:
		t.last = now()
		n := t.suppressed
		t.suppressed = 0
		return true, false, n
	}
	t.suppressed++
	return false, false, 0
}

// Run calls fn and returns its error. A panic of fn is returned as an *Error with the stack at the panic.
func Run(fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = &Error{Value: v, Stack: debug.Stack()}
		}
	}()
	return fn()
}

// Counter counts contained panics. A nil Counter counts nothing.
type Counter struct{ c telemetry.Int64Counter }

// NewCounter creates the counter on meter.
func NewCounter(meter telemetry.Meter) *Counter {
	return &Counter{c: meter.Int64Counter(Metric,
		telemetry.WithDescription("Panics of components that the runtime contained"), telemetry.WithUnit("{panic}"))}
}

// HTTPCounter is the counter for the servers of a telemetry provider; a nil provider counts nothing.
func HTTPCounter(p telemetry.Provider) *Counter {
	if p == nil {
		return nil
	}
	return NewCounter(p.Meter("flagd.http"))
}

// Add counts one panic of component.
func (c *Counter) Add(component string) {
	if c == nil {
		return
	}
	c.c.Add(context.Background(), 1, telemetry.String("component", component))
}
