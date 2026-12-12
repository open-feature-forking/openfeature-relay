package flagd

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
)

const fuzzSource = "fuzzSource"

// maxFuzzEvalTime only catches blow-ups; an evaluation takes microseconds.
const maxFuzzEvalTime = 2 * time.Second

type fuzzResult struct {
	value   string
	variant string
	reason  string
	err     string
}

func fuzzResolve(t *testing.T, targeting, evalContext string) (fuzzResult, bool) {
	t.Helper()
	var ctxMap map[string]any
	if err := json.Unmarshal([]byte(evalContext), &ctxMap); err != nil {
		return fuzzResult{}, false
	}
	if !json.Valid([]byte(targeting)) {
		return fuzzResult{}, false
	}
	je, err := setupEvaluator(fuzzSource, []model.Flag{{
		Key: "f", State: "ENABLED", DefaultVariant: "fallback",
		Variants:  map[string]any{"a": "A", "b": "B", "c": "C", "fallback": "F"},
		Targeting: []byte(targeting),
	}})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	value, variant, reason, _, rerr := je.ResolveStringValue(context.Background(), "default", "f", ctxMap)
	if d := time.Since(start); d > maxFuzzEvalTime {
		t.Fatalf("evaluation took %s for targeting %q", d, targeting)
	}
	res := fuzzResult{value: value, variant: variant, reason: string(reason)}
	if rerr != nil {
		res.err = rerr.Error()
	}
	return res, true
}

// FuzzCustomOperators evaluates a targeting rule with fractional, sem_ver, starts_with and ends_with
// against a context twice: the result is the same, and a resolved variant is one the flag defines.
func FuzzCustomOperators(f *testing.F) {
	ctx := `{"targetingKey":"user-1","email":"user@faas.com","version":"1.2.3","tier":"premium","n":1}`
	for _, targeting := range []string{
		`{"if":[{"sem_ver":["1.0.0",">","0.1.0"]},"a","b"]}`,
		`{"if":[{"sem_ver":[{"var":"version"},"^","1.5.6"]},"a","b"]}`,
		`{"if":[{"sem_ver":[1.2,"=","1.2"]},"a","b"]}`,
		`{"if":[{"sem_ver":[1,"=","v1.0.0"]},"a","b"]}`,
		`{"if":[{"sem_ver":["1.2.3","~","1.2.6"]},"a","b"]}`,
		`{"if":[{"sem_ver":["not","<","a version"]},"a","b"]}`,
		`{"if":[{"starts_with":[{"var":"email"},"user@faas"]},"a","b"]}`,
		`{"if":[{"ends_with":[{"var":"email"},"faas.com"]},"a","b"]}`,
		`{"if":[{"starts_with":[1,"1"]},"a","b"]}`,
		`{"fractional":[{"var":"targetingKey"},["a",50],["b",50]]}`,
		`{"fractional":["a",["b",1],["c",1]]}`,
		`{"fractional":[["a",25],["b",25],["c",50]]}`,
		`{"fractional":[{"var":"targetingKey"},["a",1e30],["b",1]]}`,
		`{"fractional":[{"var":"targetingKey"},["a",1.5],["b",1]]}`,
		`{"fractional":[{"var":"targetingKey"},["a",-5],["b",1]]}`,
		`{"fractional":[{"var":"targetingKey"},["a",2147483647],["b",1]]}`,
		`{"fractional":[{"cat":[{"var":"$flagd.flagKey"},{"var":"targetingKey"}]},["a",null],["b"]]}`,
		`{"fractional":[{"var":"missing"},["a",1]]}`,
		`{"fractional":[]}`, `{"sem_ver":[]}`, `{"starts_with":[]}`, `{"ends_with":[null,null]}`, `"a"`, `null`,
	} {
		f.Add(targeting, ctx)
	}
	f.Fuzz(func(t *testing.T, targeting, evalContext string) {
		if len(targeting) > 1<<14 || len(evalContext) > 1<<14 {
			t.Skip()
		}
		first, ok := fuzzResolve(t, targeting, evalContext)
		if !ok {
			t.Skip()
		}
		second, _ := fuzzResolve(t, targeting, evalContext)
		if first != second {
			t.Fatalf("evaluating %q twice differs: %+v / %+v", targeting, first, second)
		}
		if first.err == "" {
			switch first.variant {
			case "a", "b", "c", "fallback", "":
			default:
				t.Fatalf("variant %q is not defined by the flag (targeting %q)", first.variant, targeting)
			}
		}
	})
}

// FuzzFractionalWeights builds the distribution from fuzzed weights: the evaluation does not panic, is
// repeatable, and with valid weights picks one of the variants given a non-zero weight.
func FuzzFractionalWeights(f *testing.F) {
	f.Add("user-1", 50.0, 50.0, 0.0)
	f.Add("user-2", 1e30, 1.0, 0.0)
	f.Add("user-3", 1.5, 1.0, 0.0)
	f.Add("user-4", -5.0, 1.0, 0.0)
	f.Add("user-5", 2147483647.0, 1.0, 0.0)
	f.Add("user-6", 2147483648.0, 0.0, 0.0)
	f.Add("user-7", math.Exp2(63), 1.0, 0.0)
	f.Add("user-8", 0.0, 0.0, 0.0)
	f.Add("", 1.0, 1.0, 1.0)
	f.Fuzz(func(t *testing.T, key string, wa, wb, wc float64) {
		for _, w := range []float64{wa, wb, wc} {
			if math.IsNaN(w) || math.IsInf(w, 0) {
				t.Skip()
			}
		}
		rule, err := json.Marshal(map[string]any{"fractional": []any{key, []any{"a", wa}, []any{"b", wb}, []any{"c", wc}}})
		if err != nil {
			t.Skip()
		}
		first, _ := fuzzResolve(t, string(rule), `{}`)
		second, _ := fuzzResolve(t, string(rule), `{}`)
		if !reflect.DeepEqual(first, second) {
			t.Fatalf("evaluation of %s is not repeatable", rule)
		}
		whole := func(w float64) bool { return w == math.Trunc(w) && w < 1<<31 }
		if !(whole(wa) && whole(wb) && whole(wc)) {
			return
		}
		clamp := func(w float64) float64 { return math.Max(w, 0) }
		if clamp(wa)+clamp(wb)+clamp(wc) > math.MaxInt32 {
			return
		}
		// valid weights: the variant is one with a positive weight, or the fallback when all weigh zero
		switch first.variant {
		case "a":
			if wa <= 0 {
				t.Fatalf("variant a chosen with weight %v", wa)
			}
		case "b":
			if wb <= 0 {
				t.Fatalf("variant b chosen with weight %v", wb)
			}
		case "c":
			if wc <= 0 {
				t.Fatalf("variant c chosen with weight %v", wc)
			}
		case "fallback":
			if clamp(wa)+clamp(wb)+clamp(wc) > 0 {
				t.Fatalf("fell back although weights %v %v %v are valid", wa, wb, wc)
			}
		default:
			t.Fatalf("unexpected result %+v", first)
		}
	})
}
