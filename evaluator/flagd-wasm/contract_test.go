package flagdwasm

import (
	"context"
	"fmt"
	"sync"
	"testing"

	flagdformat "github.com/open-feature-forking/openfeature-relay/configformat/flagd"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator/evaluatortest"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"github.com/stretchr/testify/require"
)

// formats returns one flagd format per store, so that a test delivers through the format the evaluator reads.
func formats() func(st *store.Store) *flagdformat.Format {
	var mu sync.Mutex
	byStore := map[*store.Store]*flagdformat.Format{}
	return func(st *store.Store) *flagdformat.Format {
		mu.Lock()
		defer mu.Unlock()
		if f, ok := byStore[st]; ok {
			return f
		}
		f := flagdformat.NewFormat(st, logger.NewLogger(nil, false))
		byStore[st] = f
		return f
	}
}

func deliverTo(f *flagdformat.Format, source, data string, incremental bool) error {
	_, err := f.Accept(context.Background(), configformat.Input{Source: source, Data: data, IncrementalUpdate: incremental})
	return err
}

// samples are the flags of evaluator/flagd's contract samples, delivered through flagd's configuration format, and
// two flags whose targeting rule picks a variant other than the default without any context, so that the static
// values the contract checks include values flagd-evaluator's rules chose.
func samples() evaluatortest.Samples {
	formatOf := formats()
	flags := func(round int) string {
		return fmt.Sprintf(`{"flags": {
		  "static-bool": {"state": "ENABLED", "defaultVariant": "on", "variants": {"on": true, "off": false}},
		  "static-int": {"state": "ENABLED", "defaultVariant": "v", "variants": {"v": 10}},
		  "static-string": {"state": "ENABLED", "defaultVariant": "v", "variants": {"v": "s"}},
		  "rule-string": {"state": "ENABLED", "defaultVariant": "a", "variants": {"a": "alpha", "b": "beta"},
		    "targeting": {"if": [{"==": [{"var": "absent"}, null]}, "b", "a"]}},
		  "rule-bool": {"state": "ENABLED", "defaultVariant": "off", "variants": {"on": true, "off": false},
		    "targeting": {"if": [{"!": [{"var": "absent"}]}, "on", "off"]}},
		  "disabled": {"state": "DISABLED", "defaultVariant": "on", "variants": {"on": true, "off": false}},
		  "absent": {"state": "ENABLED", "variants": {"on": true, "off": false}},
		  "pair-a": {"state": "ENABLED", "defaultVariant": "v", "variants": {"v": %d}},
		  "pair-b": {"state": "ENABLED", "defaultVariant": "v", "variants": {"v": %d}}}}`, round, round)
	}
	deliver := func(st *store.Store, round int) error {
		return deliverTo(formatOf(st), evaluatortest.Source, flags(round), false)
	}
	return evaluatortest.Samples{
		Setup: func(st *store.Store) error {
			if err := deliver(st, 0); err != nil {
				return err
			}
			for _, set := range []string{"A", "B"} {
				data := fmt.Sprintf(`{"metadata": {"flagSetId": %q}, "flags": {
				  "shared": {"state": "ENABLED", "defaultVariant": "v", "variants": {"v": %q}}}}`, set, set)
				if err := deliverTo(formatOf(st), evaluatortest.Source, data, true); err != nil {
					return err
				}
			}
			return nil
		},
		Shared: &evaluatortest.SharedSample{Key: "shared", FlagSets: []string{"A", "B"}},
		Static: []evaluatortest.StaticSample{
			{Key: "static-bool", Hint: evaluator.TypeBool, Value: true},
			{Key: "static-int", Hint: evaluator.TypeInt, Value: 10.0},
			{Key: "static-string", Hint: evaluator.TypeString, Value: "s"},
			{Key: "rule-string", Hint: evaluator.TypeString, Value: "beta"},
			{Key: "rule-bool", Hint: evaluator.TypeBool, Value: true},
		},
		Disabled:      "disabled",
		AbsentDefault: "absent",
		Paired: &evaluatortest.PairedSample{
			Keys:  [2]string{"pair-a", "pair-b"},
			Write: deliver,
			Value: func(r evaluator.Result) (int, bool) {
				v, ok := r.Value.(float64)
				return int(v), ok
			},
		},
		// the samples hold no flag that depends on the request's attributes
		Without: []evaluatortest.Feature{evaluatortest.FeatureAttribute},
	}
}

func TestWASMEvaluatorPassesTheContract(t *testing.T) {
	evaluatortest.Run(t, closingFactory{t: t}, samples())
}

// closingFactory closes every evaluator it creates when the test ends.
type closingFactory struct{ t *testing.T }

func (closingFactory) Type() string                { return FactoryType }
func (closingFactory) ConfigurationFormat() string { return "flagd" }
func (f closingFactory) Create(s evaluator.Settings) (evaluator.Evaluator, error) {
	ev, err := Factory{}.Create(s)
	if err == nil {
		f.t.Cleanup(func() { _ = ev.(*Evaluator).Close() })
	}
	return ev, err
}

func TestFactory(t *testing.T) {
	f := NewFactory()
	require.Equal(t, "flagd", f.ConfigurationFormat())
	require.Equal(t, "flagd-wasm", f.Type())

	_, err := f.Create(evaluator.Settings{})
	require.Error(t, err)

	log := logger.NewLogger(nil, false)
	st, err := store.NewStore(log, []string{"src"})
	require.NoError(t, err)
	ev, err := f.Create(evaluator.Settings{Store: st, Logger: log})
	require.NoError(t, err)
	require.NoError(t, ev.(*Evaluator).Close())
	require.NoError(t, ev.(*Evaluator).Close(), "Close is idempotent")
}
