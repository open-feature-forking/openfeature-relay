//go:build unix

package runtime

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/events"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	coresync "github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/open-feature-forking/openfeature-relay/runtime/internal/officialset"
	"github.com/open-feature-forking/openfeature-relay/runtime/internal/porttest"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// initRecorder keeps the context its Init was handed, as a sync provider that starts watching in Init does.
type initRecorder struct {
	idleSync
	ctx context.Context
}

func (s *initRecorder) Init(ctx context.Context) error {
	s.ctx = ctx
	return nil
}

// failingInit is a sync provider whose Init fails.
type failingInit struct{ idleSync }

func (failingInit) Init(context.Context) error { return errors.New("init failed") }

// A sync provider whose Init fails stops the start. What the runtime already opened is released as on any other
// stop: the flag sync endpoint's listener, which it binds when it is created, the context of the earlier Init calls,
// the event bus and the shutdown hooks, which flush telemetry and the event sinks (#360). Started again in the same
// process, as the testbed does, the distribution finds its ports free.
func TestFailedSyncInitStillRunsTheShutdown(t *testing.T) {
	p := newPorts(t)
	components := officialset.Components()
	components.Telemetry = nil
	rt, err := FromConfig(logger.NewLogger(nil, false), "test", characterizedConfig(t, p), listening(components))
	require.NoError(t, err)
	earlier := &initRecorder{}
	rt.Syncs = append(rt.Syncs, earlier, failingInit{})
	hookRan := false
	rt.onShutdown("probe", func(context.Context) error {
		hookRan = true
		return nil
	})

	err = rt.start(context.Background())
	require.ErrorContains(t, err, "init failed")

	require.True(t, hookRan, "the shutdown hooks ran")
	select {
	case _, open := <-rt.Bus.Subscribe(events.SubscribeOptions{Kinds: []events.Kind{events.KindEvaluation}}).C():
		require.False(t, open, "the event bus is closed")
	default:
		t.Fatal("the event bus is not closed")
	}
	require.Error(t, earlier.ctx.Err(), "the context of the earlier Init calls ended")
	// the ports the runtime never opened are released here; the ones it did must be free already
	porttest.Release(p.management, p.service, p.ofrep, p.sync)
	for _, port := range []uint16{p.management, p.service, p.ofrep, p.sync} {
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		require.NoError(t, err, "port %d is free", port)
		require.NoError(t, l.Close())
	}
}

// stuckEndpoint ignores the end of its context until the test is over.
type stuckEndpoint struct{ release <-chan struct{} }

func (e stuckEndpoint) Serve(context.Context) error {
	<-e.release
	return nil
}

// A member that does not return once the runtime stops, such as an endpoint whose client holds it, no longer holds
// the runtime: after stopBudget it is logged by name and left behind, and the bus and the shutdown hooks still run, so
// that the whole shutdown stays within the endpoint and hook budgets (#360).
func TestStartReturnsWhenAnEndpointDoesNotStop(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	core, logs := observer.New(zap.ErrorLevel)
	hookRan := make(chan struct{})
	rt := &Runtime{
		Logger:        logger.NewLogger(zap.New(core), false),
		Syncs:         []coresync.ISync{idleSync{}},
		DefaultFormat: nopFormat{},
		Bus:           events.NewBus(),
		Endpoints: []NamedEndpoint{
			{Type: "stuck", Endpoint: stuckEndpoint{release: release}},
			{Type: "prompt", Endpoint: orderedEndpoint{name: "prompt", log: func(string) {}}},
		},
		Listen: func(string, string) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") },
	}
	rt.onShutdown("probe", func(context.Context) error {
		close(hookRan)
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- rt.start(ctx) }()
	cancel()

	select {
	case err := <-done:
		require.ErrorContains(t, err, `not stopped within 6s: service endpoint "stuck"`)
	case <-time.After(stopBudget + hookBudget):
		t.Fatal("start did not return")
	}
	select {
	case <-hookRan:
	default:
		t.Fatal("the shutdown hooks did not run")
	}
	require.Equal(t, 1, logs.FilterMessage(`shutdown: not stopped within 6s: service endpoint "stuck"`).Len(),
		"the endpoint that did not stop is logged by name: %v", logs.All())
}

// budgetEndpoint returns its own error once the end of its context is a memberBudget old, as an endpoint whose graceful
// shutdown runs out does.
type budgetEndpoint struct{}

var errOwnBudget = errors.New("error shutting down server: context deadline exceeded")

func (budgetEndpoint) Serve(ctx context.Context) error {
	<-ctx.Done()
	<-time.After(memberBudget)
	return errOwnBudget
}

// An endpoint that uses its whole budget reports its own error, not the runtime's bound (#373 review).
func TestStartReportsTheEndpointsOwnErrorAtItsBudget(t *testing.T) {
	core, logs := observer.New(zap.ErrorLevel)
	rt := &Runtime{
		Logger:        logger.NewLogger(zap.New(core), false),
		Syncs:         []coresync.ISync{idleSync{}},
		DefaultFormat: nopFormat{},
		Bus:           events.NewBus(),
		Endpoints:     []NamedEndpoint{{Type: "slow", Endpoint: budgetEndpoint{}}},
		Listen:        func(string, string) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") },
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- rt.start(ctx) }()
	cancel()

	select {
	case err := <-done:
		require.ErrorIs(t, err, errOwnBudget)
		require.NotContains(t, err.Error(), "not stopped within")
	case <-time.After(stopBudget + hookBudget):
		t.Fatal("start did not return")
	}
	require.Zero(t, logs.FilterMessageSnippet("not stopped within").Len(), "no member is reported as stuck")
}
