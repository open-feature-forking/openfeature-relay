package service_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	service "github.com/open-feature-forking/openfeature-relay/service/transport"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// A handler of the management port that panics fails its request with 500 and no panic text, once in the log and
// redacted; the next request is served.
func TestManagementPanicIsOneRedactedLogLine(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	metrics := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("scrape https://user:pw-SECRET@host.example/m?token=TOKSECRET")
	})
	srv := service.NewManagementServer(0, func() bool { return true }, metrics, service.WithPanics(logger.NewLogger(zap.New(core), false), nil))
	require.NotNil(t, srv.ErrorLog)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/metrics")
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	resp, err = http.Get(ts.URL + "/healthz")
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, logs.All(), 1)
	require.NotContains(t, logs.All()[0].Message, "SECRET")
}
