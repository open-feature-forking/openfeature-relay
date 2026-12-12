package flagd

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	flagconfigtest "github.com/open-feature-forking/openfeature-relay/configformat/flagd/flagdtest"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
)

// maxFuzzInput bounds the document a fuzz input may grow to, so the time bound below measures the
// parser and not the size the engine happens to produce.
const (
	maxFuzzInput = 1 << 16
	// a validation takes milliseconds; the bound only catches blow-ups such as exponential $ref expansion
	maxFuzzTime = 5 * time.Second
)

func FuzzValidateAccept(f *testing.F) {
	for _, c := range flagconfigtest.Cases {
		for _, d := range c.Deliveries {
			f.Add(d.FlagData)
		}
	}
	for _, doc := range []string{
		refDoc(`{"if":[{"$ref":"b"},"on","off"]}`, `"a":{"==":[1,1]},"b":{"and":[{"$ref":"a"}]}`),
		refDoc(`{"$ref":"a"}`, `"a":{"$ref":"b"},"b":{"$ref":"a"}`),
		refDoc(`{"$ref":"missing"}`, `"a":{"==":[1,1]}`),
		refDoc(`{"fractional":[{"var":"k"},["on",50],["off",50]]}`, ``),
		`{"flags":[{"key":"f","state":"ENABLED","defaultVariant":"on","variants":{"on":true}}]}`,
		`{"metadata":{"flagSetId":"s"},"flags":{}}`,
		`[]`, `null`, `{}`, ``,
	} {
		f.Add(doc)
	}

	v := NewValidator(logger.NewLogger(nil, false))
	f.Fuzz(func(t *testing.T, data string) {
		if len(data) > maxFuzzInput {
			t.Skip()
		}
		in := configformat.Input{Source: "fuzz", Data: data}

		start := time.Now()
		first, err1 := v.Validate(in)
		if d := time.Since(start); d > maxFuzzTime {
			t.Fatalf("Validate took %s for a %d byte document", d, len(data))
		}
		second, err2 := v.Validate(in)
		if errText(err1) != errText(err2) || !reflect.DeepEqual(first, second) {
			t.Fatalf("Validate is not deterministic: %v / %v", err1, err2)
		}
		if err1 != nil {
			var rej configformat.Rejection
			if !errors.As(err1, &rej) {
				t.Fatalf("Validate returned %T, want a configformat.Rejection: %v", err1, err1)
			}
		}

		st, err := store.NewStore(logger.NewLogger(nil, false), []string{"fuzz"})
		if err != nil {
			t.Fatal(err)
		}
		format := v.On(st)
		res, accErr := format.Accept(context.Background(), in)
		if (err1 == nil) != (accErr == nil) {
			t.Fatalf("Validate says %v, Accept says %v", err1, accErr)
		}
		if accErr != nil {
			return
		}
		// accepting the same delivery again changes nothing
		again, err := format.Accept(context.Background(), in)
		if err != nil {
			t.Fatalf("second Accept: %v", err)
		}
		for _, d := range again.Documents {
			if len(d.Added)+len(d.Updated)+len(d.Removed) != 0 {
				t.Fatalf("second Accept of the same delivery changed %+v", d)
			}
		}
		if len(res.Documents) != len(again.Documents) {
			t.Fatalf("documents differ between deliveries: %d vs %d", len(res.Documents), len(again.Documents))
		}
		for i := range res.Documents {
			if res.Documents[i].Version != again.Documents[i].Version {
				t.Fatalf("version of %q changed on the same delivery", res.Documents[i].FlagSet)
			}
		}
	})
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
