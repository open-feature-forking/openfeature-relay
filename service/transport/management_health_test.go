package service_test

import (
	"context"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/service/transport"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

// healthClient serves the management port on a loopback listener and returns a gRPC health client and /readyz's status.
func healthClient(t *testing.T, ready func() bool) (grpc_health_v1.HealthClient, func() int) {
	t.Helper()
	srv := service.NewManagementServer(0, ready, nil)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { _ = srv.Close() })

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	readyz := func() int {
		resp, err := http.Get("http://" + lis.Addr().String() + "/readyz") //nolint:noctx // local test endpoint
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}
	return grpc_health_v1.NewHealthClient(conn), readyz
}

func check(t *testing.T, c grpc_health_v1.HealthClient, svc string) grpc_health_v1.HealthCheckResponse_ServingStatus {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := c.Check(ctx, &grpc_health_v1.HealthCheckRequest{Service: svc})
	require.NoError(t, err)
	return resp.GetStatus()
}

// TestGRPCHealthFollowsReadiness: Check and Watch answer what /readyz answers, before the first load, after it
// and once shutdown begins (the runtime's ready function turns false then).
func TestGRPCHealthFollowsReadiness(t *testing.T) {
	var ready atomic.Bool
	c, readyz := healthClient(t, ready.Load)

	// before the first load
	require.Equal(t, http.StatusPreconditionFailed, readyz())
	require.Equal(t, grpc_health_v1.HealthCheckResponse_NOT_SERVING, check(t, c, ""))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	watch, err := c.Watch(ctx, &grpc_health_v1.HealthCheckRequest{})
	require.NoError(t, err)
	next := func() grpc_health_v1.HealthCheckResponse_ServingStatus {
		resp, err := watch.Recv()
		require.NoError(t, err)
		return resp.GetStatus()
	}
	require.Equal(t, grpc_health_v1.HealthCheckResponse_NOT_SERVING, next())

	// after the first load
	ready.Store(true)
	require.Equal(t, http.StatusOK, readyz())
	require.Equal(t, grpc_health_v1.HealthCheckResponse_SERVING, check(t, c, ""))
	require.Equal(t, grpc_health_v1.HealthCheckResponse_SERVING, next())

	// shutdown begins
	ready.Store(false)
	require.Equal(t, http.StatusPreconditionFailed, readyz())
	require.Equal(t, grpc_health_v1.HealthCheckResponse_NOT_SERVING, check(t, c, ""))
	require.Equal(t, grpc_health_v1.HealthCheckResponse_NOT_SERVING, next())
}

// TestGRPCHealthUnknownService keeps what released flagd answers for a service name: only "" is registered.
func TestGRPCHealthUnknownService(t *testing.T) {
	c, _ := healthClient(t, func() bool { return true })
	_, err := c.Check(context.Background(), &grpc_health_v1.HealthCheckRequest{Service: "flagd.evaluation.v1.Service"})
	require.Equal(t, codes.NotFound, status.Code(err))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	watch, err := c.Watch(ctx, &grpc_health_v1.HealthCheckRequest{Service: "flagd.evaluation.v1.Service"})
	require.NoError(t, err)
	resp, err := watch.Recv()
	require.NoError(t, err)
	require.Equal(t, grpc_health_v1.HealthCheckResponse_SERVICE_UNKNOWN, resp.GetStatus())
}
