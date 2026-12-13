package runtime

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/events"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/eventsink"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// refusingSink refuses every batch with the error it is given and counts the deliveries.
type refusingSink struct {
	err      error
	mu       sync.Mutex
	attempts int
}

func (s *refusingSink) Deliver(context.Context, []events.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts++
	return s.err
}

func (s *refusingSink) Close() error { return nil }

// refusingFactory creates the refusing sink, as a webhook would be created.
type refusingFactory struct{ sink eventsink.Sink }

func (refusingFactory) Type() string                                        { return "webhook" }
func (refusingFactory) Kinds() []events.Kind                                { return []events.Kind{events.KindEvaluation} }
func (f refusingFactory) Create(eventsink.Settings) (eventsink.Sink, error) { return f.sink, nil }

// TestDroppedBatchIsLogged pins, through a started runtime, that an event sink which refuses a batch for good does
// not lose the events silently: the drop is logged once, at WARN, with the sink's name and the error.
func TestDroppedBatchIsLogged(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	sink := &refusingSink{err: eventsink.Permanent(errors.New("the webhook refused the batch with 401 Unauthorized"))}

	rt, err := FromConfig(logger.NewLogger(zap.New(core), false), "test", Config{SyncProviders: oneFileSource(t)},
		withFlagd(Components{EventSinks: []eventsink.Configured{{
			Factory: refusingFactory{sink: sink},
			Config:  map[string]any{eventsink.KeyFlushInterval: "20ms"},
		}}}))
	require.NoError(t, err)
	t.Cleanup(func() {
		rt.Bus.Close()
		rt.runShutdownHooks()
	})

	rt.Bus.Publish(events.Evaluation{FlagKey: "a", Variant: "on"})

	require.Eventually(t, func() bool {
		return logs.FilterMessage("event sink dropped events").Len() > 0
	}, 5*time.Second, 10*time.Millisecond)
	time.Sleep(settleTime)

	lines := logs.FilterMessage("event sink dropped events").All()
	require.Len(t, lines, 1, "one line per cause, not per batch or event")
	require.Equal(t, zapcore.WarnLevel, lines[0].Level)
	fields := lines[0].ContextMap()
	require.Equal(t, "webhook", fields["sink"])
	require.EqualValues(t, 0, fields["position"], "the sink's place in the configuration")
	require.Equal(t, eventsink.ReasonPermanent, fields["reason"])
	require.Contains(t, fields["error"], "401 Unauthorized")
	require.EqualValues(t, 1, fields["dropped"])
	require.Equal(t, 1, sink.attempts, "a permanent refusal is not retried")
}

// TestTwoSinksOfOneTypeAreDistinguishable pins that two event sinks of one type, refused with different errors, write
// lines that tell them apart: each line carries its sink's position in the configuration and its own error.
func TestTwoSinksOfOneTypeAreDistinguishable(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	first := &refusingSink{err: eventsink.Permanent(errors.New("the webhook refused the batch with 401 Unauthorized"))}
	second := &refusingSink{err: eventsink.Permanent(errors.New("the webhook refused the batch with 403 Forbidden"))}

	rt, err := FromConfig(logger.NewLogger(zap.New(core), false), "test", Config{SyncProviders: oneFileSource(t)},
		withFlagd(Components{EventSinks: []eventsink.Configured{
			{Factory: refusingFactory{sink: first}, Config: map[string]any{eventsink.KeyFlushInterval: "20ms"}},
			{Factory: refusingFactory{sink: second}, Config: map[string]any{eventsink.KeyFlushInterval: "20ms"}},
		}}))
	require.NoError(t, err)
	t.Cleanup(func() {
		rt.Bus.Close()
		rt.runShutdownHooks()
	})

	rt.Bus.Publish(events.Evaluation{FlagKey: "a", Variant: "on"})
	require.Eventually(t, func() bool {
		return logs.FilterMessage("event sink dropped events").Len() == 2
	}, 5*time.Second, 10*time.Millisecond)

	byPosition := map[any]map[string]any{}
	for _, l := range logs.FilterMessage("event sink dropped events").All() {
		fields := l.ContextMap()
		require.Equal(t, "webhook", fields["sink"])
		byPosition[fields["position"]] = fields
	}
	require.Len(t, byPosition, 2, "two lines with two different positions")
	require.Contains(t, fmt.Sprint(byPosition[int64(0)]["error"]), "401 Unauthorized")
	require.Contains(t, fmt.Sprint(byPosition[int64(1)]["error"]), "403 Forbidden")
}
