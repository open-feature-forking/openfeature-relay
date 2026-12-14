package flagd_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	flagdEvaluator "github.com/open-feature-forking/openfeature-relay/evaluator/flagd"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// gatedSink stands for a log sink that throttles: a write of the schema warning closes entered, if set, and waits
// until the gate opens.
type gatedSink struct{ gate, entered chan struct{} }

func (s *gatedSink) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("does not conform to the schema")) {
		if s.entered != nil {
			close(s.entered)
		}
		<-s.gate
	}
	return len(p), nil
}

// #431: with --debug every evaluation logs, and waits on the sink's lock while another goroutine writes. A source that
// delivers the same non-conforming document again (a recycled stream) must not make evaluations wait on the sink.
func TestRedeliveryUnderDebugDoesNotStallEvaluations(t *testing.T) {
	const source = "recycled"
	const flags = `{"flags":{"f":{"defaultVariant":"on","variants":{"on":true,"off":false}}}}` // no state: not schema-conforming

	sink := &gatedSink{gate: make(chan struct{})}
	// zap.Open("stderr") builds flagd's sink the same way: one lock around the file
	core := zapcore.NewCore(zapcore.NewConsoleEncoder(zap.NewDevelopmentEncoderConfig()), zapcore.Lock(zapcore.AddSync(sink)), zap.DebugLevel)
	log := logger.NewLogger(zap.New(core), false)
	st, err := store.NewStore(log, []string{source})
	require.NoError(t, err)
	ev := flagdEvaluator.NewJSON(log, st)

	first := make(chan error, 1)
	go func() { first <- ev.SetState(sync.DataSync{FlagData: flags, Source: source}) }()
	close(sink.gate) // the first delivery's warning is written
	require.NoError(t, <-first)
	sink.gate, sink.entered = make(chan struct{}), make(chan struct{})
	defer close(sink.gate)

	again := make(chan error, 1)
	go func() { again <- ev.SetState(sync.DataSync{FlagData: flags, Source: source}) }()
	// the evaluation starts once the redelivery holds the sink, or after a while if the redelivery never writes there
	select {
	case <-sink.entered:
	case <-time.After(500 * time.Millisecond):
	}

	evaluated := make(chan bool, 1)
	go func() {
		value, _, _, _, err := ev.ResolveBooleanValue(context.Background(), "", "f", nil)
		evaluated <- err == nil && value
	}()
	select {
	case ok := <-evaluated:
		require.True(t, ok)
	case <-time.After(2 * time.Second):
		t.Fatal("the evaluation waited on the log sink while the redelivery wrote the schema warning")
	}
	select {
	case err := <-again:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("the redelivery of an unchanged document wrote the schema warning again")
	}
}
