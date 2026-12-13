package runtime

import (
	"context"
	"errors"
	"fmt"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/secret"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	msync "sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/events"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/panics"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/service"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/telemetry"
	"golang.org/x/sync/errgroup"
)

// staleLimit is the age of the last contact with a source beyond which flagd is not ready.
type staleLimit struct {
	source   string
	provider sync.ContactReporter
	after    time.Duration
}

type Runtime struct {
	Evaluator     evaluator.IEvaluator
	Logger        *logger.Logger
	ServiceConfig service.Configuration
	Syncs         []sync.ISync
	// Formats holds the configuration format of each source that names one other than flagd's, keyed
	// by source. Sources without an entry update the Evaluator.
	Formats map[string]configformat.ConfigurationFormat
	// DefaultFormat is the configuration format of the sources that name none, flagd's own. FromConfig sets it,
	// and every source then goes through a format. Without it those sources update the Evaluator, publish no
	// configuration change events and keep the log text of the evaluator.
	DefaultFormat configformat.ConfigurationFormat
	// Bus carries the configuration change events the runtime publishes once a format accepts a delivery.
	Bus *events.Bus
	// Endpoints are the service endpoints the runtime serves, created by FromConfig from the distribution's factories.
	Endpoints []NamedEndpoint
	hooks     []shutdownHook
	// MetricsHandler serves /metrics on the management port; nil answers 404.
	MetricsHandler http.Handler
	// Listen opens the management port; nil means net.Listen.
	Listen service.ListenFunc
	// Telemetry is the telemetry provider the runtime records its flagSync spans through; nil means the noop
	// telemetry provider.
	Telemetry telemetry.Provider
	// shuttingDown makes the readiness probe fail once the runtime stops.
	shuttingDown atomic.Bool

	// versions holds the version last accepted for each document, to tell a new version from a redelivery.
	versions map[string]string
	// initializedCh is closed once every configured source has delivered and been accepted.
	initializedCh   chan struct{}
	initializedOnce msync.Once
	initChOnce      msync.Once

	// sourceReadiness records whether each configured source has successfully updated the evaluator.
	sourceReadiness map[string]bool
	// initialized is set once every configured source has successfully updated the evaluator.
	initialized atomic.Bool
	// staleLimits are the sources that go stale, and how soon.
	staleLimits []staleLimit
	// now is the clock of the staleness check; nil means time.Now.
	now func() time.Time

	// store is the store FromConfig built, which Reset empties; nil for a runtime assembled by hand.
	store *store.Store
	// deliveries are the channels the sync providers deliver on while the runtime runs, one per provider; Reset hands them to ReSync.
	deliveries []chan sync.DataSync
	// resetDone is closed once every source has been accepted again after a Reset; nil outside one.
	resetDone chan struct{}
	// resetMu serializes Reset calls.
	resetMu msync.Mutex
	// stopped is closed when the running runtime stops; nil before the first start.
	stopped chan struct{}
	// barrier is closed when every delivery loop has reached the marker Reset put on its channel; nil outside a Reset.
	barrier chan struct{}
	// barrierLeft counts the delivery loops that have yet to reach it.
	barrierLeft int
	// barrierGen numbers the barriers, so that a marker left in a channel by a Reset that gave up is told apart.
	barrierGen uint64
	// accepted holds, per source, the version of the last delivery a format accepted; rejected the last one it
	// rejected. WaitAccepted reads them, and acceptChanged wakes it.
	accepted      map[string]string
	rejected      map[string]rejection
	acceptChanged chan struct{}

	// exit ends the process; nil means os.Exit. Tests set it.
	exit func(int)

	mu msync.Mutex
	// sourceLocks holds a mutex per source, made on first use.
	sourceLocks msync.Map
	// sharedMu serializes the deliveries that reach the default format or the evaluator, which several sources share.
	sharedMu msync.Mutex
}

func (r *Runtime) Start() error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return r.start(ctx)
}

