package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/panics"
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
// it knows the service "" only; any other name is NOT_FOUND on Check and SERVICE_UNKNOWN on Watch, and that Watch
// stays open. Unlike it, the status of "" is what /readyz answers: SERVING when ready reports true, NOT_SERVING
// otherwise. Watch polls ready every healthWatchInterval.
type readinessHealth struct {
	grpc_health_v1.UnimplementedHealthServer
	ready func() bool

	mu       sync.Mutex
	draining chan struct{}
	watchers sync.WaitGroup
}

func (h *readinessHealth) servingStatus() grpc_health_v1.HealthCheckResponse_ServingStatus {
	if h.ready() {
		return grpc_health_v1.HealthCheckResponse_SERVING
	}
	return grpc_health_v1.HealthCheckResponse_NOT_SERVING
}

func (h *readinessHealth) Check(_ context.Context, req *grpc_health_v1.HealthCheckRequest) (*grpc_health_v1.HealthCheckResponse, error) {
	if req.GetService() != "" {
		return nil, status.Error(codes.NotFound, "unknown service")
	}
	return &grpc_health_v1.HealthCheckResponse{Status: h.servingStatus()}, nil
}

// enter registers a Watch; it reports false once the server drains.
func (h *readinessHealth) enter() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	select {
	case <-h.draining:
		return false
	default:
		h.watchers.Add(1)
		return true
	}
}

func (h *readinessHealth) Watch(req *grpc_health_v1.HealthCheckRequest, stream grpc_health_v1.Health_WatchServer) error {
	if !h.enter() {
		return status.Error(codes.Unavailable, "shutting down")
	}
	defer h.watchers.Done()
	ended := status.Error(codes.Canceled, "stream has ended")

	if req.GetService() != "" {
		if err := stream.Send(&grpc_health_v1.HealthCheckResponse{Status: grpc_health_v1.HealthCheckResponse_SERVICE_UNKNOWN}); err != nil {
			return ended
		}
		select {
		case <-stream.Context().Done():
			return ended
		case <-h.draining:
			return nil
		}
	}

	send := func(s grpc_health_v1.HealthCheckResponse_ServingStatus) error {
		return stream.Send(&grpc_health_v1.HealthCheckResponse{Status: s})
	}
	last := h.servingStatus()
	if send(last) != nil {
		return ended
	}
	ticker := time.NewTicker(healthWatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stream.Context().Done():
			return ended
		case <-h.draining:
			// the last word of a stopping server, whatever the poll saw
			if last != grpc_health_v1.HealthCheckResponse_NOT_SERVING {
				_ = send(grpc_health_v1.HealthCheckResponse_NOT_SERVING)
			}
			return nil
		case <-ticker.C:
			if now := h.servingStatus(); now != last {
				last = now
				if send(now) != nil {
					return ended
				}
			}
		}
	}
}

// drain sends every open Watch a final NOT_SERVING and ends its stream, waiting for them until ctx ends. A stream
// that opens afterwards is refused. http.Server.Shutdown does not track the hijacked h2c connections the streams
// run on, so a caller that stops the server drains first.
func (h *readinessHealth) drain(ctx context.Context) error {
	h.mu.Lock()
	select {
	case <-h.draining:
	default:
		close(h.draining)
	}
	h.mu.Unlock()

	done := make(chan struct{})
	go func() { h.watchers.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// NewManagementServer returns the server of the management port: /healthz, /readyz, /metrics and the gRPC health
// service. ready decides /readyz and the status of the gRPC health service alike; a nil metrics handler answers /metrics with 404.
func NewManagementServer(port uint16, ready func() bool, metrics http.Handler, opts ...ManagementOption) *http.Server {
	server, _ := NewDrainableManagementServer(port, ready, metrics, opts...)
	return server
}

// ManagementOption configures a management server.
type ManagementOption func(*managementOptions)

type managementOptions struct {
	logger  *logger.Logger
	counter *panics.Counter
}

// WithPanics has the server recover a panic of one of its handlers, log it and count it (see panics.HTTP), and write
// the errors of net/http through log with URIs redacted.
func WithPanics(log *logger.Logger, counter *panics.Counter) ManagementOption {
	return func(o *managementOptions) { o.logger, o.counter = log, counter }
}

// NewDrainableManagementServer is NewManagementServer and the function that ends the open gRPC health Watch streams
// with a final NOT_SERVING; call it before Shutdown, which does not wait for those streams. The server's own
// Shutdown also ends them, without the wait.
func NewDrainableManagementServer(port uint16, ready func() bool, metrics http.Handler, opts ...ManagementOption) (*http.Server, func(context.Context) error) {
	var o managementOptions
	for _, opt := range opts {
		opt(&o)
	}
	srv := grpc.NewServer()
	health := &readinessHealth{ready: ready, draining: make(chan struct{})}
	grpc_health_v1.RegisterHealthServer(srv, health)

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

	var served http.Handler = handler
	if o.logger != nil {
		served = panics.HTTP(handler, o.logger, o.counter)
	}
	server := &http.Server{
		ErrorLog:          panics.ErrorLog(o.logger),
		Addr:              fmt.Sprintf(":%d", port),
		ReadHeaderTimeout: 3 * time.Second,
		// slowloris/slow-client DoS protection; safe for server streams
		ReadTimeout: 5 * time.Second,
		// h2c carries plaintext HTTP/2 for the gRPC health service
		//nolint:staticcheck // the deprecated package still works; setting Protocols on the server would need more refactoring
		Handler: h2c.NewHandler(served, &http2.Server{}),
	}
	server.RegisterOnShutdown(func() { _ = health.drain(context.Background()) })
	return server, health.drain
}
