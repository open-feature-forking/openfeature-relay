package runtime

import (
	"context"
	"fmt"
	gosync "sync"
	"sync/atomic"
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
	once    gosync.Once
}

// free lets the stuck calls return.
func (f *stuckFormat) free() { f.once.Do(func() { close(f.release) }) }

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
func stuckRuntime(t *testing.T) (slow, fast *fakeSource, st *store.Store, rt *Runtime, stuck *stuckFormat) {
	t.Helper()
	log := logger.NewLogger(nil, false)
	slow = newFakeSource("slow", `{}`, "v1")
	fast = newFakeSource("fast", flagsJSON("f1"), "v1")
	st, err := store.NewStore(log, []string{"slow", "fast"})
	require.NoError(t, err)
	stuck = &stuckFormat{entered: make(chan struct{}, 1), release: make(chan struct{})}
	rt = &Runtime{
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
		stuck.free()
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
	return slow, fast, st, rt, stuck
}

// A configuration format that is stuck in Accept stalls its own source only: the deliveries of the other sources
// still reach their formats.
func TestStuckFormatDoesNotStallOtherSources(t *testing.T) {
	_, fast, st, _, _ := stuckRuntime(t)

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
	slow, fast, st, _, _ := stuckRuntime(t)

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

// slowApplyFormat wraps a format, counts the Accept calls that run at once and the ones that returned.
type slowApplyFormat struct {
	configformat.ConfigurationFormat
	active, maxActive, returned atomic.Int32
}

func (f *slowApplyFormat) Accept(ctx context.Context, in configformat.Input) (configformat.Result, error) {
	n := f.active.Add(1)
	defer f.active.Add(-1)
	for {
		m := f.maxActive.Load()
		if n <= m || f.maxActive.CompareAndSwap(m, n) {
			break
		}
	}
	res, err := f.ConfigurationFormat.Accept(ctx, in)
	time.Sleep(time.Millisecond)
	f.returned.Add(1)
	return res, err
}

// Two providers can deliver the same source (the same URI listed twice). Its deliveries reach its format one at a
// time, as on one delivery loop, and the version WaitAccepted reports is the one the store holds.
//
// WaitAccepted returns with the first of a round's two deliveries; each round waits for the other one too before the
// next round starts. Otherwise that delivery, of the earlier version, can be accepted after the next round's first
// one, and the store then holds the earlier version, as the runtime then also names it.
func TestProvidersOfOneSourceAreSerialized(t *testing.T) {
	log := logger.NewLogger(nil, false)
	one := newFakeSource("a", flagsJSON("f0"), "v0")
	two := newFakeSource("a", flagsJSON("f0"), "v0")
	st, err := store.NewStore(log, []string{"a"})
	require.NoError(t, err)
	format := &slowApplyFormat{ConfigurationFormat: flagdformat.NewFormat(st, log)}
	rt := &Runtime{
		Logger:          log,
		Formats:         map[string]configformat.ConfigurationFormat{"a": format},
		DefaultFormat:   flagdformat.NewFormat(st, log),
		Syncs:           []coresync.ISync{one, two},
		Endpoints:       []NamedEndpoint{{Type: "blocking", Endpoint: blockingEndpoint{stop: make(chan struct{})}}},
		sourceReadiness: map[string]bool{"a": false},
		store:           st,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- rt.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(resetTimeout):
			t.Error("Run did not return")
		}
	})
	waitCtx, waitCancel := context.WithTimeout(ctx, 4*resetTimeout)
	defer waitCancel()
	require.NoError(t, rt.WaitAccepted(waitCtx, "a", "v0"))
	require.Eventually(t, func() bool {
		one.mu.Lock()
		defer one.mu.Unlock()
		two.mu.Lock()
		defer two.mu.Unlock()
		return one.data != nil && two.data != nil
	}, resetTimeout, time.Millisecond)
	// every delivery of a round has reached the format
	handled := func(n int32) {
		t.Helper()
		require.Eventually(t, func() bool { return format.returned.Load() == n }, resetTimeout, time.Millisecond)
	}
	handled(2)

	for i := 1; i <= 100; i++ {
		v, key := fmt.Sprint("v", i), fmt.Sprint("f", i)
		for _, s := range []*fakeSource{one, two} {
			s.set(flagsJSON(key), v)
		}
		var wg gosync.WaitGroup
		for _, s := range []*fakeSource{one, two} {
			wg.Add(1)
			go func() { defer wg.Done(); s.push(waitCtx) }()
		}
		wg.Wait()
		require.NoError(t, rt.WaitAccepted(waitCtx, "a", v))
		// both deliveries of this round carry the same content, and none of an earlier round is left
		requireStoreHolds(t, st, key, v)
		handled(int32(2*i + 2))
		// the last one accepted is the one WaitAccepted names
		require.Eventually(t, func() bool {
			rt.mu.Lock()
			defer rt.mu.Unlock()
			return rt.accepted["a"] == v
		}, resetTimeout, time.Millisecond)
		requireStoreHolds(t, st, key, v)
	}
	require.Equal(t, int32(1), format.maxActive.Load(), "Accept ran twice at once for one source")
}

