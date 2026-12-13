package panics

import (
	"fmt"
	stdlog "log"
	"net/http"
	"runtime/debug"
	"strings"
	gosync "sync"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
)

// HTTPHandler is the component of the panics a request handler raised.
const HTTPHandler = "http_handler"

// handlerLogInterval is how often a handler that keeps panicking is logged.
const handlerLogInterval = time.Minute

// HTTP recovers a panic of next, so that one request fails and the process, the listener and the other requests
// go on: net/http does the same, but logs the raw panic value to the server's error log. The wrapper logs the
// first panic with its stack and then one line a minute with the count, all through log with URIs redacted, counts
// every panic in counter, and answers 500 without the panic text. When the response has started it cannot be
// answered, so the panic is raised again as http.ErrAbortHandler, which ends the request or stream without a log.
//
// Handlers share state with other requests only through what the handler itself guards; the wrapper does not look
// at it. A goroutine a handler starts is not covered.
func HTTP(next http.Handler, log *logger.Logger, counter *Counter) http.Handler {
	if log == nil {
		log = logger.NewLogger(nil, false)
	}
	g := &httpGuard{next: next, log: log, counter: counter, throttle: &Throttle{Interval: handlerLogInterval}}
	g.pool.New = func() any { return new(trackedWriter) }
	return g
}

// httpGuard is the handler HTTP returns. Its writers come from a pool, so that a request costs no allocation.
type httpGuard struct {
	next     http.Handler
	log      *logger.Logger
	counter  *Counter
	throttle *Throttle
	pool     gosync.Pool
}

func (g *httpGuard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tracked := g.pool.Get().(*trackedWriter)
	tracked.ResponseWriter, tracked.started = w, false
	defer func() {
		started := tracked.started
		tracked.ResponseWriter = nil
		g.pool.Put(tracked)
		v := recover()
		if v == nil {
			return
		}
		if v == http.ErrAbortHandler {
			panic(v)
		}
		panicked := &Error{Value: v, Stack: debug.Stack()}
		g.counter.Add(HTTPHandler)
		LogRepeated(g.log, g.throttle, panicked, fmt.Sprintf("a handler of %s %s panicked", r.Method, r.URL.Path))
		if started {
			panic(http.ErrAbortHandler)
		}
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}()
	g.next.ServeHTTP(tracked, r)
}

// LogRepeated logs the first panic in full, then one line per interval with the count.
func LogRepeated(log *logger.Logger, t *Throttle, e *Error, what string) {
	logIt, first, suppressed := t.Hit()
	switch {
	case !logIt:
	case first:
		log.Error(fmt.Sprintf("%s: %s\n%s", what, e.Describe(), e.Stack))
	default:
		log.Error(fmt.Sprintf("%s again, %d more times since the last line: %s", what, suppressed, e.Describe()))
	}
}

// ErrorLog is the error log of an http.Server that writes through log, with URIs redacted: net/http reports a panic
// of a handler that the server recovers itself, and other errors, with the raw values.
//
// A nil log gives a nil error log, which is net/http's default (standard error).
func ErrorLog(log *logger.Logger) *stdlog.Logger {
	if log == nil {
		return nil
	}
	return stdlog.New(errorLogWriter{log}, "", 0)
}

type errorLogWriter struct{ log *logger.Logger }

func (w errorLogWriter) Write(p []byte) (int, error) {
	w.log.Error(Redact(strings.TrimSpace(string(p))))
	return len(p), nil
}

// trackedWriter notes whether the response has started, and keeps the optional interfaces streams need.
type trackedWriter struct {
	http.ResponseWriter
	started bool
}

func (t *trackedWriter) WriteHeader(code int) {
	t.started = true
	t.ResponseWriter.WriteHeader(code)
}

func (t *trackedWriter) Write(b []byte) (int, error) {
	t.started = true
	return t.ResponseWriter.Write(b)
}

func (t *trackedWriter) Flush() {
	t.started = true
	http.NewResponseController(t.ResponseWriter).Flush() //nolint:errcheck // a writer that cannot flush ignores it
}

// Unwrap lets http.ResponseController reach the underlying writer (Hijack, deadlines, full duplex).
func (t *trackedWriter) Unwrap() http.ResponseWriter { return t.ResponseWriter }
