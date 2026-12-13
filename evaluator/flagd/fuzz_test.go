package flagd

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	"github.com/twmb/murmur3"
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

// FuzzFractionalWeights builds the distribution from fuzzed weights: the evaluation does not panic, is repeatable,
// and with valid weights picks the variant an independent computation of the bucket names.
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
		if !(whole(wa) && whole(wb) && whole(wc)) || !utf8.ValidString(key) {
			return
		}
		clamp := func(w float64) int64 { return int64(math.Max(w, 0)) }
		weights := []int64{clamp(wa), clamp(wb), clamp(wc)}
		total := weights[0] + weights[1] + weights[2]
		if total > math.MaxInt32 {
			return
		}
		// the expected variant, computed without the evaluator: murmur3 of the CBOR text string of the key, scaled to
		// the total weight, then the first variant whose cumulative weight is above the bucket
		want := "fallback"
		if total > 0 {
			bucket := uint64(murmur3.Sum32(cborText(key))) * uint64(total) >> 32
			var end uint64
			for i, name := range []string{"a", "b", "c"} {
				end += uint64(weights[i])
				if bucket < end {
					want = name
					break
				}
			}
		}
		if first.variant != want || first.err != "" {
			t.Fatalf("%s resolved to %+v, want variant %s", rule, first, want)
		}
	})
}

// cborText is the RFC 8949 encoding of a text string, written out so the expected bucket does not depend on the
// encoder of the code under test.
func cborText(s string) []byte {
	n := len(s)
	var head []byte
	switch {
	case n < 24:
		head = []byte{0x60 | byte(n)}
	case n < 1<<8:
		head = []byte{0x78, byte(n)}
	case n < 1<<16:
		head = []byte{0x79, byte(n >> 8), byte(n)}
	default:
		head = []byte{0x7a, byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
	}
	return append(head, s...)
}

// FuzzOperatorArguments builds the arguments of sem_ver, starts_with and ends_with with json.Marshal, so every
// execution reaches an operator. Plain string arguments of starts_with and ends_with are checked against strings.
func FuzzOperatorArguments(f *testing.F) {
	f.Add(uint8(0), uint8(0), "user@faas.com", "user@faas", 1.0)
	f.Add(uint8(1), uint8(0), "user@faas.com", "faas.com", 1.0)
	f.Add(uint8(2), uint8(0), "1.2.3", ">=", 1.0)
	f.Add(uint8(2), uint8(5), "v1.2", "^", 1.2)
	f.Add(uint8(0), uint8(3), "", "", 0.0)
	f.Add(uint8(1), uint8(9), "x", "x", -1.0)
	f.Fuzz(func(t *testing.T, op, modes uint8, s1, s2 string, n float64) {
		if math.IsNaN(n) || math.IsInf(n, 0) || !utf8.ValidString(s1) || !utf8.ValidString(s2) {
			t.Skip()
		}
		// kinds: 0 string, 1 number, 2 context variable, 3 null
		arg := func(kind uint8, s string) any {
			switch kind % 4 {
			case 1:
				return n
			case 2:
				return map[string]any{"var": "v"}
			case 3:
				return nil
			}
			return s
		}
		k1, k2, k3 := modes&3, (modes>>2)&3, (modes>>4)&3
		var rule map[string]any
		name := [...]string{"starts_with", "ends_with", "sem_ver"}[op%3]
		if name == "sem_ver" {
			rule = map[string]any{name: []any{arg(k1, s1), s2, arg(k3, s1)}}
		} else {
			rule = map[string]any{name: []any{arg(k1, s1), arg(k2, s2)}}
		}
		targeting, err := json.Marshal(map[string]any{"if": []any{rule, "a", "b"}})
		if err != nil {
			t.Skip()
		}
		evalContext, _ := json.Marshal(map[string]any{"v": s1})
		first, _ := fuzzResolve(t, string(targeting), string(evalContext))
		second, _ := fuzzResolve(t, string(targeting), string(evalContext))
		if first != second {
			t.Fatalf("evaluating %s twice differs: %+v / %+v", targeting, first, second)
		}
		switch first.variant {
		case "a", "b", "fallback":
		default:
			t.Fatalf("variant %q is not defined by the flag (%s)", first.variant, targeting)
		}
		if name != "sem_ver" && k1 == 0 && k2 == 0 && s1 != "" && s2 != "" {
			match := strings.HasPrefix(s1, s2)
			if name == "ends_with" {
				match = strings.HasSuffix(s1, s2)
			}
			want := "b"
			if match {
				want = "a"
			}
			if first.variant != want {
				t.Fatalf("%s: variant %s, want %s", targeting, first.variant, want)
			}
		}
	})
}

type testVersion struct {
	major, minor, patch int
	pre                 []string
}

func (v testVersion) String() string {
	out := fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch)
	if len(v.pre) > 0 {
		out += "-" + strings.Join(v.pre, ".")
	}
	return out
}