func requireStoreHolds(t *testing.T, st *store.Store, key, version string) {
	t.Helper()
	flags, _, err := st.GetAll(context.Background(), &store.Selector{})
	require.NoError(t, err)
	require.Len(t, flags, 1)
	require.Equal(t, key, flags[0].Key, "WaitAccepted names version %s, the store holds another", version)
}

// Reset does not wait for a stuck format until its context ends: once the delivery loops have had the barrier budget,
// it returns an error that names the source whose delivery has not returned. A Reset after the format returned works.
func TestResetNamesTheSourceOfAStuckFormat(t *testing.T) {
	_, _, _, rt, stuck := stuckRuntime(t)
	old := resetBarrierBudget
	resetBarrierBudget = 300 * time.Millisecond
	t.Cleanup(func() { resetBarrierBudget = old })

	ctx, cancel := context.WithTimeout(context.Background(), resetTimeout)
	defer cancel()
	began := time.Now()
	err := rt.Reset(ctx)
	require.Error(t, err)
	require.NoError(t, ctx.Err(), "Reset waited for its context")
	require.Less(t, time.Since(began), 5*time.Second)
	require.ErrorIs(t, err, errDeliveryStuck)
	require.ErrorContains(t, err, `"slow"`)
	require.NotContains(t, err.Error(), `"fast"`)

	// a Reset after the format returned (the stale marker is covered by TestStaleMarkerDoesNotPassTheNextBarrier)
	stuck.free()
	require.NoError(t, rt.Reset(ctx))
}

// A marker that an earlier Reset left in a channel, because it gave up while the loop was stuck, must not count toward
// the barrier of the next Reset: the new barrier would pass before the deliveries queued ahead of its own markers were
// handled.
func TestStaleMarkerDoesNotPassTheNextBarrier(t *testing.T) {
	rt := &Runtime{}
	ch := make(chan coresync.DataSync, 2)
	stopped := make(chan struct{})

	// the first barrier queues its marker, then gives up
	expired, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, rt.awaitBarrier(expired, []chan coresync.DataSync{ch}, stopped), context.DeadlineExceeded)
	stale := <-ch
	require.Equal(t, barrierSource, stale.Source)

	passed := make(chan error, 1)
	go func() { passed <- rt.awaitBarrier(context.Background(), []chan coresync.DataSync{ch}, stopped) }()
	current := <-ch
	require.NotEqual(t, stale.Version, current.Version, "each barrier numbers its markers")

	rt.passBarrier(stale.Version)
	select {
	case <-passed:
		t.Fatal("the marker of an earlier Reset passed the barrier of this one")
	case <-time.After(100 * time.Millisecond):
	}
	rt.passBarrier(current.Version)
	select {
	case err := <-passed:
		require.NoError(t, err)
	case <-time.After(resetTimeout):
		t.Fatal("the marker of this barrier did not pass it")
	}
}
