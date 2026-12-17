package flagdwasm

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	flagdformat "github.com/open-feature-forking/openfeature-relay/configformat/flagd"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	fe "github.com/open-feature/flagd-evaluator/go"
	"github.com/stretchr/testify/require"
)

// rig is an evaluator over a store with the given sources, its flagd format and a record of what it forgot.
type rig struct {
	ev     *Evaluator
	st     *store.Store
	format *flagdformat.Format

	mu        sync.Mutex
	forgotten []string // keys of the forgotten prepared flags
}

func newRig(t *testing.T, sources ...string) *rig {
	t.Helper()
	log := logger.NewLogger(nil, false)
	st, err := store.NewStore(log, sources)
	require.NoError(t, err)
	r := &rig{st: st, format: flagdformat.NewFormat(st, log)}
	r.ev, err = newEvaluator(log, st, func(flags ...fe.PreparedFlag) {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, p := range flags {
			r.forgotten = append(r.forgotten, p.Key())
		}
	}, defaultSettings)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, r.ev.Close()) })
	// the watch's first result is swept once
	require.Eventually(t, func() bool { return r.ev.memo.generation() > 0 }, 5*time.Second, time.Millisecond)
	return r
}

// deliver applies the configuration and waits for the sweep that follows the change of the flags.
func (r *rig) deliver(t *testing.T, source, data string, incremental bool) {
	t.Helper()
	gen := r.ev.memo.generation()
	require.NoError(t, deliverTo(r.format, source, data, incremental))
	require.Eventually(t, func() bool { return r.ev.memo.generation() > gen }, 5*time.Second, time.Millisecond)
}

func (r *rig) forgottenKeys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.forgotten...)
}

func (r *rig) eval(t *testing.T, key string, selector string, ctx map[string]any) evaluator.Result {
	t.Helper()
	req := evaluator.Request{FlagKey: key, Context: ctx}
	if selector != "" {
		sel, err := store.NewSelector(selector)
		require.NoError(t, err)
		req.Selector = sel
	}
	res, _, err := r.ev.Evaluate(context.Background(), req, nil)
	require.NoError(t, err)
	require.Len(t, res, 1)
	return res[0]
}

// targeted is a flag whose variant depends on the context, so it goes through flagd-evaluator's compile cache.
func targeted(key, onValue string) string {
	return fmt.Sprintf(`%q: {"state": "ENABLED", "defaultVariant": "off",
	  "variants": {"on": %q, "off": "off"},
	  "targeting": {"if": [{"==": [{"var": "user"}, "alice"]}, "on", "off"]}}`, key, onValue)
}

func TestPreparesEachDefinitionOnce(t *testing.T) {
	r := newRig(t, "a.json")
	r.deliver(t, "a.json", `{"flags": {`+targeted("t", "v1")+`}}`, false)
	for range 5 {
		require.Equal(t, "v1", r.eval(t, "t", "", map[string]any{"user": "alice"}).Value)
	}
	require.Equal(t, 1, r.ev.memo.len())
}

func TestForgetsAChangedFlag(t *testing.T) {
	r := newRig(t, "a.json")
	r.deliver(t, "a.json", `{"flags": {`+targeted("t", "v1")+`, `+targeted("u", "u1")+`}}`, false)
	require.Equal(t, "v1", r.eval(t, "t", "", map[string]any{"user": "alice"}).Value)
	require.Equal(t, "u1", r.eval(t, "u", "", map[string]any{"user": "alice"}).Value)

	r.deliver(t, "a.json", `{"flags": {`+targeted("t", "v2")+`, `+targeted("u", "u1")+`}}`, false)
	require.Eventually(t, func() bool { return len(r.forgottenKeys()) == 1 }, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, []string{"t"}, r.forgottenKeys(), "only the changed flag is forgotten")
	require.Equal(t, "v2", r.eval(t, "t", "", map[string]any{"user": "alice"}).Value)
	require.Equal(t, 2, r.ev.memo.len())
}

func TestForgetsARemovedFlag(t *testing.T) {
	r := newRig(t, "a.json")
	r.deliver(t, "a.json", `{"flags": {`+targeted("t", "v1")+`, `+targeted("gone", "g")+`}}`, false)
	require.Equal(t, "g", r.eval(t, "gone", "", map[string]any{"user": "alice"}).Value)
	require.Equal(t, "v1", r.eval(t, "t", "", map[string]any{"user": "alice"}).Value)

	r.deliver(t, "a.json", `{"flags": {`+targeted("t", "v1")+`}}`, false)
	require.Eventually(t, func() bool { return len(r.forgottenKeys()) == 1 }, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, []string{"gone"}, r.forgottenKeys())
	require.Equal(t, 1, r.ev.memo.len())
	require.Equal(t, model.FlagNotFoundErrorCode, r.eval(t, "gone", "", nil).ErrorCode)
}

