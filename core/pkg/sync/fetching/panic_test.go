package fetching

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

const secretSource = "https://user:pw-SECRET@host.example/flags?token=TOKSECRET"

func observed() (*logger.Logger, *observer.ObservedLogs) {
	core, logs := observer.New(zapcore.DebugLevel)
	return logger.NewLogger(zap.New(core), false), logs
}

func requireNoSecret(t *testing.T, logs *observer.ObservedLogs) {
	t.Helper()
	for _, e := range logs.All() {
		require.NotContains(t, e.Message, "pw-SECRET")
		require.NotContains(t, e.Message, "TOKSECRET")
	}
}

// A trigger panic is one log line, with the panic's type, its message with the URI redacted, and the stack.
func TestTriggerPanicIsOneRedactedLogLine(t *testing.T) {
	log, logs := observed()
	var runs atomic.Int32
	panicking := funcTrigger(func(ctx context.Context, signal func()) error {
		if runs.Add(1) == 1 {
			panic(fmt.Sprintf("GET %s: unexpected status", secretSource))
		}
		<-ctx.Done()
		return nil
	})
	var calls atomic.Int32
	r := start(t, Options{Fetcher: versionedFetcher(&calls), Triggers: []sync.Trigger{panicking}, Logger: log, Source: secretSource})
	r.next(t)
	require.Eventually(t, func() bool { return runs.Load() >= 2 }, timeout, time.Millisecond)

	entries := logs.FilterMessageSnippet("panicked").All()
	require.Len(t, entries, 1, "one line for the panic")
	require.Contains(t, entries[0].Message, "string: GET https://host.example/flags")
	require.Contains(t, entries[0].Message, "panic_test.go", "with its stack")
	require.Empty(t, logs.FilterMessageSnippet("running it again").All(), "no second line for the same panic")
	requireNoSecret(t, logs)
}

// A fetcher that panics is a fetch that failed: the next trigger signal fetches again.
func TestFetcherPanicIsAFailedFetch(t *testing.T) {
	log, logs := observed()
	var calls atomic.Int32
	fetcher := fetcherFunc(func(_ context.Context, _ string) (sync.FetchResult, error) {
		if n := calls.Add(1); n == 2 {
			panic("fetcher bug " + secretSource)
		} else {
			return result(fmt.Sprintf("v%d", n), fmt.Sprintf(`{"flags":{"n%d":{}}}`, n)), nil
		}
	})
	trigger := newManualTrigger()
	r := start(t, Options{Fetcher: fetcher, Triggers: []sync.Trigger{trigger}, Logger: log})
	r.next(t)

	signal := trigger.signal(t)
	signal()
	require.Eventually(t, func() bool { return calls.Load() >= 2 }, timeout, time.Millisecond)
	time.Sleep(quiet)
	signal()
	require.Equal(t, `{"flags":{"n3":{}}}`, r.next(t).FlagData)
	require.True(t, r.provider.IsReady())
	require.Len(t, logs.FilterLevelExact(zapcore.ErrorLevel).All(), 1, "the panic is one error line; the failed fetch carries no panic value")
	requireNoSecret(t, logs)
}

type panickingObserver struct{ funcTrigger }

func (panickingObserver) Observe(error) { panic("observer bug") }

func TestObserverPanicDoesNotEndTheProvider(t *testing.T) {
	var calls atomic.Int32
	trigger := panickingObserver{funcTrigger(func(ctx context.Context, signal func()) error {
		signal()
		<-ctx.Done()
		return nil
	})}
	r := start(t, Options{Fetcher: versionedFetcher(&calls), Triggers: []sync.Trigger{trigger}})
	r.next(t)
	require.Equal(t, `{"flags":{"n2":{}}}`, r.next(t).FlagData)
	require.NoError(t, r.stop(t))
}

// A fetcher that panics on every fetch is logged in full once, not once per fetch.
func TestFetcherPanicOnEveryFetchIsNotAFlood(t *testing.T) {
	log, logs := observed()
	var calls atomic.Int32
	fetcher := fetcherFunc(func(context.Context, string) (sync.FetchResult, error) {
		if calls.Add(1) == 1 {
			return result("v1", flagsV1), nil
		}
		panic("fetcher bug " + secretSource)
	})
	ticking := funcTrigger(func(ctx context.Context, signal func()) error {
		for ctx.Err() == nil {
			signal()
			time.Sleep(time.Millisecond)
		}
		return nil
	})
	r := start(t, Options{Fetcher: fetcher, Triggers: []sync.Trigger{ticking}, Logger: log})
	r.next(t)
	require.Eventually(t, func() bool { return calls.Load() >= 30 }, timeout, time.Millisecond)
	r.cancel()

	errs := logs.FilterLevelExact(zapcore.ErrorLevel).All()
	require.Len(t, errs, 1, "30 panicking fetches, one stack")
	require.Contains(t, errs[0].Message, "panic_test.go")
	requireNoSecret(t, logs)
}
