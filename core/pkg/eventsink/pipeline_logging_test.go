package eventsink_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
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

// TestDropLineCountsDropsSinceTheLastLine pins that drops within the interval of a line are not written but are
// counted in the next line of their cause. The clock is read from the number of drops counted so far, which the
// pipeline's run goroutine advances one drop at a time, so the test needs no sleeps.
func TestDropLineCountsDropsSinceTheLastLine(t *testing.T) {
	sink := &fakeSink{fail: func(int) error { return eventsink.Permanent(errors.New("401 Unauthorized")) }}
	at := []time.Duration{0, 10 * time.Second, 20 * time.Second, 70 * time.Second}
	var drops *eventsinktest.Drops
	clock := func() time.Time {
		i := min(max(drops.Total()-1, 0), len(at)-1)
		return time.Unix(0, 0).Add(at[i])
	}
	var p *eventsink.Pipeline
	var bus *events.Bus
	var logs *observer.ObservedLogs
	p, bus, drops, logs = startLogged(t, sink, map[string]any{"batchSize": 1},
		eventsink.WithDropLog(time.Minute, clock))

	for i := range at {
		bus.Publish(evaluation(i))
		require.Eventually(t, func() bool { return drops.Total() == i+1 }, 5*time.Second, time.Millisecond)
	}
	require.NoError(t, closeWithin(t, p, 5*time.Second))

	lines := logs.FilterMessage("event sink dropped events").All()
	require.Len(t, lines, 2, "the first drop and the first drop after the interval")
	require.EqualValues(t, 1, lines[0].ContextMap()["dropped"])
	require.EqualValues(t, 3, lines[1].ContextMap()["dropped"], "the two suppressed drops and the one that wrote the line")
}

// TestSuppressedDropsReportedAtClose pins that drops suppressed within the interval are reported by a line labelled
// as suppressed when the pipeline closes, so that a failure that stops before the next drop is still counted.
func TestSuppressedDropsReportedAtClose(t *testing.T) {
	sink := &fakeSink{fail: func(int) error { return eventsink.Permanent(errors.New("401 Unauthorized")) }}
	p, bus, drops, logs := startLogged(t, sink, map[string]any{"batchSize": 1}, eventsink.WithDropLog(time.Hour, time.Now))
	for i := range 3 {
		bus.Publish(evaluation(i))
	}
	require.Eventually(t, func() bool { return drops.Count(eventsink.ReasonPermanent) == 3 }, 5*time.Second, time.Millisecond)
	require.NoError(t, closeWithin(t, p, 5*time.Second))

	first := logs.FilterMessage("event sink dropped events").All()
	require.Len(t, first, 1)
	require.EqualValues(t, 1, first[0].ContextMap()["dropped"])
	suppressed := logs.FilterMessage("event sink dropped events, suppressed since the last line").All()
	require.Len(t, suppressed, 1, "the two suppressed drops are reported at close")
	require.EqualValues(t, 2, suppressed[0].ContextMap()["suppressed"])
	require.Equal(t, "permanent", suppressed[0].ContextMap()["reason"])
}

// TestSuppressedDropsReportedAtTheEndOfTheInterval pins that suppressed drops are reported when their interval ends,
// while the pipeline still runs.
func TestSuppressedDropsReportedAtTheEndOfTheInterval(t *testing.T) {
	sink := &fakeSink{fail: func(int) error { return eventsink.Permanent(errors.New("401 Unauthorized")) }}
	p, bus, drops, logs := startLogged(t, sink, map[string]any{"batchSize": 1}, eventsink.WithDropLog(20*time.Millisecond, time.Now))
	bus.Publish(evaluation(0))
	require.Eventually(t, func() bool { return drops.Count(eventsink.ReasonPermanent) == 1 }, 5*time.Second, time.Millisecond)
	bus.Publish(evaluation(1))
	bus.Publish(evaluation(2))
	require.Eventually(t, func() bool { return drops.Count(eventsink.ReasonPermanent) == 3 }, 5*time.Second, time.Millisecond)

	// The trailing line comes from the interval's end while the pipeline still runs, not from Close.
	require.Eventually(t, func() bool {
		return logs.FilterMessage("event sink dropped events, suppressed since the last line").Len() > 0
	}, 5*time.Second, time.Millisecond)
	require.NoError(t, closeWithin(t, p, 5*time.Second))
	total := int64(0)
	for _, l := range logs.FilterMessageSnippet("event sink dropped events").All() {
		m := l.ContextMap()
		if v, ok := m["dropped"]; ok {
			total += v.(int64)
		}
		if v, ok := m["suppressed"]; ok {
			total += v.(int64)
		}
	}
	require.EqualValues(t, 3, total, "every drop is in exactly one line")
}

// TestBufferFullAndShutdownDropsAreLogged pins that drops for a full buffer and for shutdown go through the same
// limiter as the delivery drops.
func TestBufferFullAndShutdownDropsAreLogged(t *testing.T) {
	sink := &fakeSink{}
	release := sink.stall()
	p, bus, drops, logs := startLogged(t, sink, map[string]any{"batchSize": 1, "bufferSize": 1})
	for i := range 10 {
		bus.Publish(evaluation(i))
	}
	require.Eventually(t, func() bool { return drops.Count(eventsink.ReasonBufferFull) > 0 }, 5*time.Second, time.Millisecond)
	require.Equal(t, 1, logs.FilterMessage("event sink dropped events").FilterField(zap.String("reason", eventsink.ReasonBufferFull)).Len())

	_ = closeWithin(t, p, 50*time.Millisecond) // the delivery is stuck: the close gives up and counts the rest
	release()
	require.Eventually(t, func() bool { return drops.Count(eventsink.ReasonShutdown) > 0 }, 5*time.Second, time.Millisecond)
	require.Equal(t, 1, logs.FilterMessage("event sink dropped events").FilterField(zap.String("reason", eventsink.ReasonShutdown)).Len())
}

// TestDropLineHidesURLSecrets pins that a sink's error, which may wrap the URL it failed on, is logged without the
// URL's userinfo, path or query: only the scheme and the host remain.
func TestDropLineHidesURLSecrets(t *testing.T) {
	const raw = "http://user:pw@127.0.0.1:1/hook/SECRETPATH?token=SECRETTOKEN"
	tests := map[string]error{
		"posting (Post error)": fmt.Errorf("posting the batch: %w", &url.Error{
			Op: "Post", URL: "http://user:***@127.0.0.1:1/hook/SECRETPATH?token=SECRETTOKEN", Err: errors.New("connection refused"),
		}),
		"building the request": &url.Error{Op: "parse", URL: raw, Err: errors.New("invalid URI for request")},
	}
	for name, refusal := range tests {
		t.Run(name, func(t *testing.T) {
			sink := &fakeSink{fail: func(int) error { return eventsink.Permanent(refusal) }}
			p, bus, _, logs := startLogged(t, sink, map[string]any{"batchSize": 1})
			bus.Publish(evaluation(0))
			require.NoError(t, closeWithin(t, p, 5*time.Second))

			lines := logs.FilterMessageSnippet("event sink dropped events").All()
			require.NotEmpty(t, lines)
			for _, l := range lines {
				text := l.Message + fmt.Sprint(l.ContextMap())
				for _, secret := range []string{"SECRET", "pw@", "user:", "token="} {
					require.NotContains(t, text, secret, "a log line holds a URL secret")
				}
			}
			require.Contains(t, fmt.Sprint(lines[0].ContextMap()["error"]), "127.0.0.1:1", "the host stays")
		})
	}
}
