package eventsink_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/events"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/eventsink"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/eventsink/eventsinktest"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// startLogged starts a pipeline whose settings carry an observed logger, and returns the lines it wrote.
func startLogged(
	t *testing.T, sink *fakeSink, config map[string]any, opts ...eventsink.Option,
) (*eventsink.Pipeline, *events.Bus, *eventsinktest.Drops, *observer.ObservedLogs) {
	t.Helper()
	core, logs := observer.New(zapcore.DebugLevel)
	bus, drops := events.NewBus(), eventsinktest.NewDrops()
	p, err := eventsink.NewPipeline(bus, fakeFactory{sink: sink}, eventsink.Settings{
		Logger: logger.NewLogger(zap.New(core), false), Telemetry: drops, Config: config,
	}, append([]eventsink.Option{fast}, opts...)...)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = p.Close(ctx)
	})
	return p, bus, drops, logs
}

// TestDropLoggedWithItsCause pins that a batch refused for good is logged once, at WARN, with the sink's name, the
// reason, the error and the number of events dropped since the last line; it is not logged per event.
func TestDropLoggedWithItsCause(t *testing.T) {
	sink := &fakeSink{fail: func(int) error {
		return eventsink.Permanent(errors.New("the webhook refused the batch with 401 Unauthorized"))
	}}
	p, bus, drops, logs := startLogged(t, sink, map[string]any{"batchSize": 1})
	for i := range 3 {
		bus.Publish(evaluation(i))
	}
	require.NoError(t, closeWithin(t, p, 5*time.Second))
	require.Equal(t, 3, drops.Count(eventsink.ReasonPermanent))

	lines := logs.FilterMessage("event sink dropped events").All()
	require.Len(t, lines, 1, "the cause is logged once for the interval, not per batch")
	require.Equal(t, zapcore.WarnLevel, lines[0].Level)
	fields := lines[0].ContextMap()
	require.Equal(t, "fake", fields["sink"])
	require.Equal(t, eventsink.ReasonPermanent, fields["reason"])
	require.Contains(t, fields["error"], "401 Unauthorized")
	require.EqualValues(t, 1, fields["dropped"])
}

// TestDropsLoggedPerCause pins that each cause of a drop has its own line: a permanent refusal and an exhausted
// retry are both logged.
func TestDropsLoggedPerCause(t *testing.T) {
	sink := &fakeSink{fail: func(call int) error {
		if call == 1 {
			return eventsink.Permanent(errors.New("the webhook refused the batch with 401 Unauthorized"))
		}
		return errors.New("posting the batch: connection refused")
	}}
	p, bus, _, logs := startLogged(t, sink, map[string]any{"batchSize": 1, "maxAttempts": 2})
	bus.Publish(evaluation(0))
	bus.Publish(evaluation(1))
	require.NoError(t, closeWithin(t, p, 5*time.Second))

	lines := logs.FilterMessage("event sink dropped events").All()
	require.Len(t, lines, 2)
	reasons := map[any]bool{}
	for _, l := range lines {
		reasons[l.ContextMap()["reason"]] = true
	}
	require.True(t, reasons[eventsink.ReasonPermanent])
	require.True(t, reasons[eventsink.ReasonRetriesExhausted])
}

// stepClock is a clock the test sets. Calls counts the readings, which the pipeline makes once per drop.
type stepClock struct {
	mu    sync.Mutex
	at    time.Time
	calls int
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.at
}

func (c *stepClock) Set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = at
}

func (c *stepClock) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// TestDropLineCountsDropsSinceTheLastLine pins that drops within the interval of a line are not written but are
// counted in the next line of their cause.
func TestDropLineCountsDropsSinceTheLastLine(t *testing.T) {
	sink := &fakeSink{fail: func(int) error { return eventsink.Permanent(errors.New("401 Unauthorized")) }}
	clk := &stepClock{at: time.Unix(0, 0)}
	p, bus, _, logs := startLogged(t, sink, map[string]any{"batchSize": 1},
		eventsink.WithDropLog(time.Minute, clk.Now))

	at := []time.Duration{0, 10 * time.Second, 20 * time.Second, 70 * time.Second}
	for i, d := range at {
		clk.Set(time.Unix(0, 0).Add(d))
		bus.Publish(evaluation(i))
		require.Eventually(t, func() bool { return clk.Calls() == i+1 }, 5*time.Second, time.Millisecond)
	}
	require.NoError(t, closeWithin(t, p, 5*time.Second))

	lines := logs.FilterMessage("event sink dropped events").All()
	require.Len(t, lines, 2, "the first drop and the first drop after the interval")
	require.EqualValues(t, 1, lines[0].ContextMap()["dropped"])
	require.EqualValues(t, 3, lines[1].ContextMap()["dropped"], "the two suppressed drops and the one that wrote the line")
}