var preIdentifier = regexp.MustCompile(`^(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)$`)

// parsePre accepts the pre-release of SemVer 2.0.0 section 9.
func parsePre(s string) ([]string, bool) {
	if s == "" {
		return nil, true
	}
	ids := strings.Split(s, ".")
	for _, id := range ids {
		if !preIdentifier.MatchString(id) {
			return nil, false
		}
	}
	return ids, true
}

func isNumeric(id string) bool {
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return id != ""
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// compareVersions is SemVer 2.0.0 section 11, written out for the test.
func compareVersions(a, b testVersion) int {
	for _, c := range []int{cmpInt(a.major, b.major), cmpInt(a.minor, b.minor), cmpInt(a.patch, b.patch)} {
		if c != 0 {
			return c
		}
	}
	switch {
	case len(a.pre) == 0 && len(b.pre) == 0:
		return 0
	case len(a.pre) == 0:
		return 1
	case len(b.pre) == 0:
		return -1
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		x, y := a.pre[i], b.pre[i]
		xNumeric, yNumeric := isNumeric(x), isNumeric(y)
		switch {
		case xNumeric && yNumeric:
			// identifiers have no leading zeros, so the longer one is the larger number, whatever its size
			if c := cmpInt(len(x), len(y)); c != 0 {
				return c
			}
			if c := strings.Compare(x, y); c != 0 {
				return c
			}
		case xNumeric:
			return -1
		case yNumeric:
			return 1
		default:
			if c := strings.Compare(x, y); c != 0 {
				return c
			}
		}
	}
	return cmpInt(len(a.pre), len(b.pre))
}

// FuzzSemVerOperators evaluates sem_ver with versions built from numbers and a pre-release, for every operator, and
// compares the result with a comparison written for the test.
func FuzzSemVerOperators(f *testing.F) {
	for op := uint8(0); op < 8; op++ {
		f.Add(op, uint8(1), uint8(2), uint8(3), "", uint8(1), uint8(2), uint8(3), "") // equal
		f.Add(op, uint8(1), uint8(2), uint8(3), "", uint8(1), uint8(2), uint8(4), "")
		f.Add(op, uint8(2), uint8(0), uint8(0), "", uint8(1), uint8(9), uint8(9), "")
		f.Add(op, uint8(1), uint8(2), uint8(3), "alpha.1", uint8(1), uint8(2), uint8(3), "alpha.beta")
		f.Add(op, uint8(1), uint8(2), uint8(3), "rc.1", uint8(1), uint8(2), uint8(3), "")
		f.Add(op, uint8(1), uint8(0), uint8(0), "1000000000000000000000", uint8(1), uint8(0), uint8(0), "99999999999999999999")
		f.Add(op, uint8(1), uint8(0), uint8(0), "99999999999999999999", uint8(1), uint8(0), uint8(0), "1000000000000000000000")
	}
	ops := []string{"=", "!=", "<", "<=", ">", ">=", "^", "~"}
	f.Fuzz(func(t *testing.T, op, a1, a2, a3 uint8, preA string, b1, b2, b3 uint8, preB string) {
		pa, okA := parsePre(preA)
		pb, okB := parsePre(preB)
		if !okA || !okB {
			t.Skip()
		}
		a := testVersion{int(a1), int(a2), int(a3), pa}
		b := testVersion{int(b1), int(b2), int(b3), pb}
		operator := ops[int(op)%len(ops)]
		targeting, err := json.Marshal(map[string]any{"if": []any{
			map[string]any{"sem_ver": []any{a.String(), operator, b.String()}}, "a", "b"}})
		if err != nil {
			t.Fatal(err)
		}
		got, _ := fuzzResolve(t, string(targeting), `{}`)

		c := compareVersions(a, b)
		var want bool
		switch operator {
		case "=":
			want = c == 0
		case "!=":
			want = c != 0
		case "<":
			want = c < 0
		case "<=":
			want = c <= 0
		case ">":
			want = c > 0
		case ">=":
			want = c >= 0
		case "^":
			want = a.major == b.major
		case "~":
			want = a.major == b.major && a.minor == b.minor
		}
		wantVariant := "b"
		if want {
			wantVariant = "a"
		}
		if got.variant != wantVariant || got.err != "" {
			t.Fatalf("%s: %+v, want variant %s", targeting, got, wantVariant)
		}
	})
}
