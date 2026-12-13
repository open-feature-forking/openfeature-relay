package runtime

import (
	"context"
	"fmt"
	"testing"
	"time"

	flagdformat "github.com/open-feature-forking/openfeature-relay/configformat/flagd"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	coresync "github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/stretchr/testify/require"
)

// stuckFormat blocks in Accept until release is closed and ignores its context, as a format with a stuck call does.
type stuckFormat struct {
	entered chan struct{}
	release chan struct{}
}

func (*stuckFormat) Type() string { return "stuck" }

func (f *stuckFormat) Accept(context.Context, configformat.Input) (configformat.Result, error) {
	select {
	case f.entered <- struct{}{}:
	default:
	}
	<-f.release
	return configformat.Result{}, nil
}

// stuckRuntime runs a runtime with a source "slow" whose format is stuck in Accept and a source "fast", and returns
// once both sources delivered for the first time.
func stuckRuntime(t *testing.T) (slow, fast *fakeSource, st *store.Store) {
	t.Helper()
	log := logger.NewLogger(nil, false)
	slow = newFakeSource("slow", `{}`, "v1")
	fast = newFakeSource("fast", flagsJSON("f1"), "v1")
	st, err := store.NewStore(log, []string{"slow", "fast"})
	require.NoError(t, err)
	stuck := &stuckFormat{entered: make(chan struct{}, 1), release: make(chan struct{})}
	rt := &Runtime{
		Logger:          log,
		DefaultFormat:   flagdformat.NewFormat(st, log),
		Formats:         map[string]configformat.ConfigurationFormat{"slow": stuck},
		Syncs:           []coresync.ISync{slow, fast},
		Endpoints:       []NamedEndpoint{{Type: "blocking", Endpoint: blockingEndpoint{stop: make(chan struct{})}}},
		sourceReadiness: map[string]bool{"slow": false, "fast": false},
		store:           st,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- rt.Run(ctx) }()
	t.Cleanup(func() {
		close(stuck.release)
		cancel()
		select {
		case <-done:
		case <-time.After(resetTimeout):
			t.Error("Run did not return")
		}
	})

	waitCtx, waitCancel := context.WithTimeout(ctx, resetTimeout)
	t.Cleanup(waitCancel)
	select {
	case <-stuck.entered:
	case <-waitCtx.Done():
		t.Fatal("the stuck format was never called")
	}
	// push reads the channel Sync has set; both Syncs must have run
	require.NoError(t, rt.WaitAccepted(waitCtx, "fast", "v1"))
	require.Eventually(t, func() bool {
		slow.mu.Lock()
		defer slow.mu.Unlock()
		return slow.data != nil
	}, resetTimeout, time.Millisecond)
	return slow, fast, st
}

// A configuration format that is stuck in Accept stalls its own source only: the deliveries of the other sources
// still reach their formats.
func TestStuckFormatDoesNotStallOtherSources(t *testing.T) {
	_, fast, st := stuckRuntime(t)

	ctx, cancel := context.WithTimeout(context.Background(), resetTimeout)
	defer cancel()
	fast.set(flagsJSON("f1", "f2"), "v2")
	fast.push(ctx)
	require.Eventually(t, func() bool {
		flags, _, err := st.GetAll(context.Background(), &store.Selector{})
		return err == nil && len(flags) == 2
	}, 3*time.Second, 10*time.Millisecond, "the fast source's update waits behind the stuck format")
}

// A stuck format holds its own provider back, as the shared channel did on main: the provider's pushes are not
// accepted without bound, while the other source keeps delivering.
func TestStuckFormatHoldsBackOnlyItsOwnSource(t *testing.T) {
	slow, fast, st := stuckRuntime(t)

	accepted := 0
	for range 20 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		slow.push(ctx)
		if ctx.Err() == nil {
			accepted++
		}
		cancel()
	}
	// one in the format, and the buffer of the channel
	require.LessOrEqual(t, accepted, 1+deliveryBuffer, "a stuck source's pushes must wait")

	ctx, cancel := context.WithTimeout(context.Background(), resetTimeout)
	defer cancel()
	fast.set(flagsJSON("f1", "f2"), "v2")
	fast.push(ctx)
	require.Eventually(t, func() bool {
		flags, _, err := st.GetAll(context.Background(), &store.Selector{})
		return err == nil && len(flags) == 2
	}, 3*time.Second, 10*time.Millisecond)
}

// The deliveries of one source reach its format in the order they were made.
func TestDeliveriesOfASourceStayInOrder(t *testing.T) {
	a := newFakeSource("a", flagsJSON("f0"), "v0")
	b := newFakeSource("b", flagsJSON("g0"), "v0")
	r := newResettable(t, a, b)
	for i := 1; i <= 50; i++ {
		a.set(flagsJSON(fmt.Sprint("f", i)), fmt.Sprint("v", i))
		a.push(context.Background())
		b.set(flagsJSON(fmt.Sprint("g", i)), fmt.Sprint("v", i))
		b.push(context.Background())
	}
	require.NoError(t, r.rt.WaitAccepted(context.Background(), "a", "v50"))
	require.NoError(t, r.rt.WaitAccepted(context.Background(), "b", "v50"))
	require.ElementsMatch(t, []string{"f50", "g50"}, r.flagKeys(t))
}