// Identical definitions in two sources share one fingerprint and one prepared flag.
func TestSourcesShareAPreparedFlag(t *testing.T) {
	r := newRig(t, "a.json", "b.json")
	for _, source := range []string{"a.json", "b.json"} {
		r.deliver(t, source, `{"flags": {`+targeted("t", "v")+`}}`, false)
		require.Equal(t, "v", r.eval(t, "t", "source="+source, map[string]any{"user": "alice"}).Value)
	}
	require.Equal(t, 1, r.ev.memo.len())
	r.ev.sweep()
	require.Equal(t, 1, r.ev.memo.len())
	require.Empty(t, r.forgottenKeys())
}

// One evaluator serves many flag sets and sources, each through its selector or by priority.
func TestServesManyFlagSetsAndSelectors(t *testing.T) {
	const sets = 20
	r := newRig(t, "low.json", "high.json")
	for i := range sets {
		set := fmt.Sprintf("set-%d", i)
		r.deliver(t, "low.json", fmt.Sprintf(`{"metadata": {"flagSetId": %q, "team": %q}, "flags": {%s}}`,
			set, set, targeted("t", "low-"+set)), true)
	}
	r.deliver(t, "high.json", `{"flags": {`+targeted("t", "high")+`}}`, false)

	for i := range sets {
		set := fmt.Sprintf("set-%d", i)
		res := r.eval(t, "t", "flagSetId="+set, map[string]any{"user": "alice"})
		require.Equal(t, "low-"+set, res.Value)
		require.Equal(t, set, res.FlagSet)
		require.Equal(t, set, res.Metadata["team"], "the flag set's metadata reaches the result")
		require.Equal(t, "off", r.eval(t, "t", "flagSetId="+set, map[string]any{"user": "bob"}).Value)
	}
	require.Equal(t, "high", r.eval(t, "t", "source=high.json", map[string]any{"user": "alice"}).Value)
	require.Equal(t, "high", r.eval(t, "t", "", map[string]any{"user": "alice"}).Value, "the higher-priority source wins")
	require.Equal(t, sets+1, r.ev.memo.len())

	bulk, _, err := r.ev.Evaluate(context.Background(), evaluator.Request{Bulk: true, Context: map[string]any{"user": "alice"}}, nil)
	require.NoError(t, err)
	require.Len(t, bulk, sets+1, "one entry per flag set")
}

// Evaluations running while the flags change see either definition, never an error, and the memo ends with the
// last one.
func TestEvaluatesWhileTheFlagsChange(t *testing.T) {
	r := newRig(t, "a.json")
	config := func(round int) string {
		return fmt.Sprintf(`{"flags": {%s, %s, "static": {"state": "ENABLED", "defaultVariant": "v", "variants": {"v": %d}}}}`,
			targeted("t", fmt.Sprintf("r%d", round)), targeted("u", "u"), round)
	}
	r.deliver(t, "a.json", config(0), false)

	const rounds = 30
	var stop atomic.Bool
	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				key := []string{"t", "u", "static"}[w%3]
				res, _, err := r.ev.Evaluate(context.Background(),
					evaluator.Request{FlagKey: key, Context: map[string]any{"user": "alice"}}, nil)
				if err != nil || len(res) != 1 || res[0].ErrorCode != "" || !res[0].HasValue {
					select {
					case errs <- fmt.Sprintf("%s: %+v %v", key, res, err):
					default:
					}
				}
			}
		}()
	}
	for round := 1; round <= rounds; round++ {
		r.deliver(t, "a.json", config(round), false)
		time.Sleep(time.Millisecond)
	}
	stop.Store(true)
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}

	require.Equal(t, fmt.Sprintf("r%d", rounds), r.eval(t, "t", "", map[string]any{"user": "alice"}).Value)
	require.Eventually(t, func() bool {
		r.ev.sweep()
		return r.ev.memo.len() <= 3
	}, 5*time.Second, 10*time.Millisecond)
}

// After Close every evaluation is GENERAL, as flagd-evaluator answers a closed evaluator: for a flag prepared before
// and for one never prepared.
func TestEvaluationsAfterCloseAreGeneralErrors(t *testing.T) {
	r := newRig(t, "a.json")
	r.deliver(t, "a.json", `{"flags": {`+targeted("hit", "v")+`, `+targeted("miss", "v")+`}}`, false)
	require.Equal(t, "v", r.eval(t, "hit", "", map[string]any{"user": "alice"}).Value)
	require.NoError(t, r.ev.Close())
	for _, key := range []string{"hit", "miss"} {
		res := r.eval(t, key, "", map[string]any{"user": "alice"})
		require.Equal(t, model.ErrorReason, res.Reason, key)
		require.Equal(t, model.GeneralErrorCode, res.ErrorCode, key)
	}
}

