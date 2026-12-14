package flagd

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

const refFlag = `"state":"ENABLED","variants":{"on":true,"off":false},"defaultVariant":"off"`

func refDoc(targeting, evaluators string) string {
	return fmt.Sprintf(`{"flags":{"f":{%s,"targeting":%s}},"$evaluators":{%s}}`, refFlag, targeting, evaluators)
}

func observedValidator() (*Validator, *observer.ObservedLogs) {
	core, logs := observer.New(zap.WarnLevel)
	return NewValidator(logger.NewLogger(zap.New(core), false)), logs
}

func TestNestedRefsAlwaysResolve(t *testing.T) {
	v, _ := observedValidator()
	doc := refDoc(`{"if":[{"$ref":"b"},"on","off"]}`, `"a":{"==":[1,1]},"b":{"and":[{"$ref":"a"}]}`)
	want := `{"if":[{"and":[{"==":[1,1]}]},"on","off"]}`
	for i := 0; i < 200; i++ {
		d, err := v.Validate(configformat.Input{Source: "s", Data: doc})
		if err != nil {
			t.Fatal(err)
		}
		if got := string(d.Flags[0].Targeting); got != want {
			t.Fatalf("run %d: targeting %s, want %s", i, got, want)
		}
	}
}

func TestIdenticalDeliveriesKeepOneVersion(t *testing.T) {
	log := logger.NewLogger(zap.NewNop(), false)
	st, err := store.NewStore(log, []string{"s"})
	if err != nil {
		t.Fatal(err)
	}
	f := NewFormat(st, log)
	doc := refDoc(`{"if":[{"$ref":"b"},"on","off"]}`, `"a":{"==":[1,1]},"b":{"and":[{"$ref":"a"}]}`)
	versions := map[string]bool{}
	for i := 0; i < 50; i++ {
		r, err := f.Accept(context.Background(), configformat.Input{Source: "s", Data: doc})
		if err != nil {
			t.Fatal(err)
		}
		versions[r.Documents[0].Version] = true
		if i > 0 && len(r.Documents[0].Updated) > 0 {
			t.Fatalf("delivery %d reported Updated %v", i, r.Documents[0].Updated)
		}
	}
	if len(versions) != 1 {
		t.Fatalf("%d distinct versions for identical deliveries", len(versions))
	}
}

// A reference to an evaluator that does not exist stays in the targeting, as released flagd leaves it,
// and is reported with a warning.
func TestMissingRefIsKeptAndWarned(t *testing.T) {
	v, logs := observedValidator()
	doc := refDoc(`{"if":[{"$ref":"nope"},"on","off"]}`, ``)
	d, err := v.Validate(configformat.Input{Source: "s", Data: doc})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(d.Flags[0].Targeting), `{"if":[{"$ref":"nope"},"on","off"]}`; got != want {
		t.Fatalf("targeting %s, want %s", got, want)
	}
	found := false
	for _, e := range logs.All() {
		if strings.Contains(e.Message, "nope") {
			found = true
		}
	}
	if !found {
		t.Fatal("no warning names the missing evaluator")
	}
}

// A cycle is accepted as in flagd: its references stay unresolved, one warning names the cycle, and a flag
// that does not use the cycle is unaffected.
func TestCyclicRefsStayUnresolved(t *testing.T) {
	for name, tc := range map[string]struct{ evs, cycle, targeting string }{
		"self":  {`"a":{"and":[{"$ref":"a"}]}`, "a -> a", `{"$ref":"a"}`},
		"two":   {`"a":{"and":[{"$ref":"b"}]},"b":{"and":[{"$ref":"a"}]}`, "a -> b -> a", `{"$ref":"a"}`},
		"three": {`"a":{"and":[{"$ref":"b"}]},"b":{"and":[{"$ref":"c"}]},"c":{"or":[{"$ref":"a"}]}`, "a -> b -> c -> a", `{"$ref":"a"}`},
	} {
		t.Run(name, func(t *testing.T) {
			for i := 0; i < 50; i++ {
				v, logs := observedValidator()
				doc := fmt.Sprintf(`{"flags":{"cyc":{%s,"targeting":{"$ref":"a"}},"ok":{%s,"targeting":{"$ref":"fine"}}},"$evaluators":{%s,"fine":{"==":[1,1]}}}`,
					refFlag, refFlag, tc.evs)
				d, err := v.Validate(configformat.Input{Source: "s", Data: doc})
				if err != nil {
					t.Fatal(err)
				}
				got := map[string]string{}
				for _, f := range d.Flags {
					got[f.Key] = string(f.Targeting)
				}
				if got["ok"] != `{"==":[1,1]}` {
					t.Fatalf("flag outside the cycle: %s", got["ok"])
				}
				if got["cyc"] != tc.targeting {
					t.Fatalf("flag on the cycle: %s, want %s", got["cyc"], tc.targeting)
				}
				var warned []string
				for _, e := range logs.All() {
					if strings.Contains(e.Message, "cycle") {
						warned = append(warned, e.Message)
					}
				}
				if len(warned) != 1 || !strings.Contains(warned[0], "cycle "+tc.cycle+" in") {
					t.Fatalf("warnings %q, want one naming %q", warned, tc.cycle)
				}
			}
		})
	}
}

// An evaluator that refers to a cycle resolves up to the cycle.
func TestRefToCycleStopsAtTheCycle(t *testing.T) {
	v, _ := observedValidator()
	doc := refDoc(`{"$ref":"c"}`, `"a":{"and":[{"$ref":"a"}]},"c":{"or":[{"$ref":"a"},{"$ref":"d"}]},"d":{"==":[1,1]}`)
	d, err := v.Validate(configformat.Input{Source: "s", Data: doc})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(d.Flags[0].Targeting), `{"or":[{"$ref":"a"},{"==":[1,1]}]}`; got != want {
		t.Fatalf("targeting %s, want %s", got, want)
	}
}

