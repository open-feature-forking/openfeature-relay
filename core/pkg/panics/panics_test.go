package panics_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/panics"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/telemetry"
	"github.com/stretchr/testify/require"
)

func TestRunReturnsTheErrorOfFn(t *testing.T) {
	want := errors.New("plain")
	require.Same(t, want, panics.Run(func() error { return want }))
	require.NoError(t, panics.Run(func() error { return nil }))
}

func TestRunTurnsAPanicIntoAnErrorWithItsStack(t *testing.T) {
	err := panics.Run(func() error { panic("bug") })
	var p *panics.Error
	require.ErrorAs(t, err, &p)
	require.Equal(t, "bug", p.Value)
	require.Contains(t, string(p.Stack), "panics_test.go")
}

type recordingMeter struct {
	telemetry.Meter
	added *[]string
}

func (m recordingMeter) Int64Counter(name string, _ ...telemetry.InstrumentOption) telemetry.Int64Counter {
	if name != panics.Metric {
		return nil
	}
	return counter{added: m.added}
}

type counter struct{ added *[]string }

func (c counter) Add(_ context.Context, _ int64, attrs ...telemetry.Attribute) {
	for _, a := range attrs {
		if a.Key == "component" {
			*c.added = append(*c.added, a.Value.AsString())
		}
	}
}

func TestCounterCountsByComponentAndNilCountsNothing(t *testing.T) {
	var added []string
	c := panics.NewCounter(recordingMeter{Meter: telemetry.Noop().Meter("x"), added: &added})
	c.Add(panics.EventSink)
	c.Add(panics.FetchTrigger)
	require.Equal(t, []string{"event_sink", "fetch_trigger"}, added)

	var none *panics.Counter
	none.Add(panics.EventSink)
}

const secretURI = "https://user:pw-SECRET@host.example/flags?token=TOKSECRET#frag"

func TestDescribeRedactsURIsOfThePanicValue(t *testing.T) {
	err := panics.Run(func() error { panic("GET " + secretURI + ": unexpected status") })
	var p *panics.Error
	require.ErrorAs(t, err, &p)
	for _, text := range []string{p.Describe(), p.Error()} {
		require.NotContains(t, text, "pw-SECRET")
		require.NotContains(t, text, "TOKSECRET")
		require.Contains(t, text, "https://host.example/flags")
		require.Contains(t, text, "string")
	}
	err = panics.Run(func() error { panic(errors.New("dial " + secretURI)) })
	require.ErrorAs(t, err, &p)
	require.NotContains(t, p.Describe(), "SECRET")
	require.Contains(t, p.Describe(), "*errors.errorString")
	require.Equal(t, "<uri>", panics.Redact("https://user:pw-SECRET@[bad"), "a URI that does not parse is dropped")
}

func TestThrottleLogsTheFirstInFullThenOnePerInterval(t *testing.T) {
	now := time.Unix(0, 0)
	th := &panics.Throttle{Interval: time.Minute, Now: func() time.Time { return now }}
	log, first, n := th.Hit()
	require.True(t, log && first)
	require.Zero(t, n)
	for range 5 {
		log, _, _ = th.Hit()
		require.False(t, log)
	}
	now = now.Add(time.Minute)
	log, first, n = th.Hit()
	require.True(t, log)
	require.False(t, first)
	require.Equal(t, 5, n)
}
