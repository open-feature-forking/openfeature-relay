package router

import (
	"context"
	"fmt"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/stretchr/testify/require"
)

// BenchmarkRouterBulkTwoRoutes pins #370 (item 7): a bulk request, and an explicit list of every key, over 10k flags
// that two routes win, must not cost time quadratic in the flags.
func BenchmarkRouterBulkTwoRoutes(b *testing.B) {
	const n = 10000
	keysA, keysB := make([]string, 0, n/2), make([]string, 0, n/2)
	flagsA, flagsB := map[string][]string{}, map[string][]string{}
	for i := 0; i < n; i++ {
		key := fmt.Sprintf("flag-%05d", i)
		if i%2 == 0 {
			keysA, flagsA[key] = append(keysA, key), []string{""}
		} else {
			keysB, flagsB[key] = append(keysB, key), []string{""}
		}
	}
	all := append(append([]string{}, keysA...), keysB...)
	st := newStore(b, []string{"low", "high"},
		delivery{"a", "low", map[string][]string{"": keysA}},
		delivery{"b", "high", map[string][]string{"": keysB}},
	)
	r, err := New(st, Route{"a", &fake{name: "a", flags: flagsA}}, Route{"b", &fake{name: "b", flags: flagsB}})
	require.NoError(b, err)

	for name, req := range map[string]evaluator.Request{
		"bulk":     {Bulk: true},
		"key list": {FlagKeys: all},
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				out, _, err := r.Evaluate(context.Background(), req, nil)
				if err != nil || len(out) != n {
					b.Fatalf("got %d results, err %v", len(out), err)
				}
			}
		})
	}
}