//nolint:funlen
func (r *Runtime) start(ctx context.Context) error {
	if len(r.Endpoints) == 0 {
		return errors.New("no service set")
	}
	if len(r.Syncs) == 0 {
		return errors.New("no sync implementation set")
	}
	if r.Evaluator == nil && r.DefaultFormat == nil {
		return errors.New("no evaluator set")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g, gCtx := errgroup.WithContext(ctx)
	running := &members{running: map[string]int{}}
	// one channel per sync provider, so that a stuck configuration format holds back only its own provider
	dataSync := make([]chan sync.DataSync, len(r.Syncs))
	for i := range dataSync {
		dataSync[i] = make(chan sync.DataSync, deliveryBuffer)
	}
	r.mu.Lock()
	r.deliveries = dataSync
	stopped := make(chan struct{})
	r.stopped = stopped
	r.mu.Unlock()
	defer func() {
		close(stopped)
		r.mu.Lock()
		r.deliveries = nil
		r.mu.Unlock()
	}()
	// Initialize DataSync channel watcher
	for _, deliveries := range dataSync {
		running.Go(g, "flag configuration deliveries", func() error {
			return r.deliver(gCtx, deliveries)
		})
	}
	// Init sync providers
	for _, s := range r.Syncs {
		if err := s.Init(gCtx); err != nil {
			// what FromConfig and the earlier Init calls opened is released as on any other stop
			cancel()
			r.closeUnserved()
			_ = r.stop(gCtx, g, running)
			return fmt.Errorf("sync provider Init returned error: %w", err)
		}
	}
	// Start sync provider
	for i, s := range r.Syncs {
		p := s
		deliveries := dataSync[i]
		running.Go(g, fmt.Sprintf("sync provider %d (%T)", i, p), func() error {
			if err := p.Sync(gCtx, deliveries); err != nil {
				return fmt.Errorf("sync provider returned error: %w", err)
			}
			return nil
		})
	}

	defer func() {
		r.Logger.Info("Shutting down server...")
		r.Logger.Info("Server successfully shutdown.")
	}()

	running.Go(g, "management port", func() error {
		if err := r.serveManagement(gCtx); err != nil {
			return fmt.Errorf("error from the management port: %w", err)
		}
		return nil
	})

	for _, named := range r.Endpoints {
		running.Go(g, fmt.Sprintf("service endpoint %q", named.Type), func() error {
			if err := named.Endpoint.Serve(gCtx); err != nil {
				return fmt.Errorf("error from service endpoint %q: %w", named.Type, err)
			}
			return nil
		})
	}

	if err := r.stop(gCtx, g, running); err != nil {
		return fmt.Errorf("errgroup closed with error: %w", err)
	}
	return nil
}

// memberBudget is how long a service endpoint has to return from Serve once the runtime stops (the service endpoint
// contract's budget); the management port uses the same.
const memberBudget = 5 * time.Second

// stopBudget is how long the runtime waits, once it stops, for its sync providers, endpoints and management port to
// return. The margin over memberBudget lets a member that uses its whole budget report its own error.
const stopBudget = memberBudget + time.Second

// stop waits for the members of g, at most stopBudget once gCtx has ended, then closes the event bus and runs the
// shutdown hooks. A member that did not return is logged by name and left behind.
func (r *Runtime) stop(gCtx context.Context, g *errgroup.Group, running *members) error {
	err := r.wait(gCtx, g, running)
	// the endpoints are done: later events are dropped, and the shutdown hooks run in the order they were registered
	if r.Bus != nil {
		r.Bus.Close()
	}
	r.runShutdownHooks()
	return err
}

func (r *Runtime) wait(gCtx context.Context, g *errgroup.Group, running *members) error {
	waited := make(chan error, 1)
	go func() { waited <- g.Wait() }()
	select {
	case err := <-waited:
		return err
	case <-gCtx.Done():
	}
	timer := time.NewTimer(stopBudget)
	defer timer.Stop()
	select {
	case err := <-waited:
		return err
	case <-timer.C:
	}
	err := fmt.Errorf("not stopped within %s: %s", stopBudget, strings.Join(running.names(), ", "))
	r.Logger.Error(fmt.Sprintf("shutdown: %v", err))
	return err
}

// closeUnserved closes the endpoints that hold a resource although they were never served, as the flag sync endpoint
// holds its listener from its creation.
func (r *Runtime) closeUnserved() {
	endpoints := make([]service.Endpoint, 0, len(r.Endpoints))
	for _, named := range r.Endpoints {
		endpoints = append(endpoints, named.Endpoint)
	}
	closeEndpoints(endpoints)
}

// members are the goroutines of the runtime's errgroup that have not returned yet, by name.
type members struct {
	mu      msync.Mutex
	running map[string]int
}

// Go runs fn in g under name.
func (m *members) Go(g *errgroup.Group, name string, fn func() error) {
	m.mu.Lock()
	m.running[name]++
	m.mu.Unlock()
	g.Go(func() error {
		defer func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.running[name]--; m.running[name] == 0 {
				delete(m.running, name)
			}
		}()
		return fn()
	})
}

