package ofrep

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/events"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/panics"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/service"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/telemetry"
	"github.com/open-feature-forking/openfeature-relay/service/ofrep/sse"
	compressmw "github.com/open-feature-forking/openfeature-relay/service/transport/middleware/compress"
	corsmw "github.com/open-feature-forking/openfeature-relay/service/transport/middleware/cors"
	"golang.org/x/sync/errgroup"
)

// ssePath is the endpoint OFREP clients subscribe to for change notifications (ADR-0008).
const ssePath = "/ofrep/v1/sse"

type IOfrepService interface {
	// Start the OFREP service with context for shutdown
	Start(context.Context) error
}

type SvcConfiguration struct {
	Logger                *logger.Logger
	Port                  uint16
	ServiceName           string
	Telemetry             telemetry.Provider
	MaxRequestBodyBytes   int64
	MaxRequestHeaderBytes int64

	// SSE (ADR-0008) settings
	SSEEnabled            bool
	SSEInactivityDelaySec int
	SSEPublicURL          string

	// Bus carries the configuration change events the event stream announces; Formats are the configuration formats
	// whose document versions its validators come from.
	Bus     *events.Bus
	Formats []string

	// HTTPMiddleware wraps the routes after CORS and before the router. Nil means none.
	HTTPMiddleware func(http.Handler) http.Handler
	// Listen opens the service's listener; nil means net.Listen.
	Listen service.ListenFunc
}

// idleTimeout only bounds connections holding no request, so it can be generous.
const idleTimeout = 5 * time.Minute

type Service struct {
	logger *logger.Logger
	port   uint16
	server *http.Server
	sse    *sse.Service
	listen service.ListenFunc
}

func NewOfrepService(
	evaluator evaluator.IResolver, flagStore store.IStore, origins []string, cfg SvcConfiguration, contextValues map[string]any, headerToContextKeyMappings map[string]string,
) (*Service, error) {
	corsMiddleware := corsmw.New(origins)

	// SSE requires a flag store to watch; without one we cannot serve or advertise it, so treat
	// a missing store as SSE disabled rather than crashing later in the tracker goroutine.
	sseEnabled := cfg.SSEEnabled
	documentStore, isStore := flagStore.(*store.Store)
	if sseEnabled && (flagStore == nil || !isStore || documentStore == nil) {
		cfg.Logger.Warn("OFREP SSE requested but no document store was provided; disabling SSE")
		sseEnabled = false
	}

	var sseService *sse.Service
	sseCfg := SSEConfig{
		Enabled:            sseEnabled,
		InactivityDelaySec: cfg.SSEInactivityDelaySec,
		PublicURL:          cfg.SSEPublicURL,
	}
	if sseEnabled {
		sseService = sse.New(documentStore, sse.Config{Logger: cfg.Logger, Bus: cfg.Bus, Formats: cfg.Formats})
		sseCfg.Versioner = sseService.Tracker()
	}

	// Compression is handed to the evaluate routes rather than wrapped around the whole mux: the
	// SSE stream registered below must stay uncompressed so each event reaches the client as it is
	// flushed, and the per-route metrics middleware should see the compressed byte count.
	compression, err := compressmw.New()
	if err != nil {
		return nil, err
	}

	ofrepHandler := NewOfrepHandler(
		cfg.Logger,
		evaluator,
		contextValues,
		headerToContextKeyMappings,
		cfg.Telemetry,
		cfg.ServiceName,
		sseCfg,
		compression,
	)

	// Route the long-lived SSE stream separately from the request/response evaluate routes so
	// the request-body limit is not applied to the stream. Everything else falls through to the
	// existing OFREP handler.
	mux := http.NewServeMux()
	var evaluateHandler = ofrepHandler
	if cfg.MaxRequestBodyBytes > 0 {
		evaluateHandler = http.MaxBytesHandler(evaluateHandler, cfg.MaxRequestBodyBytes)
	}
	if sseService != nil {
		sseService.Register(mux, ssePath)
	}
	mux.Handle("/", evaluateHandler)

	h := panics.HTTP(mux, cfg.Logger, panics.HTTPCounter(cfg.Telemetry))
	if cfg.HTTPMiddleware != nil {
		h = cfg.HTTPMiddleware(h)
	}
	h = corsMiddleware.Handler(h)

	server := http.Server{
		ErrorLog:          panics.ErrorLog(cfg.Logger),
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           h,
		ReadHeaderTimeout: 3 * time.Second,
		// slowloris/slow-client DoS protection; safe for server streams
		ReadTimeout: 5 * time.Second,
		// Otherwise ReadTimeout also ends idle keep-alive connections (#370).
		IdleTimeout:    idleTimeout,
		MaxHeaderBytes: int(cfg.MaxRequestHeaderBytes),
	}

	return &Service{
		logger: cfg.Logger,
		port:   cfg.Port,
		server: &server,
		sse:    sseService,
		listen: cfg.Listen,
	}, nil
}

func (s Service) Start(ctx context.Context) error {
	group, gCtx := errgroup.WithContext(ctx)

	group.Go(func() error {
		s.logger.Info(fmt.Sprintf("ofrep service listening at %d", s.port))
		listener, err := s.listen.Or()("tcp", s.server.Addr)
		if err == nil {
			err = s.server.Serve(listener)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("error from ofrep service: %w", err)
		}

		return nil
	})

	if s.sse != nil {
		group.Go(func() error {
			return s.sse.Start(gCtx)
		})
	}

	group.Go(func() error {
		<-gCtx.Done()
		s.logger.Info("shutting down ofrep service")
		err := s.server.Close()
		if err != nil {
			return fmt.Errorf("error from ofrep server shutdown: %w", err)
		}

		return nil
	})

	err := group.Wait()
	if err != nil {
		return fmt.Errorf("error from ofrep service: %w", err)
	}

	return nil
}

// Close stops what NewOfrepService started, for a service that is never started: the SSE tracker and its server. A
// service that was started stops them itself when its context ends. Close is safe to repeat.
func (s Service) Close() error {
	if s.sse != nil {
		s.sse.Close()
	}
	return nil
}
