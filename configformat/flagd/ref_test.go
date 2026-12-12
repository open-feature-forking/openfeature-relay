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

func TestCyclicRefsAreRejected(t *testing.T) {
	v, _ := observedValidator()
	for name, evs := range map[string]string{
		"self":  `"a":{"and":[{"$ref":"a"}]}`,
		"two":   `"a":{"and":[{"$ref":"b"}]},"b":{"and":[{"$ref":"a"}]}`,
		"three": `"a":{"and":[{"$ref":"b"}]},"b":{"and":[{"$ref":"c"}]},"c":{"or":[{"$ref":"a"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := v.Validate(configformat.Input{Source: "s", Data: refDoc(`{"$ref":"a"}`, evs)})
			if err == nil || !strings.Contains(err.Error(), "circular") {
				t.Fatalf("err = %v, want a circular reference error", err)
			}
		})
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
