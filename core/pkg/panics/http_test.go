package panics_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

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