func (m *members) names() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.running))
	for name := range m.running {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (r *Runtime) isReady() bool {
	if r.initialized.Load() {
		// if all providers can watch for flag changes, we are ready.
		for _, p := range r.Syncs {
			if !p.IsReady() {
				return false
			}
		}
		return !r.anyStale()
	}
	return false
}

// updateAndEmit helps to update state, notify changes and trigger sync updates
func (r *Runtime) updateAndEmit(payload sync.DataSync) {
	// The deliveries of one source are handled one at a time, from the format call to the bookkeeping after it, as
	// on one delivery loop, although two providers can deliver the same source. Different sources are independent.
	lock := r.sourceLock(payload.Source)
	lock.Lock()
	defer lock.Unlock()

	_, span := telemetry.OrNoop(r.Telemetry).Tracer("jsonEvaluator").Start(
		context.Background(),
		"flagSync",
		telemetry.WithAttributes(telemetry.String("feature_flag.source", secret.SourceName(payload.Source))))
	var err error
	var result configformat.Result
	var accepting configformat.ConfigurationFormat
	if format, ok := r.Formats[payload.Source]; ok {
		// the source's own format: only the deliveries of this source reach it, one at a time
		accepting = format
		result, err = r.callFormat(format, payload)
	} else if r.DefaultFormat != nil {
		accepting = r.DefaultFormat
		r.sharedMu.Lock()
		result, err = r.callFormat(r.DefaultFormat, payload)
		r.sharedMu.Unlock()
		// flagd's log text stays what the evaluator wrote; the span and the debug line name the source
		var rejection configformat.Rejection
		if errors.As(err, &rejection) {
			err = errors.New(rejection.Reason)
		}
	} else {
		r.sharedMu.Lock()
		err = r.Evaluator.SetState(payload)
		r.sharedMu.Unlock()
	}
	if err != nil {
		span.SetError("flagSync error")
		span.RecordError(err)
	}
	span.End()

	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil && accepting != nil {
		r.reportAccepted(accepting, payload, result)
	}
	r.noteDelivery(payload, err)
	if err != nil {
		r.Logger.Error(fmt.Sprintf("error setting state: %v", err))
		return
	}

	if !r.initialized.Load() {
		if _, configured := r.sourceReadiness[payload.Source]; configured {
			r.sourceReadiness[payload.Source] = true
		}

		allReady := true
		for _, ready := range r.sourceReadiness {
			allReady = allReady && ready
		}
		if allReady {
			r.initialized.Store(true)
			r.initializedOnce.Do(func() { close(r.initChan()) })
			if r.resetDone != nil {
				close(r.resetDone)
				r.resetDone = nil
			}
		}
	}
}

// callFormat hands a payload to the configuration format of its source. A rejection names source and entry. A format
// that panics ends the process.
func (r *Runtime) callFormat(format configformat.ConfigurationFormat, payload sync.DataSync) (configformat.Result, error) {
	var result configformat.Result
	err := panics.Run(func() (err error) {
		result, err = format.Accept(context.Background(), configformat.Input{
			Source: payload.Source, Data: payload.FlagData, Selector: payload.Selector,
			IncrementalUpdate: payload.IncrementalUpdates,
		})
		return err
	})
	var panicked *panics.Error
	if errors.As(err, &panicked) {
		// This recovers only to log one line without the raw panic value, and then ends the process: nothing is
		// contained. The format may have committed to the store before it panicked, or hold a lock of its own that
		// the next delivery waits for while the readiness stays up, and the runtime cannot tell either from here.
		// os.Exit skips the shutdown hooks and the drain of the endpoints: the delivery goroutine that is running
		// is itself one of the members the shutdown waits for, and the hooks and endpoints would act on state that
		// is unknown. A supervisor starts the process again.
		r.Logger.Error(fmt.Sprintf("configuration format %q panicked on source %q, exiting: %s\n%s",
			format.Type(), secret.SourceName(payload.Source), panicked.Describe(), panicked.Stack))
		_ = r.Logger.Logger.Sync()
		r.exitFn()(exitPanic)
		return configformat.Result{}, errors.New("configuration format panicked")
	}
	return result, err
}

// reportAccepted logs and publishes what a format accepted. The lock is held.
func (r *Runtime) reportAccepted(format configformat.ConfigurationFormat, payload sync.DataSync, result configformat.Result) {
	for _, d := range result.Documents {
		r.Logger.Debug(fmt.Sprintf(
			"source %q, format %q, flag set %q, version %s: %d flags, %d added, %d updated, %d removed",
			secret.SourceName(payload.Source), format.Type(), d.FlagSet, d.Version, len(d.FlagKeys), len(d.Added), len(d.Updated), len(d.Removed)))
		r.publishChange(format.Type(), payload.Source, d)
	}
	for _, dropped := range result.Dropped {
		r.Logger.Warn(fmt.Sprintf("dropped: %v", dropped))
	}
}

// exitPanic is the exit code of a process that ends because a component panicked, as Go's own for an unrecovered panic.
const exitPanic = 2

func (r *Runtime) exitFn() func(int) {
	if r.exit != nil {
		return r.exit
	}
	return os.Exit
}

// anyStale reports whether a source with a staleAfter setting has not been in contact within it. A source that has
// never been in contact is stale.
func (r *Runtime) anyStale() bool {
	now := time.Now
	if r.now != nil {
		now = r.now
	}
	for _, limit := range r.staleLimits {
		last := limit.provider.LastContact()
		if last.IsZero() || now().Sub(last) > limit.after {
			return true
		}
	}
	return false
}

// sourceLock returns the mutex that serializes the deliveries of source.
func (r *Runtime) sourceLock(source string) *msync.Mutex {
	lock, _ := r.sourceLocks.LoadOrStore(source, &msync.Mutex{})
	return lock.(*msync.Mutex)
}