// An evaluation whose store view predates a sweep keeps no memo entry: its fingerprint may be one the sweep dropped,
// and it would stay until the next change of the flags.
func TestAStaleViewAddsNoEntryAfterTheSweep(t *testing.T) {
	r := newRig(t, "a.json")
	r.deliver(t, "a.json", `{"flags": {`+targeted("t", "v1")+`}}`, false)
	view := snapshot{gen: r.ev.memo.generation()}
	view.View = r.st.View()
	stale, _, err := view.Get("t", nil)
	require.NoError(t, err)

	r.deliver(t, "a.json", `{"flags": {`+targeted("t", "v2")+`}}`, false)
	r.ev.sweep()
	_, _, err = r.ev.prepared(view, stale)
	require.NoError(t, err)
	require.Zero(t, r.ev.memo.len(), "the stale flag's prepared form is not kept")

	require.Equal(t, "v2", r.eval(t, "t", "", map[string]any{"user": "alice"}).Value)
	require.Equal(t, 1, r.ev.memo.len())
}

// Evaluations racing with changes leave only live entries once the flags stop changing and the last sweep ran.
func TestRacingEvaluationsLeaveOnlyLiveEntries(t *testing.T) {
	r := newRig(t, "a.json")
	config := func(round int) string {
		return fmt.Sprintf(`{"flags": {%s}}`, targeted("t", fmt.Sprintf("r%d", round)))
	}
	r.deliver(t, "a.json", config(0), false)
	var stop atomic.Bool
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				_, _, _ = r.ev.Evaluate(context.Background(),
					evaluator.Request{FlagKey: "t", Context: map[string]any{"user": "alice"}}, nil)
			}
		}()
	}
	for round := 1; round <= 50; round++ {
		r.deliver(t, "a.json", config(round), false)
		r.ev.sweep()
	}
	stop.Store(true)
	wg.Wait()
	r.ev.sweep()
	require.LessOrEqual(t, r.ev.memo.len(), 1)
	r.ev.memo.mu.RLock()
	defer r.ev.memo.mu.RUnlock()
	live := map[string]struct{}{}
	for _, d := range r.st.View().Documents("flagd", "a.json") {
		for _, fp := range d.Value.(map[string]string) {
			live[fp] = struct{}{}
		}
	}
	for fp := range r.ev.memo.byFP {
		require.Contains(t, live, fp)
	}
}

// Dropping an entry forgets its compiled form only when no kept entry is the same prepared flag.
func TestRetainKeepsACompiledFormAKeptEntryShares(t *testing.T) {
	engine, err := fe.NewFlagEvaluator(fe.WithPermissiveValidation())
	require.NoError(t, err)
	t.Cleanup(func() { _ = engine.Close() })
	prepare := func(onValue string) fe.PreparedFlag {
		flags, err := engine.PrepareFlags(`{"flags": {` + targeted("t", onValue) + `}}`)
		require.NoError(t, err)
		return flags["t"]
	}
	var forgotten []fe.PreparedFlag
	m := newMemo(func(flags ...fe.PreparedFlag) { forgotten = append(forgotten, flags...) })
	shared, other := prepare("v1"), prepare("v2")
	m.put("fp-a", shared, 0)
	m.put("fp-b", shared, 0)
	m.put("fp-c", other, 0)

	m.retain(map[string]struct{}{"fp-a": {}})
	require.Equal(t, 1, m.len())
	require.Len(t, forgotten, 1, "fp-b shares fp-a's compiled form; only fp-c's is forgotten")
	require.True(t, forgotten[0].Same(other))
}

// UC-024 A2: a flag the evaluator cannot prepare resolves to PARSE_ERROR, and the other flags still resolve. flagd's
// format hands over only flags flagd-evaluator's permissive mode accepts, so the store record here is written directly:
// a variant JSON cannot encode.
func TestAFlagThatCannotBePreparedIsAParseError(t *testing.T) {
	r := newRig(t, "a.json", "b.json")
	r.deliver(t, "a.json", `{"flags": {`+targeted("t", "v")+`}}`, false)
	require.NoError(t, r.st.Apply(store.ApplyRequest{
		Format: "flagd", Source: "b.json",
		Flags: []model.Flag{{Key: "nan", State: "ENABLED", DefaultVariant: "x", Source: "b.json",
			Variants:  map[string]any{"x": math.NaN()},
			Targeting: []byte(`{"if": [true, "x", "x"]}`)}},
	}))
	res := r.eval(t, "nan", "", nil)
	require.Equal(t, model.ErrorReason, res.Reason)
	require.Equal(t, model.ParseErrorCode, res.ErrorCode)
	require.Equal(t, "v", r.eval(t, "t", "", map[string]any{"user": "alice"}).Value)
}

// A remembered rejection lives as long as its fingerprint: retain drops the rejections of definitions no document
// lists any more and keeps the others.
func TestRetainDropsRejectionsOfDefinitionsThatAreGone(t *testing.T) {
	m := newMemo(func(...fe.PreparedFlag) {})
	m.putFailure("gone", errors.New("rejected"), 0)
	m.putFailure("kept", errors.New("rejected"), 0)
	m.retain(map[string]struct{}{"kept": {}})
	_, ok := m.failure("gone")
	require.False(t, ok, "the rejection of a definition that is gone is dropped")
	_, ok = m.failure("kept")
	require.True(t, ok, "the rejection of a live definition is kept")
}
