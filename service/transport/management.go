package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c" //nolint:staticcheck // deprecated package, still functionally correct
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

// healthWatchInterval is how often a Watch stream compares the readiness with what it last sent.
const healthWatchInterval = 100 * time.Millisecond

// readinessHealth is the gRPC health service of the management port. Like the stock health server of released flagd
// it knows the service "" only; any other name is NOT_FOUND on Check and SERVICE_UNKNOWN on Watch. Unlike it, the
// status of "" is what /readyz answers: SERVING when ready reports true, NOT_SERVING otherwise.
type readinessHealth struct {
	grpc_health_v1.UnimplementedHealthServer
	ready func() bool
}

func (h readinessHealth) servingStatus() grpc_health_v1.HealthCheckResponse_ServingStatus {
	if h.ready() {
		return grpc_health_v1.HealthCheckResponse_SERVING
	}
	return grpc_health_v1.HealthCheckResponse_NOT_SERVING
}

func (h readinessHealth) Check(_ context.Context, req *grpc_health_v1.HealthCheckRequest) (*grpc_health_v1.HealthCheckResponse, error) {
	if req.GetService() != "" {
		return nil, status.Error(codes.NotFound, "unknown service")
	}
	return &grpc_health_v1.HealthCheckResponse{Status: h.servingStatus()}, nil
}

func (h readinessHealth) Watch(req *grpc_health_v1.HealthCheckRequest, stream grpc_health_v1.Health_WatchServer) error {
	if req.GetService() != "" {
		return stream.Send(&grpc_health_v1.HealthCheckResponse{Status: grpc_health_v1.HealthCheckResponse_SERVICE_UNKNOWN})
	}
	last := h.servingStatus()
	if err := stream.Send(&grpc_health_v1.HealthCheckResponse{Status: last}); err != nil {
		return status.Error(codes.Canceled, "stream has ended")
	}
	ticker := time.NewTicker(healthWatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stream.Context().Done():
			return status.Error(codes.Canceled, "stream has ended")
		case <-ticker.C:
			if now := h.servingStatus(); now != last {
				last = now
				if err := stream.Send(&grpc_health_v1.HealthCheckResponse{Status: now}); err != nil {
					return status.Error(codes.Canceled, "stream has ended")
				}
			}
		}
	}
}

// NewManagementServer returns the server of the management port: /healthz, /readyz, /metrics and the gRPC health
// service. ready decides /readyz and the status of the gRPC health service alike; a nil metrics handler answers /metrics with 404.
func NewManagementServer(port uint16, ready func() bool, metrics http.Handler) *http.Server {
	srv := grpc.NewServer()
	grpc_health_v1.RegisterHealthServer(srv, readinessHealth{ready: ready})

	mux := http.NewServeMux()
	mux.Handle("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	mux.Handle("/readyz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if ready() {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusPreconditionFailed)
		}
	}))
	if metrics != nil {
		mux.Handle("/metrics", metrics)
	}

	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		// if this is 'application/grpc' and HTTP2, handle with gRPC, otherwise HTTP.
		if request.ProtoMajor == 2 && strings.HasPrefix(request.Header.Get("Content-Type"), "application/grpc") {
			srv.ServeHTTP(writer, request)
		} else {
			mux.ServeHTTP(writer, request)
		}
	})

	return &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		ReadHeaderTimeout: 3 * time.Second,
		// slowloris/slow-client DoS protection; safe for server streams
		ReadTimeout: 5 * time.Second,
		// h2c carries plaintext HTTP/2 for the gRPC health service
		//nolint:staticcheck // the deprecated package still works; setting Protocols on the server would need more refactoring
		Handler: h2c.NewHandler(handler, &http2.Server{}),
	}
}
