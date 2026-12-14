//go:build unix

package runtime

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/runtime/internal/officialset"
	"github.com/open-feature-forking/openfeature-relay/runtime/internal/porttest"
	"github.com/stretchr/testify/require"
)

// TestNoopWhenOmitted: a distribution that selects no telemetry provider serves its endpoints, and answers /metrics
// with 404, since the noop telemetry provider serves no metrics.
func TestNoopWhenOmitted(t *testing.T) {
	p := newPorts(t)
	startRuntime(t, characterizedConfig(t, p))

	resp, err := http.Post( //nolint:gosec,noctx // local test endpoint
		fmt.Sprintf("http://127.0.0.1:%d/ofrep/v1/evaluate/flags/f1", p.ofrep), "application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.Contains(t, string(body), `"value":true`)

	metrics, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/metrics", p.management)) //nolint:gosec,noctx // local test endpoint
	require.NoError(t, err)
	require.NoError(t, metrics.Body.Close())
	require.Equal(t, http.StatusNotFound, metrics.StatusCode)
}

// TestStartRuntimeWaitsForEveryListener pins the helper, not the product: /readyz does not wait for the endpoints to
// listen (listen_seam_test.go), so startRuntime waits for them itself. With OFREP's listener held back, a request that
// follows startRuntime is still answered.
func TestStartRuntimeWaitsForEveryListener(t *testing.T) {
	p := newPorts(t)
	components := officialset.Components()
	components.Telemetry = nil
	components.Listen = func(network, address string) (net.Listener, error) {
		if strings.HasSuffix(address, fmt.Sprintf(":%d", p.ofrep)) {
			time.Sleep(500 * time.Millisecond)
		}
		return porttest.Listen(network, address)
	}
	startRuntimeWith(t, characterizedConfig(t, p), components)

	resp, err := http.Post( //nolint:gosec,noctx // local test endpoint
		fmt.Sprintf("http://127.0.0.1:%d/ofrep/v1/evaluate/flags/f1", p.ofrep), "application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
}
