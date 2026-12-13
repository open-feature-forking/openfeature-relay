package panics_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/panics"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func observed() (*logger.Logger, *observer.ObservedLogs) {
	core, logs := observer.New(zapcore.DebugLevel)
	return logger.NewLogger(zap.New(core), false), logs
}

func TestHTTPAnswers500WithoutThePanicTextAndLogsOneRedactedLine(t *testing.T) {
	log, logs := observed()
	h := panics.HTTP(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("GET " + secretURI + " failed")
	}), log, nil)

	for range 3 {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.NotContains(t, rec.Body.String(), "SECRET")
		require.NotContains(t, rec.Body.String(), "failed")
	}
	entries := logs.All()
	require.Len(t, entries, 1, "the first panic in full; the repeats within the interval are not logged again")
	require.Contains(t, entries[0].Message, "http_test.go", "with its stack")
	require.NotContains(t, entries[0].Message, "pw-SECRET")
	require.NotContains(t, entries[0].Message, "TOKSECRET")
}

func TestHTTPAbortsARequestThatHasStarted(t *testing.T) {
	log, logs := observed()
	h := panics.HTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		panic("late")
	}), log, nil)
	require.PanicsWithValue(t, http.ErrAbortHandler, func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	})
	require.Len(t, logs.All(), 1)

	abort := panics.HTTP(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }), log, nil)
	require.PanicsWithValue(t, http.ErrAbortHandler, func() {
		abort.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	})
	require.Len(t, logs.All(), 1, "an abort the handler asked for is not a panic to report")
}

func TestHTTPKeepsFlush(t *testing.T) {
	flushed := false
	h := panics.HTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, ok := w.(http.Flusher)
		require.True(t, ok)
		w.(http.Flusher).Flush()
		flushed = true
	}), nil, nil)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	require.True(t, flushed)
}

func TestErrorLogRedacts(t *testing.T) {
	log, logs := observed()
	panics.ErrorLog(log).Printf("http: panic serving 127.0.0.1:1: GET %s\ngoroutine 1", secretURI)
	require.Len(t, logs.All(), 1)
	require.NotContains(t, logs.All()[0].Message, "SECRET")
	require.Contains(t, logs.All()[0].Message, "https://host.example/flags")
}

// The wrapper allocates nothing per request: the evaluation path is hot.
func TestHTTPAllocatesNothingPerRequest(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	wrapped := panics.HTTP(inner, nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	w := &discard{}

	bare := testing.AllocsPerRun(200, func() { inner.ServeHTTP(w, req) })
	with := testing.AllocsPerRun(200, func() { wrapped.ServeHTTP(w, req) })
	require.Equal(t, bare, with, "allocations per request, without and with the wrapper")
}

type discard struct{ h http.Header }

func (d *discard) Header() http.Header {
	if d.h == nil {
		d.h = http.Header{}
	}
	return d.h
}
func (*discard) Write(b []byte) (int, error) { return len(b), nil }
func (*discard) WriteHeader(int)             {}

// A stream keeps flushing through the wrapper, and a panic after the first flush ends the stream.
func TestHTTPStreamsFlushThroughTheWrapper(t *testing.T) {
	log, logs := observed()
	release := make(chan struct{})
	h := panics.HTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte("data: 1\n\n"))
		w.(http.Flusher).Flush()
		<-release
		panic("mid-stream")
	}), log, nil)
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer resp.Body.Close()
	buf := make([]byte, 9)
	_, err = io.ReadFull(resp.Body, buf)
	require.NoError(t, err, "the event arrives before the handler ends")
	require.Equal(t, "data: 1\n\n", string(buf))
	close(release)
	_, err = io.ReadAll(resp.Body)
	require.Error(t, err, "a panic after the response started aborts the stream")
	require.Eventually(t, func() bool { return len(logs.All()) == 1 }, 3*time.Second, time.Millisecond)
}