// The expansion is measured as marshalled: long numbers and escaped characters count in full.
func TestExpansionCountsTheEncodedSize(t *testing.T) {
	long := "1." + strings.Repeat("0", 200000) + "1"
	escaped := strings.Repeat("<", 1<<20)
	for name, e0 := range map[string]string{
		"long number": `{"or":[{"$ref":"z"},` + long + `]}`,
		"escapes":     `{"or":[{"$ref":"z"},"` + escaped + `"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			v, _ := observedValidator()
			evs := []string{`"z":{"==":[1,1]}`, `"e0":` + e0}
			for i := 1; i <= 12; i++ {
				evs = append(evs, fmt.Sprintf(`"e%d":{"or":[{"$ref":"e%d"},{"$ref":"e%d"}]}`, i, i-1, i-1))
			}
			doc := refDoc(`{"if":[{"$ref":"e12"},"on","off"]}`, strings.Join(evs, ","))
			_, err := v.Validate(configformat.Input{Source: "s", Data: doc})
			if err == nil || !strings.Contains(err.Error(), "too large") {
				t.Fatalf("err = %v, want an expansion size error", err)
			}
		})
	}
}

// An evaluator name with characters that JSON escapes resolves (it did not in flagd).
func TestRefNamesWithEscapedCharactersResolve(t *testing.T) {
	v, _ := observedValidator()
	doc := refDoc(`{"if":[{"$ref":"a<\"b&"},"on","off"]}`, `"a<\"b&":{"==":[1,1]}`)
	d, err := v.Validate(configformat.Input{Source: "s", Data: doc})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(d.Flags[0].Targeting), `{"if":[{"==":[1,1]},"on","off"]}`; got != want {
		t.Fatalf("targeting %s, want %s", got, want)
	}
}

// A two-level fan-out must not expand the document without bound.
func TestExpansionIsBounded(t *testing.T) {
	v, _ := observedValidator()
	n := 30
	evs := []string{`"e0":{"==":[1,1]}`}
	for i := 1; i <= n; i++ {
		evs = append(evs, fmt.Sprintf(`"e%d":{"or":[{"$ref":"e%d"},{"$ref":"e%d"}]}`, i, i-1, i-1))
	}
	doc := refDoc(fmt.Sprintf(`{"if":[{"$ref":"e%d"},"on","off"]}`, n), strings.Join(evs, ","))
	_, err := v.Validate(configformat.Input{Source: "s", Data: doc})
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("err = %v, want an expansion size error", err)
	}
}

// Shared evaluators referenced many times resolve once each and stay within the bound.
func TestWideRefsResolve(t *testing.T) {
	v, _ := observedValidator()
	refs := strings.TrimSuffix(strings.Repeat(`{"$ref":"e1"},`, 500), ",")
	doc := refDoc(`{"if":[{"or":[`+refs+`]},"on","off"]}`,
		`"e0":{"==":[1,1]},"e1":{"or":[{"$ref":"e0"},{"$ref":"e0"}]}`)
	d, err := v.Validate(configformat.Input{Source: "s", Data: doc})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(d.Flags[0].Targeting), "$ref") {
		t.Fatal("unresolved ref")
	}
}

// A chain of single references grows the document by one copy of the evaluator, not by one per level (#376).
func TestChainOfSingleReferencesIsNotCountedPerLevel(t *testing.T) {
	v, _ := observedValidator()
	big := `{"or":[{"==":[1,1]},"` + strings.Repeat("x", 1<<20) + `"]}`
	evs := []string{`"e0":` + big}
	for i := 1; i <= 70; i++ {
		evs = append(evs, fmt.Sprintf(`"e%d":{"$ref":"e%d"}`, i, i-1))
	}
	doc := refDoc(`{"if":[{"$ref":"e70"},"on","off"]}`, strings.Join(evs, ","))
	d, err := v.Validate(configformat.Input{Source: "s", Data: doc})
	if err != nil {
		t.Fatalf("chain of 70 references over 1 MiB: %v", err)
	}
	if got := len(d.Flags[0].Targeting); got < 1<<20 || got > 1<<20+100 {
		t.Fatalf("targeting is %d bytes, want one copy of the evaluator", got)
	}
}

// The same evaluator inserted at every place of the document counts once per place.
func TestInsertionsBeyondTheBoundAreRejected(t *testing.T) {
	v, _ := observedValidator()
	big := `{"or":[{"==":[1,1]},"` + strings.Repeat("x", 1<<20) + `"]}`
	refs := strings.TrimSuffix(strings.Repeat(`{"$ref":"e1"},`, 70), ",")
	doc := refDoc(`{"if":[{"or":[`+refs+`]},"on","off"]}`, `"e0":`+big+`,"e1":{"$ref":"e0"}`)
	_, err := v.Validate(configformat.Input{Source: "s", Data: doc})
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("err = %v, want an expansion size error", err)
	}
}

// A deep fan-out must be rejected, not overflow the size it is measured with.
func TestDeepFanOutIsRejected(t *testing.T) {
	v, _ := observedValidator()
	evs := []string{`"e0":{"==":[1,1]}`}
	for i := 1; i <= 200; i++ {
		evs = append(evs, fmt.Sprintf(`"e%d":{"or":[{"$ref":"e%d"},{"$ref":"e%d"}]}`, i, i-1, i-1))
	}
	doc := refDoc(`{"if":[{"$ref":"e200"},"on","off"]}`, strings.Join(evs, ","))
	_, err := v.Validate(configformat.Input{Source: "s", Data: doc})
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("err = %v, want an expansion size error", err)
	}
}
